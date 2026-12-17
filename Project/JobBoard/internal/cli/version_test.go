package cli

import (
	"bytes"
	"testing"
)

func TestVersionPrintsBuildInfo(t *testing.T) {
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(BuildInfo{Version: "1.2.3", Commit: "abc123", Date: "2026-12-17T10:00:00Z"}, &stdout, &stderr)
	root.SetArgs([]string{"version"})

	if err := root.Execute(); err != nil {
		t.Fatalf("version failed: %v", err)
	}

	want := "jobboard 1.2.3\ncommit: abc123\nbuilt: 2026-12-17T10:00:00Z\n"
	if got := stdout.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

func TestVersionRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(BuildInfo{}, &stdout, &stderr)
	root.SetArgs([]string{"version", "extra"})

	if err := root.Execute(); err == nil {
		t.Fatal("version with an argument succeeded, want an error")
	}
}
