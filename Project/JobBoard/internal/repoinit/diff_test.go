package repoinit

import (
	"strings"
	"testing"
)

func TestUnifiedDiff(t *testing.T) {
	numbered := func(changes map[int]string) string {
		var out strings.Builder
		for i := range 20 {
			line, ok := changes[i]
			if !ok {
				line = string(rune('a'+i)) + "\n"
			}
			out.WriteString(line)
		}
		return out.String()
	}
	for _, tc := range []struct{ name, before, after, want string }{
		{"same", "a\n", "a\n", ""},
		{"new file", "", "a\nb\n", "--- x\n+++ y\n@@ -0,0 +1,2 @@\n+a\n+b\n"},
		{"removed file", "a\n", "", "--- x\n+++ y\n@@ -1,1 +0,0 @@\n-a\n"},
		{"final newline", "a", "a\n", "--- x\n+++ y\n@@ -1,1 +1,1 @@\n-a\n\\ No newline at end of file\n+a\n"},
		{"common lines in the middle", "1\nm\n2\n", "3\nm\n4\n", "--- x\n+++ y\n@@ -1,3 +1,3 @@\n-1\n+3\n m\n-2\n+4\n"},
		{
			"two hunks", numbered(nil), numbered(map[int]string{1: "B\nB2\n", 15: ""}),
			"--- x\n+++ y\n@@ -1,5 +1,6 @@\n a\n-b\n+B\n+B2\n c\n d\n e\n@@ -13,7 +14,6 @@\n m\n n\n o\n-p\n q\n r\n s\n",
		},
	} {
		if got := unifiedDiff("x", "y", tc.before, tc.after); got != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

func TestDiffShowsControlCharacters(t *testing.T) {
	got := unifiedDiff("x", "y", "bad\rgood\x1b[2K\x1b]hidden\u202e\u009b1A\tok é\n", "")
	if want := "--- x\n+++ y\n@@ -1,1 +0,0 @@\n-bad\\rgood\\x1b[2K\\x1b]hidden\\u202e\\u009b1A\tok é\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestDiffOfLargeTexts(t *testing.T) {
	before, after := strings.Repeat("a\n", 3000), strings.Repeat("b\n", 3000)
	got := unifiedDiff("x", "y", before, after)
	if strings.Count(got, "\n-a") != 3000 || strings.Count(got, "\n+b") != 3000 {
		t.Error("lines are missing from the diff")
	}
}
