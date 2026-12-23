package repoinit

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"runtime"
	"strings"
	"testing"
)

const (
	claudeSection = "<!-- jobboard:begin v1 -->\nUse `jobboard claim-next`.\n<!-- jobboard:end -->"
	skillPath     = ".claude/skills/jobboard/SKILL.md"
)

func TestFreshInstall(t *testing.T) {
	r := newTestRepo(t)
	plan := r.planInstall(testTemplates(), testConfig("codex", "claude", "claude"))
	want := strings.Join([]string{
		"update section .gitignore", "create .jobboard/start.cmd", "create .jobboard/start.sh",
		"create " + skillPath, "update section CLAUDE.md", "update section AGENTS.md",
		"create .codex/hooks.json", "create .jobboard/config.json",
	}, "\n")
	if got := summary(plan); got != want {
		t.Fatalf("plan:\n%s\nwant:\n%s", got, want)
	}
	if files := r.files(); len(files) != 0 {
		t.Fatalf("planning wrote %v", files)
	}
	r.install(testTemplates(), testConfig("codex", "claude", "claude"))
	if got := r.read("CLAUDE.md"); got != claudeSection+"\n" {
		t.Errorf("CLAUDE.md = %q", got)
	}
	if got := r.read(".gitignore"); got != "# jobboard:begin v1\n/.jobboard/local/\n# jobboard:end\n" {
		t.Errorf(".gitignore = %q", got)
	}
	for name, prefix := range map[string]string{
		".jobboard/start.sh":    "#!/bin/sh\n# Managed by JobBoard 1.0.0 — do not edit; run \"jobboard repo upgrade\" (sha256:",
		".jobboard/start.cmd":   ":: Managed by JobBoard 1.0.0 — do not edit; run \"jobboard repo upgrade\" (sha256:",
		skillPath:               "---\n# Managed by JobBoard 1.0.0 — do not edit; run \"jobboard repo upgrade\" (sha256:",
		".jobboard/config.json": "{\n  \"managed_by\": \"Managed by JobBoard 1.0.0 — do not edit; run \\\"jobboard repo upgrade\\\" (sha256:",
		".codex/hooks.json":     "{\n  \"managed_by\": \"Managed by JobBoard 1.0.0 — ",
	} {
		if got := r.read(name); !strings.HasPrefix(got, prefix) {
			t.Errorf("%s starts wrong:\n%s", name, got)
		}
	}
	if got := r.read(".jobboard/start.cmd"); strings.Count(got, "\r\n") != 3 || strings.Count(got, "\n") != 3 {
		t.Errorf("start.cmd does not use CRLF only: %q", got)
	}
	if info, err := os.Stat(r.path(".jobboard/start.sh")); err != nil || (runtime.GOOS != "windows" && info.Mode()&0o100 == 0) {
		t.Errorf("start.sh is not executable: %v, %v", info.Mode(), err)
	}
}

func TestConfigFile(t *testing.T) {
	r := newTestRepo(t)
	if _, found, err := ReadConfig(r.dir); found || err != nil {
		t.Errorf("no configuration: %v, %v", found, err)
	}
	r.install(testTemplates(), testConfig("claude"))
	var fields map[string]any
	if err := json.Unmarshal([]byte(r.read(ConfigPath)), &fields); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"board": "GJ", "instance": "Home <1>", "instance_uid": "u1", "address": "http://localhost:7744", "integration_version": testVersion,
	} {
		if fields[key] != want {
			t.Errorf("%s = %v, want %q", key, fields[key], want)
		}
	}
	got, found, err := ReadConfig(r.dir)
	if err != nil || !found || got.Board != "GJ" || len(got.Agents) != 1 || got.Agents[0] != "claude" {
		t.Errorf("ReadConfig = %+v, %v, %v", got, found, err)
	}
	r.write(ConfigPath, `{"board":`)
	if _, found, err := ReadConfig(r.dir); !found || err == nil {
		t.Errorf("broken configuration: %v, %v", found, err)
	}
}

