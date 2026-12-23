package repoinit

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testVersion = "1.0.0"

type testRepo struct {
	*testing.T
	dir string
}

func newTestRepo(t *testing.T) testRepo {
	t.Helper()
	r := testRepo{T: t, dir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(r.dir, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r testRepo) path(name string) string {
	return filepath.Join(r.dir, filepath.FromSlash(name))
}

func (r testRepo) write(name, content string) {
	r.Helper()
	if err := os.MkdirAll(filepath.Dir(r.path(name)), 0o750); err != nil {
		r.Fatal(err)
	}
	if err := os.WriteFile(r.path(name), []byte(content), 0o600); err != nil {
		r.Fatal(err)
	}
}

func (r testRepo) read(name string) string {
	r.Helper()
	content, err := os.ReadFile(r.path(name))
	if err != nil {
		r.Fatal(err)
	}
	return string(content)
}

func (r testRepo) files() map[string]string {
	r.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(r.dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(r.dir, name)
		if err != nil || rel == "." || rel == ".git" {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			files[rel+"/"] = ""
			return nil
		}
		files[rel] = r.read(rel)
		return nil
	})
	if err != nil {
		r.Fatal(err)
	}
	return files
}

func (r testRepo) planInstall(templates []Template, config Config) Plan {
	r.Helper()
	plan, err := PlanInstall(r.dir, templates, config)
	if err != nil {
		r.Fatal(err)
	}
	return plan
}

func (r testRepo) planRemove(templates []Template) Plan {
	r.Helper()
	plan, err := PlanRemove(r.dir, templates)
	if err != nil {
		r.Fatal(err)
	}
	return plan
}

func (r testRepo) without(plan Plan, paths ...string) Plan {
	r.Helper()
	plan, err := plan.Without(paths...)
	if err != nil {
		r.Fatal(err)
	}
	return plan
}

func (r testRepo) apply(plan Plan, confirmed ...string) {
	r.Helper()
	if err := plan.Apply(confirmed...); err != nil {
		r.Fatal(err)
	}
}

func (r testRepo) install(templates []Template, config Config) {
	r.Helper()
	r.apply(r.planInstall(templates, config))
	if again := r.planInstall(templates, config); !again.Empty() {
		r.Fatalf("a second run is not empty:\n%s", again.Preview())
	}
}

func testConfig(agents ...string) Config {
	return Config{
		Board: "GJ", Instance: "Home <1>", InstanceUID: "u1", Address: "http://localhost:7744",
		Agents: agents, IntegrationVersion: testVersion,
	}
}

func upgraded(config Config) Config {
	config.IntegrationVersion = "1.1.0"
	return config
}

func testTemplates() []Template {
	return []Template{
		{Product: CommonProduct, Path: ".gitignore", Kind: KindSection, Content: "/.jobboard/local/\n"},
		{Product: CommonProduct, Path: ".jobboard/start.cmd", Content: "@echo off\necho start\n"},
		{Product: CommonProduct, Path: ".jobboard/start.sh", Content: "#!/bin/sh\necho start\n"},
		{Product: "claude", Path: ".claude/skills/jobboard/SKILL.md", Content: "---\nname: jobboard\n---\n# Work\n"},
		{Product: "claude", Path: "CLAUDE.md", Kind: KindSection, Content: "Use `jobboard claim-next`.\n"},
		{Product: "codex", Path: "AGENTS.md", Kind: KindSection, Content: "Use `jobboard claim-next`."},
		{Product: "codex", Path: ".codex/hooks.json", Content: "{\n  \"hooks\": []\n}\n"},
	}
}

func withContent(templates []Template, name, content string) []Template {
	changed := append([]Template{}, templates...)
	for i := range changed {
		if changed[i].Path == name {
			changed[i].Content = content
		}
	}
	return changed
}

func summary(plan Plan) string {
	var lines []string
	for _, op := range plan.Operations {
		line := string(op.Action) + " " + op.Path
		if op.Conflict != ConflictNone {
			line += " [" + string(op.Conflict) + "]"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
