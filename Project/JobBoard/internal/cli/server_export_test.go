package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func hostCommand(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(BuildInfo{Version: "test"}, &stdout, &stderr)
	root.SetArgs(append([]string{"server"}, args...))
	err := root.Execute()
	return stdout.String(), err
}

func changeDataDir(t *testing.T, dir, query string) {
	t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test", ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Task.Writer.Exec(query); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestServerExportAndImport(t *testing.T) {
	source, target, out := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "out")
	newMaintenanceDataDir(t, source, true)
	newMaintenanceDataDir(t, target, true)
	changeDataDir(t, source, `INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('zoe', 'zoe', 'human', 1);
		INSERT INTO board (key, name, created_at, created_by, updated_at) VALUES ('GJ', 'Giraffe', 1, 1, 1)`)

	if text, err := hostCommand("export", out, "--board", "nope", "--data-dir", source); contract.CodeOf(err) != contract.NotFound || text != "" {
		t.Errorf("an unknown board: %q, %v", text, err)
	}
	if _, err := hostCommand("export", out, "--board", " ", "--data-dir", source); err == nil {
		t.Error("an empty board key exported something")
	}
	if text, err := hostCommand("export", out, "--board", "gj", "--data-dir", source); err != nil || text != "Exported board GJ to "+out+"\n" {
		t.Errorf("export: %q, %v", text, err)
	}
	if _, err := hostCommand("export", out, "--data-dir", source); contract.CodeOf(err) != contract.InvalidInput {
		t.Errorf("a used folder: %v", err)
	}
	want := "Imported board GJ with 0 tickets.\nAdded without credentials: zoe\n" +
		"A human among them signs in with a code from jobboard server recovery-code <account>; agents enroll again.\n" +
		"The added humans are now members of every board of this instance.\n"
	if text, err := hostCommand("import", out, "--data-dir", target); err != nil || text != want {
		t.Errorf("import: %q, %v", text, err)
	}
	if text, err := hostCommand("import", out, "--data-dir", target); contract.CodeOf(err) != contract.Conflict || text != "" {
		t.Errorf("a second import: %q, %v", text, err)
	}

	whole := filepath.Join(t.TempDir(), "whole")
	text, err := hostCommand("export", whole, "--json", "--data-dir", source)
	var answer struct {
		Data exportData `json:"data"`
	}
	if err != nil || json.Unmarshal([]byte(text), &answer) != nil || answer.Data.Path != whole || answer.Data.Scope != "instance" || answer.Data.FormatVersion != 1 {
		t.Errorf("export --json: %q, %v", text, err)
	}
	if err := os.Remove(filepath.Join(whole, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if text, err := hostCommand("import", filepath.Join(whole, "nowhere"), "--data-dir", target); contract.CodeOf(err) != contract.InvalidInput || text != "" || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("a missing folder: %q, %v", text, err)
	}
	if _, err := hostCommand("import", whole, "--data-dir", target); contract.CodeOf(err) != contract.InvalidInput {
		t.Errorf("an incomplete export: %v", err)
	}
}

func TestServerExportRefusesALastIDAboveTheLimit(t *testing.T) {
	source, out := t.TempDir(), filepath.Join(t.TempDir(), "out")
	newMaintenanceDataDir(t, source, true)
	changeDataDir(t, source, `DELETE FROM sqlite_sequence WHERE name = 'subtask'; INSERT INTO sqlite_sequence (name, seq) VALUES ('subtask', (1 << 48) + 1)`)
	text, err := hostCommand("export", out, "--data-dir", source)
	if contract.CodeOf(err) != contract.InvalidInput || text != "" || !strings.Contains(err.Error(), "the last ID of subtask") {
		t.Errorf("export: %q, %v", text, err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused export left its folder: %v", err)
	}
}

func TestServerImportNamesTheSettingsTakenOver(t *testing.T) {
	source, out := t.TempDir(), filepath.Join(t.TempDir(), "out")
	newMaintenanceDataDir(t, source, true)
	const line = "Instance settings taken over: "
	set := `INSERT INTO instance_setting (key, value, updated_at) VALUES ('auto_close_after_ms', '1000', 1)`
	changeDataDir(t, source, set)
	if _, err := hostCommand("export", out, "--data-dir", source); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		prepare string
		want    []string
	}{
		"taken over":            {"", []string{"auto_close_after_ms"}},
		"set on the target too": {set, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			plain, asJSON := t.TempDir(), t.TempDir()
			for _, dir := range []string{plain, asJSON} {
				newMaintenanceDataDir(t, dir, true)
				if c.prepare != "" {
					changeDataDir(t, dir, c.prepare)
				}
			}
			text, err := hostCommand("import", out, "--data-dir", plain)
			if err != nil || strings.Contains(text, line) != (len(c.want) > 0) || !strings.Contains(text, line+strings.Join(c.want, ", ")) && len(c.want) > 0 {
				t.Errorf("import: %q, %v", text, err)
			}
			text, err = hostCommand("import", out, "--json", "--data-dir", asJSON)
			var answer struct {
				Data struct {
					Settings []string `json:"instance_settings"`
				} `json:"data"`
			}
			if err != nil || json.Unmarshal([]byte(text), &answer) != nil || answer.Data.Settings == nil || !slices.Equal(answer.Data.Settings, c.want) {
				t.Errorf("import --json: %q, %v", text, err)
			}
		})
	}
}
