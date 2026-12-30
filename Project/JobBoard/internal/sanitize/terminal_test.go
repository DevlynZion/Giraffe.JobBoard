package sanitize

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTerminal(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text", "Fix the login form", "Fix the login form"},
		{"empty", "", ""},
		{"keeps newline and tab", "a\nb\tc", "a\nb\tc"},
		{"keeps unicode", "café 日本 🦒", "café 日本 🦒"},
		{"drops NUL", "a\x00b", "ab"},
		{"drops BEL and backspace", "a\x07\x08b", "ab"},
		{"drops carriage return", "a\rb", "ab"},
		{"drops vertical tab and form feed", "a\x0b\x0cb", "ab"},
		{"drops other C0", "a\x01\x0e\x1a\x1fb", "ab"},
		{"drops DEL", "a\x7fb", "ab"},
		{"drops C1 controls", "a\u0080\u0085\u009cb", "ab"},
		{"drops CSI colour", "\x1b[31mred\x1b[0m", "red"},
		{"drops CSI with private parameters", "a\x1b[?25lb", "ab"},
		{"drops CSI cursor movement", "a\x1b[2J\x1b[1;1Hb", "ab"},
		{"drops CSI with intermediates", "a\x1b[1 qb", "ab"},
		{"drops unfinished CSI at end", "a\x1b[31", "a"},
		{"drops CSI with C0 inside", "a\x1b[3\n1mb", "ab"},
		{"CAN cancels CSI", "a\x1b[3\x181mb", "a1mb"},
		{"ESC inside CSI starts a new escape", "a\x1b[3\x1b[1mb", "ab"},
		{"drops C1 CSI", "a\u009b31mb", "ab"},
		{"drops OSC ended by BEL", "a\x1b]0;title\x07b", "ab"},
		{"drops OSC ended by ST", "a\x1b]8;;https://evil.example\x1b\\link\x1b]8;;\x1b\\b", "alinkb"},
		{"drops OSC ended by C1 ST", "a\x1b]0;title\u009cb", "ab"},
		{"drops unterminated OSC to end", "a\x1b]0;title", "a"},
		{"OSC cut short by a new escape", "a\x1b]0;title\x1b[31mb", "ab"},
		{"drops C1 OSC", "a\u009d0;title\x07b", "ab"},
		{"drops DCS", "a\x1bPq#0;2;0;0;0\x1b\\b", "ab"},
		{"drops C1 DCS", "a\u0090payload\u009cb", "ab"},
		{"drops SOS PM APC", "a\x1bXs\x1b\\\x1b^p\x1b\\\x1b_a\x1b\\b", "ab"},
		{"drops two-byte escape", "a\x1bcb\x1b7c", "abc"},
		{"drops charset escape", "a\x1b(Bb", "ab"},
		{"drops lone ESC at end", "a\x1b", "a"},
		{"drops bidi embeddings and overrides", "a\u202a\u202b\u202c\u202d\u202eb", "ab"},
		{"drops bidi isolates", "a\u2066\u2067\u2068\u2069b", "ab"},
		{"replaces invalid UTF-8", "a\xffb", "a\ufffdb"},
		{"replaces raw C1 byte", "a\x9bb", "a\ufffdb"},
		{"replaces truncated rune", "a\xe6\x97", "a\ufffd\ufffd"},
		{"keeps literal replacement char", "a\ufffdb", "a\ufffdb"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Terminal(c.in); got != c.want {
				t.Fatalf("Terminal(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestLine(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text", "Fix login", "Fix login"},
		{"newline becomes space", "a\nb", "a b"},
		{"tab becomes space", "a\tb", "a b"},
		{"CRLF becomes one space", "a\r\nb", "a b"},
		{"also sanitises", "\x1b[1mbold\x1b[0m\n\u202eevil", "bold evil"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Line(c.in); got != c.want {
				t.Fatalf("Line(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestEscapeJSON(t *testing.T) {
	var all strings.Builder
	for r := rune(0); r <= 0x3000; r++ {
		all.WriteRune(r)
	}
	for _, in := range []string{all.String(), "", "a\u009b\"b\u009d\\", "\u202eevil\u2066", "café 日本 🦒 <&>"} {
		var encoded strings.Builder
		enc := json.NewEncoder(&encoded)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(in); err != nil {
			t.Fatal(err)
		}
		escaped := EscapeJSON(encoded.String())
		if Terminal(escaped) != escaped {
			t.Errorf("EscapeJSON(%q) = %q still holds characters that Terminal removes", encoded.String(), escaped)
		}
		var out string
		if err := json.Unmarshal([]byte(escaped), &out); err != nil || out != in {
			t.Errorf("EscapeJSON changed the meaning of %q to %q, %v", in, out, err)
		}
	}
	if got, want := EscapeJSON("{\"a\":\"\u009b\x7f\u202eé\"}\n"), `{"a":"\u009b\u007f\u202eé"}`+"\n"; got != want {
		t.Errorf("EscapeJSON = %q, want %q", got, want)
	}
}

func forbidden(r rune) bool {
	switch {
	case r <= 0x08, r >= 0x0b && r <= 0x1f, r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

func FuzzTerminal(f *testing.F) {
	seeds := []string{
		"",
		"plain text",
		"a\nb\tc",
		"\x00\x01\x07\x08\x0b\x0c\r\x1b\x1f\x7f",
		"\x1b[31mred\x1b[0m",
		"\x1b[?1049h\x1b[2J",
		"\x1b]0;title\x07",
		"\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\",
		"\x1bPq#0\x1b\\",
		"\x1b_apc\x1b\\\x1b^pm\x1b\\\x1bXsos\x1b\\",
		"\x1b(B\x1bc\x1b7",
		"\u009b31m\u009d0;t\u009c\u0085",
		"\u202eevil\u202c\u2066iso\u2069",
		"\xff\xfe\x9b\xe6\x97",
		"\x1b]unterminated",
		"\x1b",
		"café 日本 🦒",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := Terminal(in)
		if !utf8.ValidString(out) {
			t.Fatalf("Terminal(%q) = %q is not valid UTF-8", in, out)
		}
		for _, r := range out {
			if forbidden(r) {
				t.Fatalf("Terminal(%q) = %q contains %U", in, out, r)
			}
		}
		if again := Terminal(out); again != out {
			t.Fatalf("Terminal is not idempotent on %q: %q then %q", in, out, again)
		}
		line := Line(in)
		if strings.ContainsAny(line, "\n\t") {
			t.Fatalf("Line(%q) = %q contains a newline or tab", in, line)
		}
		if strings.ReplaceAll(strings.ReplaceAll(out, "\n", " "), "\t", " ") != line {
			t.Fatalf("Line(%q) = %q does not match Terminal %q", in, line, out)
		}
	})
}
