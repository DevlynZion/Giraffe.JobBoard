package repoinit

import (
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	got, err := render("a", `run {{.Claim}} GJ-1, {{exit "no_work"}} is no work`)
	if want := "run jobboard claim GJ-1, 6 is no work"; got != want || err != nil {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	for _, content := range []string{"{{.NoSuchCommand}}", `{{exit "no_such_code"}}`, "{{"} {
		if _, err := render("a", content); err == nil {
			t.Errorf("%q: no error", content)
		}
	}
}

func TestCommandsReturnsACopy(t *testing.T) {
	Commands()["Claim"] = "changed"
	if commands["Claim"] != "jobboard claim" {
		t.Error("the caller changed the command names")
	}
}

func TestTemplatesNameNoCommandThemselves(t *testing.T) {
	names := map[string]bool{}
	for _, command := range commands {
		names[strings.Fields(command)[1]] = true
	}
	checked := 0
	for name, raw := range rawTemplates(t) {
		words := strings.Fields(raw)
		for i, word := range words[:len(words)-1] {
			if strings.HasSuffix(word, "jobboard") && names[strings.Trim(words[i+1], "`.,;:")] {
				t.Errorf("%s names %q itself; use a constant of commands.go", name, word+" "+words[i+1])
			}
		}
		checked++
	}
	if checked == 0 {
		t.Error("no templates found")
	}
}
