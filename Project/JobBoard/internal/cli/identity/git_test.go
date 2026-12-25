package identity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
)

func TestMain(m *testing.M) {
	if err := errors.Join(os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull), os.Setenv("GIT_CONFIG_NOSYSTEM", "1")); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := NewGitWorktree(dir).git(t.Context(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func newRepository(t *testing.T) (main, linked string) {
	t.Helper()
	base := t.TempDir()
	main, linked = filepath.Join(base, "main"), filepath.Join(base, "feat-login")
	mustGit(t, base, "init", "-q", main)
	mustGit(t, main, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "first")
	mustGit(t, main, "worktree", "add", "-q", linked)
	return main, linked
}

func save(t *testing.T, dir string, record Record) {
	t.Helper()
	g := NewGitWorktree(dir)
	release, err := g.Reserve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(g.Save(t.Context(), record), release()); err != nil {
		t.Fatal(err)
	}
}

func wantRecord(t *testing.T, dir string, want Record) {
	t.Helper()
	if got, err := NewGitWorktree(dir).Read(t.Context()); err != nil || got != want {
		t.Errorf("%s: record = %+v, %v; want %+v", filepath.Base(dir), got, err, want)
	}
}

func TestEachWorktreeHasItsOwnRecord(t *testing.T) {
	t.Parallel()
	main, linked := newRepository(t)
	if got := NewGitWorktree(linked).Folder(); got != "feat-login" {
		t.Errorf("folder = %q", got)
	}
	wantRecord(t, main, Record{})
	wantRecord(t, linked, Record{})
	first, second := Record{WorktreeID: "w_1", InstanceUID: "u1"}, Record{WorktreeID: "w_2", InstanceUID: "u1"}
	save(t, linked, first)
	wantRecord(t, linked, first)
	wantRecord(t, main, Record{})
	save(t, main, second)
	wantRecord(t, linked, first)
	wantRecord(t, main, second)
	later := filepath.Join(filepath.Dir(main), "later")
	mustGit(t, main, "worktree", "add", "-q", later)
	wantRecord(t, later, Record{})
	copied := filepath.Join(filepath.Dir(main), "copied")
	mustGit(t, linked, "worktree", "add", "-q", copied)
	if got, err := NewGitWorktree(copied).setting(t.Context(), "--worktree", "--get", worktreeIDSetting); err != nil || got != "w_1" {
		t.Logf("this git does not copy worktree settings: %q, %v", got, err)
	}
	wantRecord(t, copied, Record{})
	third := Record{WorktreeID: "w_3", InstanceUID: "u2"}
	save(t, copied, third)
	wantRecord(t, copied, third)
	wantRecord(t, linked, first)
	moved := filepath.Join(filepath.Dir(main), "moved")
	mustGit(t, main, "worktree", "move", copied, moved)
	wantRecord(t, moved, third)
}

func TestSharedSettingsAreNoIdentity(t *testing.T) {
	t.Parallel()
	main, linked := newRepository(t)
	mustGit(t, main, "config", "--local", worktreeIDSetting, "w_shared")
	wantRecord(t, main, Record{})
	wantRecord(t, linked, Record{})
	mustGit(t, main, "config", "--local", worktreeConfig, "true")
	wantRecord(t, main, Record{})
	wantRecord(t, linked, Record{})
}

func TestBareRepositoryKeepsWorking(t *testing.T) {
	t.Parallel()
	main, _ := newRepository(t)
	base := filepath.Dir(main)
	bare, tree := filepath.Join(base, "bare.git"), filepath.Join(base, "tree")
	mustGit(t, base, "clone", "-q", "--bare", main, bare)
	mustGit(t, bare, "worktree", "add", "-q", "-b", "work", tree)
	save(t, tree, Record{WorktreeID: "w_1", InstanceUID: "u1"})
	wantRecord(t, tree, Record{WorktreeID: "w_1", InstanceUID: "u1"})
	mustGit(t, tree, "status")
	if got := mustGit(t, bare, "rev-parse", "--is-bare-repository"); got != "true" {
		t.Errorf("the bare repository is bare = %s", got)
	}
	if got := mustGit(t, tree, "rev-parse", "--is-bare-repository"); got != "false" {
		t.Errorf("its worktree is bare = %s", got)
	}
}

func TestReadingFailsWhenGitCannotTell(t *testing.T) {
	t.Parallel()
	_, linked := newRepository(t)
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: nowhere"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewGitWorktree(linked).Read(t.Context()); err == nil {
		t.Errorf("record = %+v, want an error", got)
	}
}

func TestEnvironmentCannotPointToAnotherRepository(t *testing.T) {
	main, linked := newRepository(t)
	save(t, main, Record{WorktreeID: "w_1", InstanceUID: "u1"})
	t.Setenv("GIT_DIR", filepath.Join(main, ".git"))
	wantRecord(t, linked, Record{})
}

func TestReserveWaitsForItsTurn(t *testing.T) {
	t.Parallel()
	_, linked := newRepository(t)
	g := NewGitWorktree(linked)
	release, err := g.Reserve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	lock := filepath.Join(mustGit(t, linked, "rev-parse", "--absolute-git-dir"), enrollLockFile)
	if _, err := WaitForLock(short, lock); !errors.Is(err, filelock.ErrLocked) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("while reserved: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if release, err = g.Reserve(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreesCanEnrollAtTheSameTime(t *testing.T) {
	t.Parallel()
	main, linked := newRepository(t)
	var wg sync.WaitGroup
	for dir, id := range map[string]string{main: "w_1", linked: "w_2"} {
		wg.Go(func() {
			g := NewGitWorktree(dir)
			release, err := g.Reserve(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			if err := errors.Join(g.Save(t.Context(), Record{WorktreeID: id, InstanceUID: "u1"}), release()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	wantRecord(t, main, Record{WorktreeID: "w_1", InstanceUID: "u1"})
	wantRecord(t, linked, Record{WorktreeID: "w_2", InstanceUID: "u1"})
}

func TestAFileIsNoTerminal(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if isTerminal(file) {
		t.Error("a file counts as a terminal")
	}
}

func TestBranchAndGitDirOfTheWorktree(t *testing.T) {
	main, linked := newRepository(t)
	want := func(dir, branch string) {
		t.Helper()
		if got, err := NewGitWorktree(dir).Branch(t.Context()); err != nil || got != branch {
			t.Errorf("branch = %q, %v; want %q", got, err, branch)
		}
	}
	mustGit(t, main, "checkout", "-q", "-b", "feat/one")
	want(main, "feat/one")
	want(linked, "feat-login")
	mustGit(t, linked, "checkout", "-q", "--detach")
	want(linked, "")
	if _, err := NewGitWorktree(t.TempDir()).Branch(t.Context()); err == nil {
		t.Error("a folder outside any repository has a branch")
	}
	own, err := NewGitWorktree(main).OwnGitDir(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewGitWorktree(linked).OwnGitDir(t.Context())
	if err != nil || own == other || !filepath.IsAbs(own) || !filepath.IsAbs(other) {
		t.Errorf("git folders = %q and %q, %v", own, other, err)
	}
}

func TestRemoteURLs(t *testing.T) {
	main, linked := newRepository(t)
	want := func(urls ...string) {
		t.Helper()
		if got, err := NewGitWorktree(linked).RemoteURLs(t.Context()); err != nil || !slices.Equal(got, urls) {
			t.Errorf("remotes = %q, %v; want %q", got, err, urls)
		}
	}
	want()
	mustGit(t, main, "remote", "add", "origin", "https://github.com/me/fork.git")
	mustGit(t, main, "remote", "add", "upstream", "git@github.com:them/repo.git")
	want("https://github.com/me/fork.git", "git@github.com:them/repo.git")
}

func TestTheDefaultBranchIsTheOneOfTheRemote(t *testing.T) {
	t.Parallel()
	main, linked := newRepository(t)
	branch := func(dir, want string) {
		t.Helper()
		if got, err := NewGitWorktree(dir).DefaultBranch(t.Context()); err != nil || got != want {
			t.Errorf("default branch = %q, %v; want %q", got, err, want)
		}
	}
	branch(linked, "feat-login")
	mustGit(t, main, "update-ref", "refs/remotes/origin/release/next", "HEAD")
	mustGit(t, main, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/release/next")
	branch(linked, "release/next")
	mustGit(t, main, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	mustGit(t, linked, "checkout", "-q", "--detach")
	branch(linked, "")
}

func TestCommitTakesOnlyTheGivenFiles(t *testing.T) {
	t.Parallel()
	_, dir := newRepository(t)
	mustGit(t, dir, "config", "user.name", "t")
	mustGit(t, dir, "config", "user.email", "t@example.invalid")
	for _, name := range []string{"ours one.md", "ours.md", "theirs.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, dir, "add", "theirs.md")
	tree := NewGitWorktree(dir)
	ours := []string{"ours one.md", "ours.md"}
	if got, err := tree.Changed(t.Context(), append(ours, "missing.md")); err != nil || !slices.Equal(got, ours) {
		t.Errorf("changed = %q, %v", got, err)
	}
	if got, err := tree.Ignored(t.Context(), ours); err != nil || len(got) != 0 {
		t.Errorf("ignored = %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ours*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := tree.Ignored(t.Context(), append(ours, "missing.md")); err != nil || !slices.Equal(got, ours) {
		t.Errorf("ignored = %q, %v", got, err)
	}
	if err := os.Remove(filepath.Join(dir, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if err := tree.Commit(t.Context(), "Set up", ours); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, dir, "show", "--name-only", "--format=%s"); got != "Set up\n\nours one.md\nours.md" {
		t.Errorf("commit = %q", got)
	}
	if got := mustGit(t, dir, "diff", "--cached", "--name-only"); got != "theirs.md" {
		t.Errorf("still staged = %q", got)
	}
	if got, err := tree.Changed(t.Context(), ours); err != nil || len(got) != 0 {
		t.Errorf("changed after the commit = %q, %v", got, err)
	}
}
