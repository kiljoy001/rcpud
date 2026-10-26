//go:build rcpud

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/knusbaum/go9p/client"
	"github.com/knusbaum/go9p/proto"
)

const (
	// execClonePath is the clone file served by execfs in the client's
	// namespace. Every open() is an independent execution, so no request IDs
	// and no shared "last exec" state are needed.
	execClonePath = "srv/exec/clone"

	// execStageDir is where Linux executables are staged in the client's
	// namespace so that execfs can exec them. Plan 9 can exec from a 9P mount,
	// but the client has to be able to see the file first.
	execStageDir = "/tmp/.p9exec"

	// execMaxFile bounds what we are willing to copy to the client.
	execMaxFile = 64 << 20

	// execMaxParallel bounds concurrent remote executions. Each one occupies a
	// blocking 9P read on both ends, so this is deliberately small.
	execMaxParallel = 8
)

// ExecRouter stages Linux executables into the client's namespace and asks the
// client's execfs to run them.
//
// Wire protocol (the Plan 9 clone-file idiom):
//
//	fd := open("/srv/exec/clone", ORDWR)
//	write(fd, "/tmp/.p9exec/<sha>\0argv0\0arg1\0...\n")
//	read(fd) -> "exit 0\n" | "fail <reason>\n" | "signal <name>\n"
//
// The request is line-terminated so a split 9P write is harmless. The reply is
// produced on the same fid only after the remote process exits.
type ExecRouter struct {
	cl  *client.Client
	sem chan struct{}

	mu     sync.Mutex
	staged map[string]string // sha256 -> client path
}

func NewExecRouter(cl *client.Client) *ExecRouter {
	return &ExecRouter{
		cl:     cl,
		sem:    make(chan struct{}, execMaxParallel),
		staged: make(map[string]string),
	}
}

// Clone opens a fresh fid on the client's exec clone file.
func (r *ExecRouter) Clone() (*client.File, error) {
	if r.cl == nil {
		return nil, fmt.Errorf("exec: no client namespace")
	}
	return r.cl.Open(execClonePath, proto.Ordwr)
}

// Run stages path, executes it on the client, and waits for its exit status.
func (r *ExecRouter) Run(local string, argv []string) (int, error) {
	r.sem <- struct{}{}
	defer func() { <-r.sem }()

	remote, err := r.Stage(local)
	if err != nil {
		return -1, err
	}
	f, err := r.Clone()
	if err != nil {
		return -1, err
	}
	defer f.Close()

	if _, err := f.Write(encodeExecRequest(remote, argv)); err != nil {
		return -1, fmt.Errorf("exec: write request: %w", err)
	}
	return readExecStatus(f)
}

// Stage copies a local executable into the client's namespace and returns the
// path execfs should run. Identical content is staged only once.
func (r *ExecRouter) Stage(local string) (string, error) {
	data, err := readExecutable(local)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	remote := path.Join(execStageDir, digest)

	r.mu.Lock()
	known := r.staged[digest]
	r.mu.Unlock()
	if known != "" {
		if _, err := r.cl.Stat(strings.TrimPrefix(remote, "/")); err == nil {
			return remote, nil
		}
	}

	if err := r.mkdirAll(execStageDir); err != nil {
		return "", fmt.Errorf("exec: stage dir: %w", err)
	}
	rel := strings.TrimPrefix(remote, "/")
	cf, err := r.cl.Create(rel, 0755)
	if err != nil {
		// Another execution may have won the race; reuse its copy.
		if _, serr := r.cl.Stat(rel); serr == nil {
			r.remember(digest, remote)
			return remote, nil
		}
		return "", fmt.Errorf("exec: create staged file: %w", err)
	}
	cf.Close()

	// Reopen before writing: go9p's client deadlocks writing through the fid
	// returned by Create.
	f, err := r.cl.Open(rel, proto.Owrite)
	if err != nil {
		return "", fmt.Errorf("exec: open staged file: %w", err)
	}
	n, err := f.Write(data)
	f.Close()
	if err != nil {
		return "", fmt.Errorf("exec: write staged file: %w", err)
	}
	if n != len(data) {
		return "", fmt.Errorf("exec: staged %d of %d bytes", n, len(data))
	}
	r.remember(digest, remote)
	log.Printf("[exec] staged %s -> %s (%d bytes)", local, remote, len(data))
	return remote, nil
}

