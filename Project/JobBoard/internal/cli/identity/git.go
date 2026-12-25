package identity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
)

const (
	worktreeIDSetting   = "jobboard.worktreeId"
	instanceUIDSetting  = "jobboard.instanceUid"
	issuedForSetting    = "jobboard.issuedFor"
	worktreeConfig      = "extensions.worktreeConfig"
	worktreeConfigFile  = "config.worktree"
	enrollLockFile      = "jobboard-enroll.lock"
	configLockFile      = "jobboard-config.lock"
	lockPoll            = 50 * time.Millisecond
	lockWait            = 2 * time.Minute
	gitNotFoundExitCode = 1
	statusPrefix        = len("XY ")
)

type GitWorktree struct {
	root string
}

func NewGitWorktree(root string) GitWorktree {
	return GitWorktree{root: root}
}

func (g GitWorktree) Folder() string {
	return filepath.Base(g.root)
}

func (g GitWorktree) Branch(ctx context.Context) (string, error) {
	branch, err := g.git(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == gitNotFoundExitCode {
		return "", nil
	}
	return branch, err
}

func (g GitWorktree) DefaultBranch(ctx context.Context) (string, error) {
	const remote = "refs/remotes/origin/"
	head, err := g.git(ctx, "symbolic-ref", "--quiet", remote+"HEAD")
	if branch, found := strings.CutPrefix(head, remote); err == nil && found {
		return branch, nil
	}
	return g.Branch(ctx)
}

func (g GitWorktree) Changed(ctx context.Context, paths []string) ([]string, error) {
	listed, err := g.git(ctx, append([]string{"status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--"}, paths...)...)
	var changed []string
	for entry := range strings.SplitSeq(listed, "\x00") {
		if len(entry) > statusPrefix {
			changed = append(changed, entry[statusPrefix:])
		}
	}
	return changed, err
}

func (g GitWorktree) Ignored(ctx context.Context, paths []string) ([]string, error) {
	listed, err := g.git(ctx, append([]string{"check-ignore", "--"}, paths...)...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == gitNotFoundExitCode {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(listed, func(r rune) bool { return r == '\n' || r == '\r' }), nil
}

func (g GitWorktree) Commit(ctx context.Context, message string, paths []string) error {
	if _, err := g.git(ctx, append([]string{"add", "--"}, paths...)...); err != nil {
		return err
	}
	_, err := g.git(ctx, append([]string{"commit", "--quiet", "-m", message, "--"}, paths...)...)
	return err
}

func (g GitWorktree) OwnGitDir(ctx context.Context) (string, error) {
	return g.git(ctx, "rev-parse", "--absolute-git-dir")
}

func (g GitWorktree) RemoteURLs(ctx context.Context) ([]string, error) {
	listed, err := g.setting(ctx, "--get-regexp", `^remote\..*\.url$`)
	if err != nil {
		return nil, err
	}
	var urls []string
	for entry := range strings.Lines(listed) {
		if _, url, ok := strings.Cut(strings.TrimSpace(entry), " "); ok {
			urls = append(urls, url)
		}
	}
	return urls, nil
}

func (g GitWorktree) Read(ctx context.Context) (Record, error) {
	separate, err := g.hasOwnSettings(ctx)
	if err != nil || !separate {
		return Record{}, err
	}
	id, err := g.setting(ctx, "--worktree", "--get", worktreeIDSetting)
	if err != nil || id == "" {
		return Record{}, err
	}
	issuedFor, err := g.setting(ctx, "--worktree", "--get", issuedForSetting)
	if err != nil {
		return Record{}, err
	}
	place, err := g.placeInRepository(ctx)
	if err != nil || issuedFor != place {
		return Record{}, err
	}
	instance, err := g.setting(ctx, "--worktree", "--get", instanceUIDSetting)
	return Record{WorktreeID: id, InstanceUID: instance}, err
}

func (g GitWorktree) Reserve(ctx context.Context) (func() error, error) {
	dir, err := g.OwnGitDir(ctx)
	if err != nil {
		return nil, err
	}
	release, err := WaitForLock(ctx, filepath.Join(dir, enrollLockFile))
	if err != nil {
		return nil, err
	}
	if err := g.separateSettings(ctx); err != nil {
		return nil, errors.Join(err, release())
	}
	return release, nil
}

func (g GitWorktree) Save(ctx context.Context, record Record) error {
	place, err := g.placeInRepository(ctx)
	if err != nil {
		return err
	}
	for _, setting := range [][2]string{
		{worktreeIDSetting, ""},
		{instanceUIDSetting, record.InstanceUID},
		{issuedForSetting, place},
		{worktreeIDSetting, record.WorktreeID},
	} {
		if _, err := g.git(ctx, "config", "--worktree", setting[0], setting[1]); err != nil {
			return err
		}
	}
	return nil
}

func (g GitWorktree) placeInRepository(ctx context.Context) (string, error) {
	out, err := g.git(ctx, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return "", err
	}
	own, common, _ := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	place, err := filepath.Rel(common, own)
	return filepath.ToSlash(place), err
}

func (g GitWorktree) hasOwnSettings(ctx context.Context) (bool, error) {
	value, err := g.setting(ctx, "--local", "--type=bool", "--get", worktreeConfig)
	return value == "true", err
}

func (g GitWorktree) separateSettings(ctx context.Context) (err error) {
	if separate, err := g.hasOwnSettings(ctx); err != nil || separate {
		return err
	}
	common, err := g.git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	release, err := WaitForLock(ctx, filepath.Join(common, configLockFile))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	if separate, err := g.hasOwnSettings(ctx); err != nil || separate {
		return err
	}
	var moved []string
	for _, name := range []string{"core.bare", "core.worktree"} {
		value, err := g.setting(ctx, "--local", "--get", name)
		if err != nil {
			return err
		}
		if value == "" || name == "core.bare" && value != "true" {
			continue
		}
		if _, err := g.git(ctx, "config", "--file", filepath.Join(common, worktreeConfigFile), name, value); err != nil {
			return err
		}
		moved = append(moved, name)
	}
	if _, err := g.git(ctx, "config", "--local", worktreeConfig, "true"); err != nil {
		return err
	}
	for _, name := range moved {
		if _, err := g.git(ctx, "config", "--local", "--unset-all", name); err != nil {
			return err
		}
	}
	return nil
}

func (g GitWorktree) setting(ctx context.Context, args ...string) (string, error) {
	value, err := g.git(ctx, append([]string{"config"}, args...)...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == gitNotFoundExitCode {
		return "", nil
	}
	return value, err
}

func (g GitWorktree) git(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", g.root}, args...)...)
	cmd.Env = withoutRepositoryChoice(os.Environ())
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func withoutRepositoryChoice(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_CONFIG":
			return true
		}
		return false
	})
}

func WaitForLock(ctx context.Context, path string) (func() error, error) {
	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	for {
		release, err := filelock.TryLock(path)
		if !errors.Is(err, filelock.ErrLocked) {
			return release, err
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(err, ctx.Err())
		case <-time.After(lockPoll):
		}
	}
}
