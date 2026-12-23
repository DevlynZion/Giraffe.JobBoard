package repoinit

import (
	"errors"
	"testing"
)

func TestSectionKeepsTheRestOfTheFile(t *testing.T) {
	for name, text := range map[string]string{
		"empty":            "",
		"LF":               "# A\n\ntext\n",
		"CRLF":             "# A\r\n\r\ntext\r\n",
		"mixed":            "# A\r\nb\nc\r\n",
		"no final newline": "# A\ntext",
		"CRLF without one": "# A\r\ntext",
		"one line":         "text",
		"blank lines":      "text\n\n\n",
		"byte order mark":  byteOrder + "# A\n",
		"lone CR":          "a\rb",
		"lone CR at end":   "a\rb\r",
		"CRLF, lone CR":    "a\r\nb\r",
		"only a mark":      byteOrder,
		"only a newline":   "\n",
		"inline markers":   "Use `<!-- jobboard:begin v1 -->` here\n",
	} {
		t.Run(name, func(t *testing.T) {
			installed, err := upsertSection("A.md", text, "one\n")
			if err != nil {
				t.Fatal(err)
			}
			updated, err := upsertSection("A.md", installed, "two\nthree\n")
			if err != nil {
				t.Fatal(err)
			}
			found, ok, err := findSection("A.md", updated)
			if err != nil || !ok || found.body != "two\nthree\n" {
				t.Fatalf("found %+v, %v, %v in %q", found, ok, err, updated)
			}
			if got := cutSection(updated, found); got != text {
				t.Errorf("after removing the section: %q, want %q", got, text)
			}
		})
	}
}

func TestSectionInTheMiddle(t *testing.T) {
	const text = "above\r\n<!-- jobboard:begin v1 -->\r\nold\r\n<!-- jobboard:end -->\r\nbelow"
	got, err := upsertSection("A.md", text, "new\n")
	if want := "above\r\n<!-- jobboard:begin v1 -->\r\nnew\r\n<!-- jobboard:end -->\r\nbelow"; got != want || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	found, _, err := findSection("A.md", got)
	if cut := cutSection(got, found); cut != "above\r\nbelow" || err != nil {
		t.Errorf("cut %q, %v", cut, err)
	}
	atTop := byteOrder + "<!-- jobboard:begin v1 -->\nold\n<!-- jobboard:end -->\nbelow\n"
	found, ok, err := findSection("A.md", atTop)
	if cut := cutSection(atTop, found); !ok || cut != byteOrder+"below\n" || err != nil {
		t.Errorf("after a byte order mark: %q, %v, %v", cut, ok, err)
	}
}

func TestDamagedMarkersStopThePlan(t *testing.T) {
	const begin, end = "<!-- jobboard:begin v1 -->\n", "<!-- jobboard:end -->\n"
	for name, text := range map[string]string{
		"no end":       "a\n" + begin + "b\n",
		"no begin":     "a\n" + end,
		"reversed":     end + begin,
		"twice":        begin + "a\n" + end + "mine\n" + begin + "a\n" + end,
		"nested":       begin + begin + end + end,
		"second end":   begin + end + end,
		"newer format": "<!-- jobboard:begin v2 -->\n" + end,
		"no version":   "<!--jobboard:begin-->\n" + end,
	} {
		t.Run(name, func(t *testing.T) {
			r := newTestRepo(t)
			r.write("CLAUDE.md", text)
			if _, err := PlanInstall(r.dir, testTemplates(), testConfig("claude")); !errors.Is(err, ErrMarkers) {
				t.Errorf("install: %v, want ErrMarkers", err)
			}
			if _, err := PlanRemove(r.dir, testTemplates()); !errors.Is(err, ErrMarkers) {
				t.Errorf("remove: %v, want ErrMarkers", err)
			}
		})
	}
}

func TestSectionNeedsUTF8(t *testing.T) {
	for _, text := range []string{"\xff\xfea\x00", "a\x00b\x00", "caf\xe9\n"} {
		r := newTestRepo(t)
		r.write("CLAUDE.md", text)
		if _, err := PlanInstall(r.dir, testTemplates(), testConfig("claude")); !errors.Is(err, ErrNotText) {
			t.Errorf("%q: %v, want ErrNotText", text, err)
		}
		if plan := r.planRemove(testTemplates()); !plan.Empty() {
			t.Errorf("%q: remove plans\n%s", text, summary(plan))
		}
	}
}
