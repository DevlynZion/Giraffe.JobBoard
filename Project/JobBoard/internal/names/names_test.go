package names

import (
	"strings"
	"testing"
)

func TestSkeletonMatchesLookAlikes(t *testing.T) {
	base := Skeleton("alice")
	for _, name := range []string{
		"aIice",
		"\u0430lice",
		"ALICE",
		"al1ce",
		"Alice",
		"a\u200Blice",
		"al\u0131ce",
		"\uFF41lice",
		"\u0430\u04CF\u0456\u0441\u0435",
		"\u0391LICE",
		"a\u0301lice",
		"al\u00ADice",
		"alice\u3164",
		"\u3164alice",
		"ali\u115Fce",
		"al\u1160ice",
		"al\uFFA0ice",
		"alice\uFE0F",
		"a\u180Blice",
		"a\u034Flice",
		"alice\U000E0041",
		"alice\U000E0100",
	} {
		if got := Skeleton(name); got != base {
			t.Errorf("Skeleton(%q) = %q, want %q", name, got, base)
		}
	}
}

func TestSkeletonDigitsAndSequences(t *testing.T) {
	cases := []struct{ a, b string }{
		{"b0b", "bob"},
		{"B0B", "\u0412\u041E\u0412"},
		{"modern", "rnodern"},
		{"MODERN", "rnodern"},
		{"claude@feat-login", "c1aude@feat-1ogin"},
		{"cafe", "caf\u00E9"},
		{"x", "\u0445"},
		{"paypal", "\u0440\u0430\u0443\u0440\u0430l"},
		{"strasse", "stra\u00DFe"},
	}
	for _, c := range cases {
		if Skeleton(c.a) != Skeleton(c.b) {
			t.Errorf("Skeleton(%q) = %q, Skeleton(%q) = %q, want equal", c.a, Skeleton(c.a), c.b, Skeleton(c.b))
		}
	}
}

func TestSkeletonKeepsDifferentNamesApart(t *testing.T) {
	cases := []struct{ a, b string }{
		{"alice", "bob"},
		{"alice", "alicia"},
		{"claude@feat-login", "claude@feat-logout"},
		{"claude@feat-login", "claude@feat-login-2"},
		{"agent.1", "agent.2"},
		{"a_b", "a-b"},
	}
	for _, c := range cases {
		if Skeleton(c.a) == Skeleton(c.b) {
			t.Errorf("Skeleton(%q) and Skeleton(%q) are both %q, want different", c.a, c.b, Skeleton(c.a))
		}
	}
}

func TestSkeletonIsStable(t *testing.T) {
	for _, name := range []string{"alice", "ALICE", "rnrn", "\u0430l1ce", "claude@feat-login"} {
		once := Skeleton(name)
		if twice := Skeleton(once); twice != once {
			t.Errorf("Skeleton(Skeleton(%q)) = %q, want %q", name, twice, once)
		}
	}
}

func TestValidName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"alice", true},
		{"claude@feat-login", true},
		{"claude@feat-login-2", true},
		{"a", true},
		{"7up", true},
		{"agent_1.dev", true},
		{"\u00E9lodie", true},
		{"cafe\u0301", true},
		{"\u0915\u093F", true},
		{"\u0915\u094D\u0937", true},
		{strings.Repeat("e\u0301", 64), true},
		{strings.Repeat("e\u0301", 65), false},
		{strings.Repeat("a", 64), true},
		{strings.Repeat("\u00E9", 64), true},
		{"", false},
		{strings.Repeat("a", 65), false},
		{"alice smith", false},
		{" alice", false},
		{"alice\t", false},
		{"alice\U0001F600", false},
		{"\U0001F600", false},
		{"-alice", false},
		{"_alice", false},
		{".alice", false},
		{"@alice", false},
		{"alice/bob", false},
		{"alice\u200B", false},
		{"alice\u3164", false},
		{"\u3164alice", false},
		{"ali\u115Fce", false},
		{"al\u1160ice", false},
		{"al\uFFA0ice", false},
		{"alice\uFE0F", false},
		{"a\u180Blice", false},
		{"a\u180Elice", false},
		{"a\u034Flice", false},
		{"alice\U000E0041", false},
		{"alice\U000E0100", false},
		{"\u0301alice", false},
		{"alice\u20DD", false},
		{"alice\x00", false},
		{"\xff", false},
	}
	for _, c := range cases {
		if got := ValidName(c.name); got != c.want {
			t.Errorf("ValidName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestConfusablesTableParses(t *testing.T) {
	table, err := parseConfusables(confusablesData)
	if err != nil {
		t.Fatal(err)
	}
	if len(table) == 0 {
		t.Fatal("confusables table is empty")
	}
	for i := 1; i < len(table); i++ {
		if len(table[i].source) > len(table[i-1].source) {
			t.Fatalf("table not ordered longest source first at %d", i)
		}
	}
}

func TestParseConfusablesRejectsBadLines(t *testing.T) {
	for _, data := range []string{
		"0061 0062",
		"zz ; 0061",
		"0061 ; ",
		"; 0061",
		"0061 ; 0062\n0061 ; 0063",
		"D800 ; 0061",
		"110000 ; 0061",
	} {
		if _, err := parseConfusables(data); err == nil {
			t.Errorf("parseConfusables(%q) succeeded, want error", data)
		}
	}
}