func (r *ExecRouter) remember(digest, remote string) {
	r.mu.Lock()
	r.staged[digest] = remote
	r.mu.Unlock()
}

// mkdirAll ensures a directory exists in the client's namespace.
func (r *ExecRouter) mkdirAll(dir string) error {
	rel := strings.TrimPrefix(path.Clean(dir), "/")
	if rel == "" || rel == "." {
		return nil
	}
	var walk string
	for _, elem := range strings.Split(rel, "/") {
		if elem == "" {
			continue
		}
		walk = path.Join(walk, elem)
		if _, err := r.cl.Stat(walk); err == nil {
			continue
		}
		if _, err := r.cl.Create(walk, os.FileMode(0755)|os.FileMode(proto.DMDIR)); err != nil {
			if _, serr := r.cl.Stat(walk); serr == nil {
				continue
			}
			return err
		}
	}
	return nil
}

func readExecutable(local string) ([]byte, error) {
	f, err := os.Open(local)
	if err != nil {
		return nil, fmt.Errorf("exec: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("exec: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("exec: %s is not a regular file", local)
	}
	if fi.Size() > execMaxFile {
		return nil, fmt.Errorf("exec: %s is %d bytes, limit is %d", local, fi.Size(), execMaxFile)
	}
	return io.ReadAll(io.LimitReader(f, execMaxFile+1))
}

// encodeExecRequest renders "path\0argv0\0arg1\0...\n".
func encodeExecRequest(path string, argv []string) []byte {
	var b bytes.Buffer
	b.WriteString(path)
	for _, a := range argv {
		b.WriteByte(0)
		b.WriteString(a)
	}
	b.WriteByte('\n')
	return b.Bytes()
}

// decodeExecRequest is the inverse of encodeExecRequest.
func decodeExecRequest(line []byte) (string, []string, error) {
	line = bytes.TrimSuffix(line, []byte("\n"))
	if len(line) == 0 {
		return "", nil, fmt.Errorf("empty exec request")
	}
	fields := bytes.Split(line, []byte{0})
	prog := string(fields[0])
	if prog == "" {
		return "", nil, fmt.Errorf("exec request has no path")
	}
	argv := make([]string, 0, len(fields)-1)
	for _, f := range fields[1:] {
		argv = append(argv, string(f))
	}
	if len(argv) == 0 {
		argv = []string{path.Base(prog)}
	}
	return prog, argv, nil
}

// readExecStatus reads the clone reply, which execfs sends in one message
// after the remote process exits.
func readExecStatus(f *client.File) (int, error) {
	var buf bytes.Buffer
	chunk := make([]byte, 256)
	for buf.Len() < 64<<10 {
		n, err := f.ReadAt(chunk, int64(buf.Len()))
		if n > 0 {
			buf.Write(chunk[:n])
			if bytes.IndexByte(buf.Bytes(), '\n') >= 0 {
				break
			}
		}
		if err != nil || n == 0 {
			break
		}
	}
	return parseExecStatus(buf.String())
}

func parseExecStatus(s string) (int, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return -1, fmt.Errorf("exec: remote returned no status")
	case strings.HasPrefix(s, "exit "):
		var code int
		if _, err := fmt.Sscanf(s, "exit %d", &code); err != nil {
			return -1, fmt.Errorf("exec: bad status %q: %w", s, err)
		}
		return code, nil
	case strings.HasPrefix(s, "signal "):
		return -1, fmt.Errorf("exec: killed by %s", strings.TrimPrefix(s, "signal "))
	case strings.HasPrefix(s, "fail "):
		return -1, fmt.Errorf("exec: %s", strings.TrimPrefix(s, "fail "))
	default:
		return -1, fmt.Errorf("exec: unrecognised status %q", s)
	}
}
