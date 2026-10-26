//go:build rcpud

package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/knusbaum/go9p/client"
	"github.com/knusbaum/go9p/proto"
)

// execfsBinary locates the portable execfs build made by "make execfs".
func execfsBinary() string {
	candidates := []string{
		filepath.Join("..", "..", "bin", "execfs"),
		"bin/execfs",
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}

// startExecfs runs execfs in its own namespace directory and returns a 9P
// client for its clone file plus a cleanup function.
func startExecfs(t *testing.T) (*client.Client, func()) {
	t.Helper()
	bin := execfsBinary()
	if bin == "" {
		t.Skip("bin/execfs not built; run make execfs")
	}

	ns, err := os.MkdirTemp("", "execfs-ns.")
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin, "-s", "exec")
	cmd.Env = append(os.Environ(), "NAMESPACE="+ns)
	cmd.Stderr = os.Stderr
	// plan9port's threadpostmountsrv serves from a forked proc, so kill the
	// whole group rather than just the launcher.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		os.RemoveAll(ns)
		t.Fatalf("start execfs: %v", err)
	}

	sock := filepath.Join(ns, "exec")
	var conn net.Conn
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.Dial("unix", sock)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		os.RemoveAll(ns)
		t.Fatalf("dial execfs srv %s: %v", sock, err)
	}

	cl, err := client.NewClient(conn, "scott", "")
	if err != nil {
		conn.Close()
		cmd.Process.Kill()
		cmd.Wait()
		os.RemoveAll(ns)
		t.Fatalf("9P attach: %v", err)
	}

	cleanup := func() {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		cmd.Wait()
		os.RemoveAll(ns)
	}
	return cl, cleanup
}

// writeScript creates an executable shell script that exits with code.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "prog")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExecfsRunsAndReportsExit(t *testing.T) {
	cl, done := startExecfs(t)
	defer done()

	prog := writeScript(t, "exit 7")

	f, err := cl.Open("clone", proto.Ordwr)
	if err != nil {
		t.Fatalf("open clone: %v", err)
	}
	defer f.Close()

	if _, err := f.Write(encodeExecRequest(prog, []string{"prog"})); err != nil {
		t.Fatalf("write request: %v", err)
	}
	code, err := readExecStatus(f)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if code != 7 {
		t.Fatalf("exit code = %d, want 7", code)
	}
}

func TestExecfsPassesArguments(t *testing.T) {
	cl, done := startExecfs(t)
	defer done()

	dir := t.TempDir()
	out := filepath.Join(dir, "args")
	prog := writeScript(t, "printf '%s\\n' \"$@\" > "+out)

	f, err := cl.Open("clone", proto.Ordwr)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if _, err := f.Write(encodeExecRequest(prog, []string{"prog", "alpha", "beta gamma"})); err != nil {
		t.Fatal(err)
	}
	if _, err := readExecStatus(f); err != nil {
		t.Fatalf("status: %v", err)
	}

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	want := "alpha\nbeta gamma\n"
	if string(got) != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestExecfsMissingBinary(t *testing.T) {
	cl, done := startExecfs(t)
	defer done()

	f, err := cl.Open("clone", proto.Ordwr)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if _, err := f.Write(encodeExecRequest("/nonexistent/prog", []string{"prog"})); err != nil {
		t.Fatal(err)
	}
	_, err = readExecStatus(f)
	if err == nil {
		t.Fatal("expected failure for missing binary")
	}
	if !strings.Contains(err.Error(), "exec") && !strings.Contains(err.Error(), "signal") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestExecfsConcurrent proves that one open per execution is enough to keep
// concurrent callers apart: no request IDs, no shared last-exec state.
func TestExecfsConcurrent(t *testing.T) {
	cl, done := startExecfs(t)
	defer done()

	const n = 8
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		code := i
		go func() {
			prog := writeScript(t, "sleep 0.05; exit "+itoa(code))
			f, err := cl.Open("clone", proto.Ordwr)
			if err != nil {
				errs <- err
				return
			}
			defer f.Close()
			if _, err := f.Write(encodeExecRequest(prog, []string{"prog"})); err != nil {
				errs <- err
				return
			}
			got, err := readExecStatus(f)
			if err != nil {
				errs <- err
				return
			}
			if got != code {
				errs <- &codeError{got: got, want: code}
				return
			}
			errs <- nil
		}()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

type codeError struct{ got, want int }

func (e *codeError) Error() string { return "wrong exit code" }

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestExecfsReportsSignals(t *testing.T) {
	cl, done := startExecfs(t)
	defer done()

	prog := writeScript(t, "kill -TERM $$")

	f, err := cl.Open("clone", proto.Ordwr)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if _, err := f.Write(encodeExecRequest(prog, []string{"prog"})); err != nil {
		t.Fatal(err)
	}
	_, err = readExecStatus(f)
	if err == nil {
		t.Fatal("expected a signal error")
	}
	if !strings.Contains(err.Error(), "signal") && !strings.Contains(err.Error(), "killed") {
		t.Fatalf("unexpected error: %v", err)
	}
}
