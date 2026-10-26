//go:build rcpud

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestMain doubles as the entry point for the binfmt_misc handler under test:
// handleDispatch calls os.Exit, so it has to run in a child process.
func TestMain(m *testing.M) {
	if os.Getenv("RCPUD_DISPATCH_TEST") == "1" {
		args := os.Args
		for i, a := range args {
			if a == "--" {
				args = args[i+1:]
				break
			}
		}
		handleDispatch(args)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// plan9Fixture writes a file with the amd64 a.out magic, which is all
// identifyBinary looks at.
func plan9Fixture(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	buf.Write([]byte{0x00, 0x00, 0x8a, 0x97}) // S_MAGIC, big-endian
	buf.WriteString("not really a binary")
	p := filepath.Join(t.TempDir(), "6.out")
	if err := os.WriteFile(p, buf.Bytes(), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestDispatchThroughFuse runs the real dispatcher against a real FUSE mount
// of the session namespace, which in turn forwards to a fake client exec
// service. This is the whole smart-execution path minus a 9front kernel.
func TestDispatchThroughFuse(t *testing.T) {
	const wantCode = 42

	upstream, fake := newClientNamespace(t, wantCode)
	router := NewExecRouter(upstream)

	// The session namespace the daemon serves to the client.
	nsFS, nsRoot := newWritableFS(t, "scott")
	addDir(t, nsFS, nsRoot, "tmp")
	execDir := addDir(t, nsFS, nsRoot, "srv/exec")
	execDir.AddChild(newExecCloneFile("scott", "scott", router))

	sock, ln, err := startUnix9PServer(nsFS, "scott")
	if err != nil {
		t.Fatalf("9P server: %v", err)
	}
	defer ln.Close()

	mnt, fuse, err := mountFUSE(sock)
	if err != nil {
		t.Skipf("9pfuse unavailable: %v", err)
	}
	defer func() {
		// Unmount before removing the directory, otherwise RemoveAll walks the
		// still-live mount.
		if _, err := exec.LookPath("fusermount"); err == nil {
			exec.Command("fusermount", "-u", mnt).Run()
		} else {
			exec.Command("umount", mnt).Run()
		}
		if fuse != nil && fuse.Process != nil {
			fuse.Process.Kill()
		}
		ln.Close()
		os.RemoveAll(mnt)
	}()

	// Wait for the mount to become usable.
	clonePath := filepath.Join(mnt, "srv", "exec", "clone")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(clonePath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("clone file never appeared at %s", clonePath)
		}
		time.Sleep(20 * time.Millisecond)
	}

	fixture := plan9Fixture(t)
	cmd := exec.Command(os.Args[0], "-test.run=^$", "--", fixture, "prog", "alpha")
	cmd.Env = append(os.Environ(),
		"RCPUD_DISPATCH_TEST=1",
		"NAMESPACE="+mnt,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err == nil {
		t.Fatalf("dispatcher exited 0, want %d; stderr: %s", wantCode, stderr.String())
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("dispatcher: %v; stderr: %s", err, stderr.String())
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
		if got := ws.ExitStatus(); got != wantCode {
			t.Fatalf("dispatcher exit = %d, want %d; stderr: %s", got, wantCode, stderr.String())
		}
	}

	reqs := fake.requests()
	if len(reqs) != 1 {
		t.Fatalf("client saw %d exec requests, want 1", len(reqs))
	}
	r := reqs[0]
	if len(r.argv) < 2 || r.argv[0] != "prog" || r.argv[1] != "alpha" {
		t.Errorf("argv = %q, want prog alpha", r.argv)
	}
	local, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.content, local) {
		t.Error("staged content does not match the binary the dispatcher was given")
	}
}

// TestDispatchUnknownBinary proves a non-Plan-9, non-ELF file is rejected
// rather than silently executed.
func TestDispatchUnknownBinary(t *testing.T) {
	dir := t.TempDir()
	junk := filepath.Join(dir, "junk")
	if err := os.WriteFile(junk, []byte("hello world"), 0755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^$", "--", junk)
	cmd.Env = append(os.Environ(), "RCPUD_DISPATCH_TEST=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected failure for an unknown binary, got success: %s", out)
	}
}

func TestDispatchArgs(t *testing.T) {
	bin := plan9Fixture(t)

	tests := []struct {
		name  string
		args  []string
		path  string
		argv0 string
		rest  []string
	}{
		// P flag as documented by newer kernels: [argv0, filename, args...]
		{"P documented", []string{"./prog", bin, "a"}, bin, "./prog", []string{"a"}},
		// P flag as older kernels ordered it: [filename, argv0, args...]
		{"P legacy", []string{bin, "renamed", "a"}, bin, "renamed", []string{"a"}},
		// Only the binary, no arguments.
		{"bare", []string{bin}, bin, filepath.Base(bin), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, argv0, rest := dispatchArgs(tt.args)
			if path != tt.path {
				t.Errorf("path = %q, want %q", path, tt.path)
			}
			if argv0 != tt.argv0 {
				t.Errorf("argv0 = %q, want %q", argv0, tt.argv0)
			}
			if len(rest) != len(tt.rest) {
				t.Fatalf("rest = %q, want %q", rest, tt.rest)
			}
			for i := range rest {
				if rest[i] != tt.rest[i] {
					t.Errorf("rest = %q, want %q", rest, tt.rest)
				}
			}
		})
	}
}

func TestIdentifyBinary(t *testing.T) {
	p9 := plan9Fixture(t)
	if typ, err := identifyBinary(p9); err != nil || typ != BinPlan9 {
		t.Errorf("Plan 9 fixture: type=%v err=%v", typ, err)
	}

	elf := filepath.Join(t.TempDir(), "elf")
	if err := os.WriteFile(elf, []byte("\x7fELF...."), 0755); err != nil {
		t.Fatal(err)
	}
	if typ, err := identifyBinary(elf); err != nil || typ != BinElf {
		t.Errorf("ELF fixture: type=%v err=%v", typ, err)
	}

	junk := filepath.Join(t.TempDir(), "junk")
	if err := os.WriteFile(junk, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := identifyBinary(junk); err == nil {
		t.Error("expected an error for an unknown file")
	}
}
