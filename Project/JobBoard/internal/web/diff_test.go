package web

import (
	"slices"
	"strings"
	"testing"
)

func shownDiff(before, after string) []string {
	marks := map[string]string{diffSame: " ", diffRemoved: "-", diffAdded: "+", diffGap: "~"}
	var out []string
	for _, line := range diffLines(before, after) {
		out = append(out, marks[line.Kind]+line.Text)
	}
	return out
}

func TestDiffLines(t *testing.T) {
	for name, c := range map[string]struct {
		before, after string
		want          []string
	}{
		"equal":          {"a\nb", "a\nb", []string{"~2 unchanged lines"}},
		"changed line":   {"a\nb\nc", "a\nB\nc", []string{" a", "-b", "+B", " c"}},
		"from nothing":   {"", "a", []string{"-", "+a"}},
		"added at end":   {"a", "a\nb", []string{" a", "+b"}},
		"removed inside": {"a\nb\nc", "a\nc", []string{" a", "-b", " c"}},
		"two places":     {"a\nx\nb\ny\nc", "a\nb\nc", []string{" a", "-x", " b", "-y", " c"}},
		"long same runs": {"1\n2\n3\n4\n5\n6\nx\n1\n2\n3\n4\n5\n6\n7\n8\ny", "1\n2\n3\n4\n5\n6\n1\n2\n3\n4\n5\n6\n7\n8", []string{"~3 unchanged lines", " 4", " 5", " 6", "-x", " 1", " 2", " 3", "~2 unchanged lines", " 6", " 7", " 8", "-y"}},
	} {
		if got := shownDiff(c.before, c.after); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestDiffOfHugeTextsReplacesTheWholeChange(t *testing.T) {
	before, after := strings.Repeat("a\n", 3000), strings.Repeat("b\n", 3000)
	got := diffLines("same\n"+before, "same\n"+after)
	if len(got) != 6002 || got[1] != (diffLine{diffRemoved, "a"}) || got[3001] != (diffLine{diffAdded, "b"}) {
		t.Errorf("%d lines, first %v", len(got), got[:2])
	}
}