func TestInstallRefusesABadConfiguration(t *testing.T) {
	r := newTestRepo(t)
	for name, change := range map[string]func(*Config){
		"board":            func(c *Config) { c.Board = "gj" },
		"instance":         func(c *Config) { c.Instance = " " },
		"instance uid":     func(c *Config) { c.InstanceUID = "" },
		"version":          func(c *Config) { c.IntegrationVersion = "1 -->\n" },
		"address":          func(c *Config) { c.Address = "https://user:pass@example.com" },
		"secret":           func(c *Config) { c.Instance = "jbt" + "_" + strings.Repeat("a1", 16) },
		"agent":            func(c *Config) { c.Agents = []string{"gemini"} },
		"agent for common": func(c *Config) { c.Agents = []string{CommonProduct} },
	} {
		config := testConfig("claude")
		change(&config)
		if _, err := PlanInstall(r.dir, testTemplates(), config); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := PlanInstall(t.TempDir(), testTemplates(), testConfig()); !errors.Is(err, ErrNotRepository) {
		t.Errorf("outside a repository: %v", err)
	}
}

func TestLineEndingsAreNotAnEdit(t *testing.T) {
	r := newTestRepo(t)
	r.install(testTemplates(), testConfig("claude", "codex"))
	for name, content := range r.files() {
		if !strings.HasSuffix(name, "/") {
			r.write(name, toCRLF(toLF(content)))
		}
	}
	if plan := r.planInstall(testTemplates(), testConfig("claude", "codex")); !plan.Empty() {
		t.Errorf("CRLF checkout:\n%s", plan.Preview())
	}
	if got := r.planInstall(testTemplates(), upgraded(testConfig("claude", "codex"))).NeedsConfirmation(); len(got) != 0 {
		t.Errorf("CRLF checkout needs confirmation: %+v", got)
	}
	for name, content := range r.files() {
		if !strings.HasSuffix(name, "/") {
			r.write(name, toLF(content))
		}
	}
	if plan := r.planInstall(testTemplates(), testConfig("claude", "codex")); !plan.Empty() {
		t.Errorf("LF checkout:\n%s", plan.Preview())
	}
}

func TestUpgrade(t *testing.T) {
	r := newTestRepo(t)
	r.write("CLAUDE.md", "# Mine\r\n")
	r.install(testTemplates(), testConfig("claude"))
	next := withContent(withContent(testTemplates(), "CLAUDE.md", "New\ntext\n"), ".jobboard/start.sh", "#!/bin/sh\necho new\n")
	plan := r.planInstall(next, upgraded(testConfig("claude")))
	if len(plan.NeedsConfirmation()) != 0 {
		t.Fatalf("an untouched repository needs confirmation:\n%s", plan.Preview())
	}
	r.install(next, upgraded(testConfig("claude")))
	if got := r.read("CLAUDE.md"); got != "# Mine\r\n<!-- jobboard:begin v1 -->\r\nNew\r\ntext\r\n<!-- jobboard:end -->\r\n" {
		t.Errorf("CLAUDE.md = %q", got)
	}
	if got := r.read(".jobboard/start.sh"); !strings.Contains(got, "JobBoard 1.1.0") || !strings.HasSuffix(got, "echo new\n") {
		t.Errorf("start.sh = %q", got)
	}
}

func TestHandEditsNeedConfirmation(t *testing.T) {
	r := newTestRepo(t)
	config := testConfig("claude")
	r.write(".jobboard/start.cmd", "my own script\r\n")
	first := r.planInstall(testTemplates(), config)
	if got := summary(first); !strings.Contains(got, "update .jobboard/start.cmd [not managed by JobBoard]") {
		t.Fatalf("plan:\n%s", got)
	}
	r.apply(first, ".jobboard/start.cmd")
	r.write(skillPath, r.read(skillPath)+"My note\n")
	r.write("CLAUDE.md", strings.Replace(r.read("CLAUDE.md"), "claim-next", "my-way", 1))
	r.write(ConfigPath, strings.Replace(r.read(ConfigPath), "7744", "9999", 1))
	edited := r.files()

	plan := r.planInstall(testTemplates(), config)
	want := "update " + skillPath + " [modified]\nupdate section CLAUDE.md [modified]\nupdate .jobboard/config.json [modified]"
	if got := summary(plan); got != want {
		t.Fatalf("plan:\n%s\nwant:\n%s", got, want)
	}
	preview := plan.Preview()
	for _, part := range []string{
		"update          " + skillPath + " (modified by hand; needs confirmation)\n",
		"--- a/" + skillPath + "\n+++ b/" + skillPath + "\n",
		"-My note\n", "-Use `jobboard my-way`.\n+Use `jobboard claim-next`.\n",
	} {
		if !strings.Contains(preview, part) {
			t.Errorf("the preview misses %q:\n%s", part, preview)
		}
	}
	if err := plan.Apply(skillPath, ConfigPath); !errors.Is(err, ErrUnconfirmed) || !strings.Contains(err.Error(), "CLAUDE.md") {
		t.Errorf("err = %v, want ErrUnconfirmed", err)
	}
	if !maps.Equal(edited, r.files()) {
		t.Error("an unconfirmed plan changed the repository")
	}
	r.apply(plan.Without("CLAUDE.md"), skillPath, ConfigPath)
	if got := r.read("CLAUDE.md"); got != edited["CLAUDE.md"] {
		t.Errorf("the file that was left out changed: %q", got)
	}
	left := r.planInstall(testTemplates(), config)
	if got := summary(left); got != "update section CLAUDE.md [modified]" {
		t.Errorf("after leaving a file out:\n%s", got)
	}
	r.apply(left, "CLAUDE.md")
	if got := r.read("CLAUDE.md"); got != claudeSection+"\n" {
		t.Errorf("CLAUDE.md = %q", got)
	}
}

func TestSectionWithoutARecordNeedsConfirmation(t *testing.T) {
	r := newTestRepo(t)
	r.write("CLAUDE.md", "<!-- jobboard:begin v1 -->\nunknown\n<!-- jobboard:end -->\n")
	if got := summary(r.planInstall(testTemplates(), testConfig("claude"))); !strings.Contains(got, "update section CLAUDE.md [modified]") {
		t.Errorf("plan:\n%s", got)
	}
}

func TestDeselectedAndDroppedTemplatesAreRemoved(t *testing.T) {
	r := newTestRepo(t)
	r.write("AGENTS.md", "Mine\n")
	r.install(testTemplates(), testConfig("claude", "codex"))
	kept := testTemplates()[1:]
	r.apply(r.planInstall(kept, testConfig("claude")))
	files := r.files()
	for _, gone := range []string{".gitignore", ".codex/hooks.json", ".codex/"} {
		if _, ok := files[gone]; ok {
			t.Errorf("%s is still there", gone)
		}
	}
	if files["AGENTS.md"] != "Mine\n" || files["CLAUDE.md"] == "" {
		t.Errorf("files = %v", files)
	}
	if plan := r.planInstall(kept, testConfig("claude")); !plan.Empty() {
		t.Errorf("second run:\n%s", plan.Preview())
	}
}

func TestRemoveRestoresTheRepository(t *testing.T) {
	r := newTestRepo(t)
	r.write("CLAUDE.md", "# Mine\r\nno final newline")
	r.write("AGENTS.md", "# Mine\n\n")
	r.write(".claude/settings.json", "{}")
	before := r.files()
	r.install(testTemplates(), testConfig("claude", "codex"))
	r.apply(r.planRemove(testTemplates()))
	if got := r.files(); !maps.Equal(got, before) {
		t.Errorf("after remove: %q\nwant %q", got, before)
	}
	if plan := r.planRemove(testTemplates()); !plan.Empty() || !strings.Contains(plan.Preview(), "Nothing to change") {
		t.Errorf("second remove:\n%s", plan.Preview())
	}
}

func TestRemoveUsesTheRecordAndKeepsWhatIsNotManaged(t *testing.T) {
	r := newTestRepo(t)
	r.install(testTemplates(), testConfig("claude"))
	r.write(".jobboard/start.sh", "#!/bin/sh\nmine\n")
	r.write(skillPath, r.read(skillPath)+"My note\n")
	r.write(".jobboard/local/state", "x")
	plan := r.planRemove(nil)
	want := "remove " + skillPath + " [modified]\nremove section .gitignore\nremove .jobboard/start.cmd\nremove section CLAUDE.md\nremove .jobboard/config.json"
	if got := summary(plan); got != want {
		t.Fatalf("plan:\n%s\nwant:\n%s", got, want)
	}
	if len(plan.Kept) != 1 || plan.Kept[0] != ".jobboard/start.sh" || !strings.Contains(plan.Preview(), "keep            .jobboard/start.sh") {
		t.Errorf("kept %v", plan.Kept)
	}
	if err := plan.Apply(); !errors.Is(err, ErrUnconfirmed) {
		t.Errorf("err = %v", err)
	}
	r.apply(plan, skillPath)
	if got := r.files(); len(got) != 4 || got[".jobboard/start.sh"] == "" || got[".jobboard/local/state"] != "x" {
		t.Errorf("files = %v", got)
	}
}

func TestRecordedPathsAreNotTrusted(t *testing.T) {
	r := newTestRepo(t)
	sealed, err := seal("x.sh", "echo\n", testVersion)
	if err != nil {
		t.Fatal(err)
	}
	outside := newTestRepo(t)
	outside.write("x.sh", sealed)
	r.write(".git/hooks/x.sh", sealed)
	r.write("mine.txt", "mine")
	record := `{"files":["../x.sh",".git/hooks/x.sh",".GIT/hooks/x.sh","mine.txt","` + strings.ReplaceAll(outside.path("x.sh"), `\`, `/`) + `"],"sections":{"mine.txt":"","../x.sh":""}}`
	r.write(ConfigPath, record)
	plan := r.planRemove(nil)
	if got := summary(plan); got != "remove .jobboard/config.json [not managed by JobBoard]" {
		t.Errorf("plan:\n%s", got)
	}
}

func TestEmbeddedTemplates(t *testing.T) {
	templates, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	r := newTestRepo(t)
	r.install(templates, testConfig())
	if got := r.read(".gitignore"); !strings.Contains(got, "\n/.jobboard/local/\n") {
		t.Errorf(".gitignore = %q", got)
	}
	r.apply(r.planRemove(templates))
	if got := r.files(); len(got) != 0 {
		t.Errorf("after remove: %v", got)
	}
}
