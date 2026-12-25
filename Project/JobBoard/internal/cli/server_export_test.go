package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

func TestServerExportAndImport(t *testing.T) {
	source, target, out := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "out")
	newMaintenanceDataDir(t, source, true)
	newMaintenanceDataDir(t, target, true)
	st, err := store.Open(context.Background(), source, store.Options{AppVersion: "test", ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('zoe', 'zoe', 'human', 1);
		INSERT INTO board (key, name, created_at, created_by, updated_at) VALUES ('GJ', 'Giraffe', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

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
