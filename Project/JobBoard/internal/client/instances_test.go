package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

func newPatientStore(dir string) *InstanceStore {
	s := NewInstanceStore(dir)
	s.lockWait = time.Minute
	return s
}

func TestConfirmedInstancesAreKept(t *testing.T) {
	home := filepath.Join(t.TempDir(), "new")
	t.Setenv(paths.HomeEnv, home)
	s, err := OpenInstanceStore()
	if err != nil {
		t.Fatal(err)
	}
	if s.Path() != filepath.Join(home, "instances.json") {
		t.Errorf("path = %q", s.Path())
	}
	if known, err := s.List(); err != nil || len(known) != 0 {
		t.Fatalf("a missing file lists %v, %v", known, err)
	}
	if err := s.SaveConfirmed(Instance{Address: "HTTP://LocalHost:7744/", UID: "u1", Name: "Solo"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveConfirmed(Instance{Address: "https://board.example", UID: "u2", Name: "Team"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveConfirmed(Instance{Address: "http://localhost:7744", UID: "u3", Name: "Again"}); err != nil {
		t.Fatal(err)
	}
	again := Instance{Address: "http://localhost:7744", UID: "u3", Name: "Again"}
	team := Instance{Address: "https://board.example", UID: "u2", Name: "Team"}
	if known, err := s.List(); err != nil || !slices.Equal(known, []Instance{again, team}) {
		t.Fatalf("known = %+v, %v; want the last saved first", known, err)
	}
	if err := s.SaveConfirmed(team); err != nil {
		t.Fatal(err)
	}
	if known, err := s.List(); err != nil || !slices.Equal(known, []Instance{team, again}) {
		t.Fatalf("known = %+v, %v; want the one saved again first", known, err)
	}
	if err := s.Remove("http://localhost:7744"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Find("http://localhost:7744"); !errors.Is(err, ErrInstanceNotConfirmed) {
		t.Errorf("removed instance: %v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("left %s behind", e.Name())
		}
	}
}

func TestConnectNeedsAConfirmedAddress(t *testing.T) {
	s := NewInstanceStore(t.TempDir())
	_, err := s.Connect(Options{Address: "https://from-a-repository.example"})
	wantCode(t, err, contract.IdentityNotResolved)
	if !errors.Is(err, ErrInstanceNotConfirmed) {
		t.Errorf("error = %v", err)
	}
	if known, err := s.List(); err != nil || len(known) != 0 {
		t.Errorf("connecting added %v, %v", known, err)
	}
	if err := s.SaveConfirmed(Instance{Address: "http://localhost:7744", UID: "u1"}); err != nil {
		t.Fatal(err)
	}
	c, err := s.Connect(Options{Address: "http://LOCALHOST:7744/"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Address() != "http://localhost:7744" {
		t.Errorf("address = %q", c.Address())
	}
}

func TestSaveConfirmedNeedsAUID(t *testing.T) {
	err := NewInstanceStore(t.TempDir()).SaveConfirmed(Instance{Address: "http://localhost"})
	wantCode(t, err, contract.InvalidInput)
}

func TestUnreadableInstancesFileIsNotOverwritten(t *testing.T) {
	for name, body := range map[string]string{
		"newer format": `{"format":2,"instances":[]}`,
		"broken":       `{"format":`,
	} {
		t.Run(name, func(t *testing.T) {
			s := NewInstanceStore(t.TempDir())
			if err := os.WriteFile(s.Path(), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveConfirmed(Instance{Address: "http://localhost", UID: "u"}); err == nil {
				t.Error("saved over it")
			}
			after, err := os.ReadFile(s.Path())
			if err != nil || string(after) != body {
				t.Errorf("file = %q, %v", after, err)
			}
		})
	}
}

func TestConcurrentSavesKeepEveryInstance(t *testing.T) {
	dir := t.TempDir()
	const count = 8
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			instance := Instance{Address: fmt.Sprintf("http://localhost:%d", 8000+i), UID: "u"}
			if err := newPatientStore(dir).SaveConfirmed(instance); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if known, err := newPatientStore(dir).List(); err != nil || len(known) != count {
		t.Errorf("kept %d instances, %v", len(known), err)
	}
}

func TestAnInstanceStoreGivesUpAfterItsWait(t *testing.T) {
	standard := NewInstanceStore(t.TempDir())
	release, err := filelock.TryLock(standard.Path() + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()
	short := &InstanceStore{dir: standard.dir, lockWait: 100 * time.Millisecond}
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			store *InstanceStore
			wait  time.Duration
		}{{short, 100 * time.Millisecond}, {standard, 5 * time.Second}} {
			for name, call := range map[string]func() error{
				"save": func() error { return tc.store.SaveConfirmed(Instance{Address: "http://localhost:7744", UID: "u"}) },
				"list": func() error { _, err := tc.store.List(); return err },
			} {
				started := time.Now()
				err := call()
				if waited := time.Since(started); !errors.Is(err, filelock.ErrLocked) || waited < tc.wait || waited > tc.wait+instancesLockPoll {
					t.Errorf("%s = %v after %v, want ErrLocked after %v", name, err, waited, tc.wait)
				}
			}
		}
	})
}

func TestNormalizeAddress(t *testing.T) {
	for in, want := range map[string]string{
		" http://localhost:7744/ ":  "http://localhost:7744",
		"http://127.0.0.1:80":       "http://127.0.0.1",
		"http://[::1]:7744":         "http://[::1]:7744",
		"http://[::1]":              "http://[::1]",
		"https://Board.Example:443": "https://board.example",
		"https://board.example:8":   "https://board.example:8",
	} {
		if got, err := NormalizeAddress(in); err != nil || got != want {
			t.Errorf("NormalizeAddress(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "localhost:7744", "ftp://localhost", "http://", "http://board.example", "http://localhost.evil.example",
		"https://user:pw@board.example", "https://board.example/path", "https://board.example?x=1", "https://board.example#x", "https://[fe80::1%25eth0]:9", "http://[::1",
	} {
		_, err := NormalizeAddress(in)
		wantCode(t, err, contract.InvalidInput)
	}
}

func TestReadingWhileSavingNeverFails(t *testing.T) {
	s := newPatientStore(t.TempDir())
	instance := Instance{Address: "http://localhost:7744", UID: "u"}
	if err := s.SaveConfirmed(instance); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(done)
		for range 200 {
			if err := s.SaveConfirmed(instance); err != nil {
				t.Errorf("save: %v", err)
				return
			}
		}
	})
	wg.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, err := s.Find(instance.Address); err != nil {
				t.Errorf("read: %v", err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	wg.Wait()
}
