package token

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
)

func TestNewTokenShape(t *testing.T) {
	plain, hash, hint := New()
	if !strings.HasPrefix(plain, Prefix) {
		t.Fatalf("token %q lacks the jbt_ prefix", plain)
	}
	if len(plain) != Length || Length != 47 {
		t.Fatalf("token length = %d, want 47", len(plain))
	}
	if !WellFormed(plain) {
		t.Fatalf("New made a token that is not well formed: %q", plain)
	}
	if hint != plain[len(plain)-4:] || len(hint) != HintLength {
		t.Fatalf("hint = %q, want the last 4 characters of %q", hint, plain)
	}
	want := sha256.Sum256([]byte(plain))
	if !bytes.Equal(hash, want[:]) {
		t.Fatal("hash is not the SHA-256 of the full token")
	}
}

func TestHashNeverEqualsPlain(t *testing.T) {
	for range 50 {
		plain, hash, _ := New()
		if bytes.Equal(hash, []byte(plain)) || strings.Contains(string(hash), plain) {
			t.Fatal("hash holds the plain token")
		}
		if len(hash) != sha256.Size {
			t.Fatalf("hash length = %d", len(hash))
		}
	}
}

func TestNewTokensAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		plain, _, _ := New()
		if seen[plain] {
			t.Fatalf("duplicate token %q", plain)
		}
		seen[plain] = true
	}
}

func TestEncodeBase62PadsToFixedLength(t *testing.T) {
	zero := encodeBase62(make([]byte, RandomBytes))
	if zero != strings.Repeat("0", BodyLength) {
		t.Fatalf("zero bytes encode to %q", zero)
	}
	top := encodeBase62(bytes.Repeat([]byte{0xff}, RandomBytes))
	if len(top) != BodyLength {
		t.Fatalf("all-ones bytes encode to %d characters", len(top))
	}
	one := encodeBase62(append(make([]byte, RandomBytes-1), 61))
	if one != strings.Repeat("0", BodyLength-1)+"Z" {
		t.Fatalf("61 encodes to %q", one)
	}
}

func TestWellFormed(t *testing.T) {
	good := Prefix + strings.Repeat("aZ9", 14) + "x"
	cases := map[string]bool{
		good:                              true,
		"":                                false,
		"jbt_":                            false,
		good[:len(good)-1]:                false,
		good + "a":                        false,
		"jbx_" + good[4:]:                 false,
		"JBT_" + good[4:]:                 false,
		good[:len(good)-1] + "-":          false,
		good[:len(good)-1] + "_":          false,
		good[:len(good)-1] + "\u00e9"[:1]: false,
	}
	for in, want := range cases {
		if got := WellFormed(in); got != want {
			t.Errorf("WellFormed(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestParseSourceAndScope(t *testing.T) {
	cases := []struct {
		header string
		source Source
		scope  auth.Scope
	}{
		{"env", SourceEnv, auth.ScopeNoAdmin},
		{" ENV ", SourceEnv, auth.ScopeNoAdmin},
		{"store", SourceStore, auth.ScopeFull},
		{"flag", SourceFlag, auth.ScopeFull},
		{"", "", auth.ScopeNoAdmin},
		{"keyring", "", auth.ScopeNoAdmin},
	}
	for _, c := range cases {
		src := ParseSource(c.header)
		if src != c.source {
			t.Errorf("ParseSource(%q) = %q, want %q", c.header, src, c.source)
		}
		if got := ScopeFor(src); got != c.scope {
			t.Errorf("ScopeFor(%q) = %q, want %q", src, got, c.scope)
		}
	}
}
