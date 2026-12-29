package credstore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func storeContract(t *testing.T, newStore func(t *testing.T) Store) {
	t.Run("get missing", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(Service, "worktree/a"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get missing: got %v, want ErrNotFound", err)
		}
	})
	t.Run("round trip and overwrite", func(t *testing.T) {
		s := newStore(t)
		if err := s.Set(Service, "worktree/a", "first"); err != nil {
			t.Fatal(err)
		}
		if err := s.Set(Service, "worktree/a", "second"); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(Service, "worktree/a")
		if err != nil || got != "second" {
			t.Fatalf("Get: got %q, %v; want %q", got, err, "second")
		}
	})
	t.Run("services and keys are separate", func(t *testing.T) {
		s := newStore(t)
		if err := s.Set(Service, "k1", "a"); err != nil {
			t.Fatal(err)
		}
		if err := s.Set("other", "k1", "b"); err != nil {
			t.Fatal(err)
		}
		if err := s.Set(Service, "k2", "c"); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct{ service, key, want string }{
			{Service, "k1", "a"}, {"other", "k1", "b"}, {Service, "k2", "c"},
		} {
			got, err := s.Get(c.service, c.key)
			if err != nil || got != c.want {
				t.Fatalf("Get(%q, %q): got %q, %v; want %q", c.service, c.key, got, err, c.want)
			}
		}
	})
	t.Run("keys of one service", func(t *testing.T) {
		s := newStore(t)
		if keys, err := s.Keys(Service); err != nil || len(keys) != 0 {
			t.Fatalf("Keys of an empty store: got %q, %v", keys, err)
		}
		for _, c := range []struct{ service, key string }{{Service, "b"}, {Service, "a"}, {"other", "c"}} {
			if err := s.Set(c.service, c.key, "v"); err != nil {
				t.Fatal(err)
			}
		}
		if keys, err := s.Keys(Service); err != nil || !slices.Equal(keys, []string{"a", "b"}) {
			t.Fatalf("Keys: got %q, %v; want a and b", keys, err)
		}
	})
	t.Run("delete", func(t *testing.T) {
		s := newStore(t)
		if err := s.Set(Service, "k", "v"); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(Service, "k"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(Service, "k"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get after Delete: got %v, want ErrNotFound", err)
		}
		if err := s.Delete(Service, "k"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Delete missing: got %v, want ErrNotFound", err)
		}
	})
}

func TestMemoryContract(t *testing.T) {
	storeContract(t, func(*testing.T) Store { return NewMemory() })
}

func TestFileStoreContract(t *testing.T) {
	storeContract(t, func(t *testing.T) Store {
		return NewFileStore(filepath.Join(t.TempDir(), "jobboard", "credentials.json"), nil)
	})
}

func TestFileStorePersistsAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobboard", "credentials.json")
	if err := NewFileStore(path, nil).Set(Service, HumanKey("i1"), "token"); err != nil {
		t.Fatal(err)
	}
	got, err := NewFileStore(path, nil).Get(Service, HumanKey("i1"))
	if err != nil || got != "token" {
		t.Fatalf("Get: got %q, %v; want %q", got, err, "token")
	}
}

func TestFileStoreWritesOwnerOnlyFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits are not enforced on Windows")
	}
	dir := filepath.Join(t.TempDir(), "jobboard")
	path := filepath.Join(dir, "credentials.json")
	if err := NewFileStore(path, nil).Set(Service, "k", "v"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("file mode: got %04o, want 0600", perm)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("dir mode: got %04o, want 0700", perm)
	}
}

func TestFileStoreRefusesWiderPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits are not enforced on Windows")
	}
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644, 0o666} {
		path := filepath.Join(t.TempDir(), "credentials.json")
		s := NewFileStore(path, nil)
		if err := s.Set(Service, "k", "v"); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(Service, "k"); !errors.Is(err, ErrInsecureFile) {
			t.Fatalf("mode %04o: Get got %v, want ErrInsecureFile", mode, err)
		}
		if err := s.Set(Service, "k", "w"); !errors.Is(err, ErrInsecureFile) {
			t.Fatalf("mode %04o: Set got %v, want ErrInsecureFile", mode, err)
		}
		if err := s.Delete(Service, "k"); !errors.Is(err, ErrInsecureFile) {
			t.Fatalf("mode %04o: Delete got %v, want ErrInsecureFile", mode, err)
		}
	}
}

func TestFileStoreRejectsCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(path, nil).Get(Service, "k"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Get on corrupt file: got %v, want a parse error", err)
	}
}

func TestFileStoreNoticeOnlyWhenFileIsCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobboard", "credentials.json")
	var notice bytes.Buffer
	s := NewFileStore(path, &notice)
	if _, err := s.Get(Service, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get: got %v, want ErrNotFound", err)
	}
	if notice.Len() != 0 {
		t.Fatalf("notice before any write: %q", notice.String())
	}
	if err := s.Set(Service, "k", "s3cr3t-value"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice.String(), path) || strings.Count(notice.String(), "\n") != 1 {
		t.Fatalf("notice after first write: %q", notice.String())
	}
	if err := s.Set(Service, "k2", "v"); err != nil {
		t.Fatal(err)
	}
	var again bytes.Buffer
	if err := NewFileStore(path, &again).Set(Service, "k3", "v"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(notice.String(), "\n") != 1 || again.Len() != 0 {
		t.Fatalf("notice repeated: %q, %q", notice.String(), again.String())
	}
	if strings.Contains(notice.String(), "s3cr3t-value") {
		t.Fatalf("notice leaks a secret: %q", notice.String())
	}
}

type failingKeyring struct {
	*Memory
	getErr error
	probes int
}

func (f *failingKeyring) Get(service, key string) (string, error) {
	f.probes++
	if f.getErr != nil {
		return "", f.getErr
	}
	return f.Memory.Get(service, key)
}

func TestOpenSelectsBackend(t *testing.T) {
	fallback := filepath.Join(t.TempDir(), "credentials.json")
	fallbackPath := func() (string, error) { return fallback, nil }
	unavailable := errors.New("dbus: no session bus")

	for _, c := range []struct {
		name     string
		goos     string
		getErr   error
		wantFile bool
	}{
		{"windows uses keyring", "windows", unavailable, false},
		{"darwin uses keyring", "darwin", unavailable, false},
		{"linux with secret service", "linux", nil, false},
		{"linux with secret service and no probe entry", "linux", ErrNotFound, false},
		{"linux headless falls back to file", "linux", unavailable, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			kr := &failingKeyring{Memory: NewMemory(), getErr: c.getErr}
			if c.getErr == nil {
				if err := kr.Set(Service, probeKey, "present"); err != nil {
					t.Fatal(err)
				}
			}
			s, err := open(c.goos, kr, fallbackPath, nil)
			if err != nil {
				t.Fatal(err)
			}
			fs, isFile := s.(*FileStore)
			if isFile != c.wantFile {
				t.Fatalf("got %T, want file store %v", s, c.wantFile)
			}
			if isFile && fs.Path() != fallback {
				t.Fatalf("fallback path: got %q, want %q", fs.Path(), fallback)
			}
			if !isFile && s != Store(kr) {
				t.Fatalf("got %T, want the keyring", s)
			}
			if c.goos != "linux" && kr.probes != 0 {
				t.Fatalf("probed the keyring on %s", c.goos)
			}
		})
	}
}

func TestOpenFallbackPathError(t *testing.T) {
	kr := &failingKeyring{Memory: NewMemory(), getErr: errors.New("no bus")}
	want := errors.New("no home")
	if _, err := open("linux", kr, func() (string, error) { return "", want }, nil); !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestFallbackPathIsUnderUserConfigDir(t *testing.T) {
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip("no user config dir:", err)
	}
	got, err := FallbackPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "jobboard", "credentials.json"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestKeyNames(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{HumanKey("u1"), "instance/u1/human"},
		{EnrollKey("u1", "WEB"), "instance/u1/enroll/WEB"},
		{WorktreeKey("w9"), "worktree/w9"},
	} {
		if c.got != c.want {
			t.Fatalf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestKeyringImplementsStore(t *testing.T) {
	var _ Store = Keyring{}
	if err := mapKeyringError(nil); err != nil {
		t.Fatalf("nil error mapped to %v", err)
	}
}
