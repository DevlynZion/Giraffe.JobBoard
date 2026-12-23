package repoinit

import (
	"errors"
	"maps"
	"os"
	"strings"
	"testing"
)

var errStop = errors.New("stop")

func TestApplyRefusesAChangedFile(t *testing.T) {
	for name, change := range map[string]func(testRepo){
		"edited":  func(r testRepo) { r.write("CLAUDE.md", "changed\n") },
		"created": func(r testRepo) { r.write(skillPath, "mine\n") },
		"deleted": func(r testRepo) {
			if err := os.Remove(r.path("CLAUDE.md")); err != nil {
				r.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTestRepo(t)
			r.write("CLAUDE.md", "mine\n")
			plan := r.planInstall(testTemplates(), testConfig("claude"))
			change(r)
			before := r.files()
			if err := plan.Apply(); !errors.Is(err, ErrChanged) {
				t.Errorf("err = %v, want ErrChanged", err)
			}
			if got := r.files(); !maps.Equal(got, before) {
				t.Errorf("files = %v, want %v", got, before)
			}
		})
	}
}

func TestApplyThatFailsHalfwayIsUndone(t *testing.T) {
	install := func(r testRepo) Plan { return r.planInstall(testTemplates(), testConfig("claude", "codex")) }
	upgrade := func(r testRepo) Plan {
		r.apply(install(r))
		return r.planInstall(testTemplates(), upgraded(testConfig("claude")))
	}
	remove := func(r testRepo) Plan {
		r.apply(install(r))
		return r.planRemove(testTemplates())
	}
	for name, build := range map[string]func(testRepo) Plan{"install": install, "upgrade": upgrade, "remove": remove} {
		for stop := range 8 {
			r := newTestRepo(t)
			r.write("CLAUDE.md", "mine")
			plan := build(r)
			if stop >= len(plan.Operations) {
				continue
			}
			before := r.files()
			count := 0
			err := plan.apply(nil, func(string) error {
				count++
				if count > stop {
					return errStop
				}
				return nil
			})
			if !errors.Is(err, errStop) {
				t.Errorf("%s, stopped at %d: %v", name, stop, err)
			}
			if got := r.files(); !maps.Equal(got, before) {
				t.Errorf("%s, stopped at %d: files %q\nwant %q", name, stop, got, before)
			}
		}
	}
}

func TestApplySeesAFileChangedWhileItRuns(t *testing.T) {
	r := newTestRepo(t)
	r.write("CLAUDE.md", "mine\n")
	plan := r.planInstall(testTemplates(), testConfig("claude"))
	err := plan.apply(nil, func(name string) error {
		if name == "CLAUDE.md" {
			r.write("CLAUDE.md", "saved in between\n")
			r.write(".gitignore", "also saved\n")
		}
		return nil
	})
	if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), ".gitignore was changed and could not be put back") {
		t.Errorf("err = %v", err)
	}
	want := map[string]string{"CLAUDE.md": "saved in between\n", ".gitignore": "also saved\n"}
	if got := r.files(); !maps.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

func TestApplyReplacesAReadOnlyFile(t *testing.T) {
	r := newTestRepo(t)
	r.write("CLAUDE.md", "mine\n")
	if err := os.Chmod(r.path("CLAUDE.md"), 0o400); err != nil {
		t.Fatal(err)
	}
	r.install(testTemplates(), testConfig("claude"))
	info, err := os.Stat(r.path("CLAUDE.md"))
	if err != nil || info.Mode().Perm()&0o200 != 0 {
		t.Errorf("mode %v, %v; want it still read-only", info.Mode(), err)
	}
	r.apply(r.planRemove(testTemplates()))
	if got := r.read("CLAUDE.md"); got != "mine\n" {
		t.Errorf("CLAUDE.md = %q", got)
	}
}

func TestLinksAreNotFollowed(t *testing.T) {
	outside := newTestRepo(t)
	outside.write("target.md", "theirs\n")
	link := func(r testRepo, target, name string) {
		r.Helper()
		if err := os.Symlink(target, r.path(name)); err != nil {
			r.Skipf("no symbolic links here: %v", err)
		}
	}
	for name, prepare := range map[string]func(testRepo){
		"file to outside":   func(r testRepo) { link(r, outside.path("target.md"), "CLAUDE.md") },
		"folder to outside": func(r testRepo) { link(r, outside.dir, ".claude") },
		"file to inside": func(r testRepo) {
			r.write("mine.md", "mine\n")
			link(r, "mine.md", "CLAUDE.md")
		},
		"dangling": func(r testRepo) { link(r, "nowhere", "CLAUDE.md") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newTestRepo(t)
			prepare(r)
			if _, err := PlanInstall(r.dir, testTemplates(), testConfig("claude")); !errors.Is(err, ErrUnsafePath) {
				t.Errorf("err = %v, want ErrUnsafePath", err)
			}
			if plan := r.planRemove(testTemplates()); !plan.Empty() {
				t.Errorf("remove plans:\n%s", summary(plan))
			}
		})
	}
	r := newTestRepo(t)
	plan := r.planInstall(testTemplates(), testConfig("claude"))
	link(r, outside.dir, ".claude")
	if err := plan.Apply(); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("a link made after the plan: %v, want ErrUnsafePath", err)
	}
	if got := outside.files(); len(got) != 1 || got["target.md"] != "theirs\n" {
		t.Errorf("outside = %v", got)
	}
}

func TestFoldersAndFilesInTheWay(t *testing.T) {
	r := newTestRepo(t)
	r.write("CLAUDE.md/x", "mine")
	if _, err := PlanInstall(r.dir, testTemplates(), testConfig("claude")); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("a folder at a file's path: %v", err)
	}
	r = newTestRepo(t)
	r.write(".claude", "mine")
	if _, err := PlanInstall(r.dir, testTemplates(), testConfig("claude")); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("a file at a folder's path: %v", err)
	}
}
