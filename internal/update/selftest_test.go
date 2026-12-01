package update

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// With this set, the test binary stands in for a downloaded envmgr: it prints
// the value as its version and exits.
const fakeVersionEnv = "ENVMGR_UPDATE_TEST_FAKE_VERSION"

// With this set, it stays running until its stdin closes.
const fakeWaitEnv = "ENVMGR_UPDATE_TEST_WAIT"

func TestMain(m *testing.M) {
	if v := os.Getenv(fakeVersionEnv); v != "" {
		fmt.Println(v)
		os.Exit(0)
	}
	if os.Getenv(fakeWaitEnv) != "" {
		fmt.Println("waiting")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The binary taken out of the archive must be runnable under its temporary
// name: Windows only runs it when that name ends in .exe.
func TestExtractedBinaryPassesTheSelfTest(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	name := BinaryName(runtime.GOOS)
	w, err := zw.Create(name)
	if err == nil {
		_, err = w.Write(data)
	}
	if err == nil {
		err = zw.Close()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}

	got, err := ExtractBinary(archive, "a.zip", name, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeVersionEnv, "9.9.9")
	if err := SelfTest(got, "9.9.9"); err != nil {
		t.Fatal(err)
	}

	// The rest of an update: the old binary is replaced while it is running.
	target := filepath.Join(dir, "installed-"+name)
	if err := os.WriteFile(target, data, 0o755); err != nil {
		t.Fatal(err)
	}
	running := exec.Command(target)
	running.Env = append(os.Environ(), fakeVersionEnv+"=", fakeWaitEnv+"=1")
	stdin, err := running.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := running.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close() // lets it end
		if err := running.Wait(); err != nil {
			t.Errorf("the old binary: %v", err)
		}
	}()
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatalf("the old binary did not start: %q %v", line, err)
	}
	if err := Replace(target, got); err != nil {
		t.Fatal(err)
	}
	if err := SelfTest(target, "9.9.9"); err != nil {
		t.Fatalf("after replacing: %v", err)
	}
}
