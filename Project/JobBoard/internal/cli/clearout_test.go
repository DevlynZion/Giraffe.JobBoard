package cli

import "testing"

func TestClearoutAge(t *testing.T) {
	for given, want := range map[string]string{"7d": "7d", "4w": "4w", "6m": "6mo", "6mo": "6mo", "1y": "1y", " 30d ": "30d"} {
		if got, err := clearoutAge(given); err != nil || got != want {
			t.Errorf("%q = %q, %v, want %q", given, got, err, want)
		}
	}
	for _, given := range []string{"", "d", "7", "0d", "000w", "-7d", "1.5y", "7h", "7D", "123456d", "1y6m", "2026-06-01"} {
		if got, err := clearoutAge(given); err == nil {
			t.Errorf("%q = %q, want an error", given, got)
		}
	}
}

func TestParseMoment(t *testing.T) {
	for given, want := range map[string]string{
		"2026-06-01": "2026-06-01T00:00:00Z", "2026-06-01T08:30:00+08:00": "2026-06-01T00:30:00Z", "2026-06-01T08:30:00Z": "2026-06-01T08:30:00Z",
	} {
		if got, err := parseMoment(flagBefore, given); err != nil || instant(got) != want {
			t.Errorf("%q = %v, %v, want %s", given, got, err, want)
		}
	}
	for _, given := range []string{"", "1 June 2026", "2026-13-01", "2026-06-01 08:30", "30d", "0001-01-01"} {
		if got, err := parseMoment(flagBefore, given); err == nil {
			t.Errorf("%q = %v, want an error", given, got)
		}
	}
}

const (
	previewRoute = "POST boards/GJ/clearouts/preview"
	runRoute     = "POST boards/GJ/clearouts"
	previewed    = `{"board":"GJ","closed_before":"2026-06-01T00:00:00Z","all":false,"tickets":3,"epics":1,"oldest_closed_at":"2026-01-02T10:00:00Z","newest_closed_at":"2026-05-30T10:00:00Z","description":"Clear out 3 closed tickets and 1 closed epic on board GJ, closed before 1 June 2026"}`
	previewText  = "Clear out 3 closed tickets and 1 closed epic on board GJ, closed before 1 June 2026\noldest closed 2026-01-02T10:00:00Z, newest closed 2026-05-30T10:00:00Z\n"
	nothingToDo  = `{"board":"GJ","closed_before":"2026-06-01T00:00:00Z","all":false,"tickets":0,"epics":0,"description":"Clear out 0 closed tickets"}`
)

func TestClearoutPreview(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers[previewRoute] = `{"data":` + previewed + `}`
	c.want([]string{"clearout", "preview", "--before", "2026-06-01"}, 0, previewText, "")
	c.want([]string{"clearout", "preview", "--older-than", "6m", "--json"}, 0, `{"contract":"1","ok":true,"data":`+previewed+`}`+"\n", "")
	s.answers["POST boards/AB/clearouts/preview"] = `{"data":{"board":"AB","all":true,"tickets":0,"epics":0,"description":"Clear out 0 closed tickets"}}`
	c.want([]string{"clearout", "preview", "--all", "--board", "ab"}, 0, "Nothing to clear out on board AB\n", "")
	s.want(t, previewRoute+` {"closed_before":"2026-06-01T00:00:00Z"}`, previewRoute+` {"older_than":"6mo"}`, `POST boards/AB/clearouts/preview {"all":true}`)
}

func TestClearoutRunConfirmsWhatThePreviewShowed(t *testing.T) {
	c, s := newAdminCLI(t)
	s.answers[previewRoute] = `{"data":` + previewed + `}`
	s.answers["confirmed "+runRoute] = `{"data":{"id":4,"board":"GJ","closed_before":"2026-06-01T00:00:00Z","tickets":3,"epics":1,"created_at":"2026-12-23T10:00:00Z","grace_seconds":604800},"acted_as":"alice"}`
	const body = ` {"closed_before":"2026-06-01T00:00:00Z","expected":{"tickets":3,"epics":1}}`
	c.wantConfirmed(s, []string{"clearout", "run", "--older-than", "30d"},
		"Cleared out 3 tickets and 1 epic of board GJ as clear-out 4\nFor 7d of running time, \"jobboard clearout undo 4\" brings them back\nas alice\n",
		previewText+s.prompt(), previewRoute+` {"older_than":"30d"}`, runRoute+body, poll, runRoute+body+" [S1]")

	s.answers[previewRoute] = `{"data":{"board":"GJ","all":true,"tickets":1,"epics":0,"oldest_closed_at":"2026-01-02T10:00:00Z","newest_closed_at":"2026-01-02T10:00:00Z","description":"Clear out 1 closed ticket"}}`
	s.answers["confirmed "+runRoute] = `{"data":{"id":5,"board":"GJ","tickets":1,"epics":0,"created_at":"2026-12-23T10:00:00Z","grace_seconds":0},"acted_as":"alice"}`
	const all = ` {"all":true,"expected":{"tickets":1,"epics":0}}`
	c.wantConfirmed(s, []string{"clearout", "run", "--all"}, "Cleared out 1 ticket of board GJ as clear-out 5\nas alice\n",
		"Clear out 1 closed ticket\noldest closed 2026-01-02T10:00:00Z, newest closed 2026-01-02T10:00:00Z\n"+s.prompt(),
		previewRoute+` {"all":true}`, runRoute+all, poll, runRoute+all+" [S1]")

	s.answers[previewRoute] = `{"data":` + nothingToDo + `}`
	c.want([]string{"clearout", "run", "--before", "2026-06-01"}, 0, "Nothing to clear out on board GJ, closed before 2026-06-01T00:00:00Z\n", "")
	s.want(t, previewRoute+` {"closed_before":"2026-06-01T00:00:00Z"}`)
}

func TestClearoutUndo(t *testing.T) {
	c, s := newAdminCLI(t)
	const route = "POST clearouts/4/undo"
	s.answers["confirmed "+route] = `{"data":{"id":4,"board":"GJ","tickets":0,"epics":2,"created_at":"2026-12-23T10:00:00Z","undone_at":"2026-12-23T11:00:00Z"},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"clearout", "undo", "4"}, "Undid clear-out 4: brought back 2 epics of board GJ\nas alice\n", s.prompt(), route, poll, route+" [S1]")
}

func TestClearoutNeedsOneChoice(t *testing.T) {
	c, s := newAdminCLI(t)
	for _, args := range [][]string{
		{}, {"--all=false"}, {"--all", "--older-than", "7d"}, {"--before", "2026-06-01", "--older-than", "7d"}, {"--older-than", ""}, {"--before", "30d"},
	} {
		for _, verb := range []string{"preview", "run"} {
			if code, stdout, _ := c.run(append([]string{"clearout", verb}, args...)...); code != 13 || stdout != "" {
				t.Errorf("%s %v = %d, %q", verb, args, code, stdout)
			}
		}
	}
	if code, _, _ := c.run("clearout", "undo", "x"); code != 13 {
		t.Errorf("undo x = %d", code)
	}
	s.want(t)
}
