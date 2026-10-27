//go:build rcpud

package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/knusbaum/go9p"
	"github.com/knusbaum/go9p/fs"
)

// graphicsService is the display half of a session.
//
// The compositor (p9wl) is a separate program because its Wayland side is
// wlroots, but it must not open its own connection to the 9front machine: that
// would mean a second authentication with different credentials and a second
// copy of the namespace. Instead the session filesystem -- which already
// proxies the client's /dev/draw -- is served to the compositor over loopback,
// so both halves ride on the one authenticated rcpu connection.
type graphicsService struct {
	ln   net.Listener
	cmd  *exec.Cmd
	addr string
	reg  *handleRegistry

	mu    sync.Mutex
	procs []*exec.Cmd
}

// startGraphicsProxy serves the session namespace to local clients and
// returns the address the compositor should attach to.
//
// The listener is loopback-only and unauthenticated: any local process can
// attach to the client's draw device through it while the session lives. That
// is the same trust boundary as a per-user 9P service, but it is a deliberate
// choice, not an accident.
func startGraphicsProxy(nsFS *fs.FS, reg *handleRegistry) (*graphicsService, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("graphics: listen: %w", err)
	}
	g := &graphicsService{ln: ln, addr: ln.Addr().String(), reg: reg}
	debug := os.Getenv("RCPUD_GFX_DEBUG") != ""
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var rw io.ReadWriter = c
			if debug {
				rw = &debugRW{Conn: c}
			}
			go go9p.ServeReadWriter(rw, c, nsFS.Server())
		}
	}()
	log.Printf("[graphics] serving session namespace on %s", g.addr)
	return g, nil
}

// Launch starts the compositor attached to the proxied namespace. command is
// the program to run inside it (foot, firefox, ...); empty is allowed and
// yields an empty desktop.
func (g *graphicsService) Launch(p9wlPath, command string) error {
	bin := p9wlPath
	if bin == "" {
		bin = "p9wl"
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("graphics: %s not found: %w", bin, err)
	}

	// No TLS flags at all: p9wl only wraps the connection when given a
	// certificate, fingerprint or -k, and -k still means TLS. The proxy is
	// loopback inside the already-encrypted session.
	args := []string{g.addr}
	if command != "" {
		args = append(args, strings.Fields(command)...)
	}
	cmd := exec.Command(resolved, args...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("graphics: start %s: %w", resolved, err)
	}
	log.Printf("[graphics] %s started (pid %d): %v", resolved, cmd.Process.Pid, args)

	g.mu.Lock()
	g.cmd = cmd
	g.procs = append(g.procs, cmd)
	g.mu.Unlock()

	go func() {
		if err := cmd.Wait(); err != nil {
			log.Printf("[graphics] compositor exited: %v", err)
		}
		// The compositor's fids are gone with it; release the upstream files
		// it held so the next one can open dev/mouse and dev/kbd.
		g.reg.closeAll()
		log.Printf("[graphics] compositor handles released")
	}()
	return nil
}

// Close stops the compositor and the proxy.
func (g *graphicsService) Close() {
	g.mu.Lock()
	cmds := append([]*exec.Cmd(nil), g.procs...)
	g.procs = nil
	g.mu.Unlock()

	for _, cmd := range cmds {
		if cmd.Process != nil {
			syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
	}
	if g.ln != nil {
		g.ln.Close()
	}
	g.reg.closeAll()
}

// debugRW logs the length and type of the first messages on a session, which
// is enough to find a framing desync.
type debugRW struct {
	net.Conn
	n  int
	mu sync.Mutex
}

func (d *debugRW) Read(b []byte) (int, error) {
	n, err := d.Conn.Read(b)
	d.mu.Lock()
	if d.n < 24 && n >= 4 {
		d.n++
		log.Printf("[gfx-dbg] read %d bytes, len=%d", n, binary.LittleEndian.Uint32(b[:4]))
	}
	d.mu.Unlock()
	return n, err
}
