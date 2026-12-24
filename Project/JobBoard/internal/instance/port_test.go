package instance

import (
	"net"
	"path/filepath"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
)

func TestPortTakenByOther(t *testing.T) {
	dir := t.TempDir()
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	port := other.Addr().(*net.TCPAddr).Port
	check := func(name string, listen Listen, wantTaken bool) {
		t.Helper()
		if err := WriteFile(dir, File{Listen: listen}); err != nil {
			t.Fatal(err)
		}
		got, taken := PortTakenByOther(t.Context(), dir)
		if taken != wantTaken || (taken && got != port) {
			t.Errorf("%s: %d, %v, want %d, %v", name, got, taken, port, wantTaken)
		}
	}
	check("a port in use", Listen{Host: "localhost", Port: port}, true)
	check("no host", Listen{Port: port}, true)
	check("any free port", Listen{Host: "localhost"}, false)
	check("a host that is not loopback", Listen{Host: "192.0.2.1", Port: port}, false)

	unlock, err := filelock.TryLock(filepath.Join(dir, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	check("a data folder in use", Listen{Host: "localhost", Port: port}, false)
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	check("a free port", Listen{Host: "localhost", Port: port}, false)
}
