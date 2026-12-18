package rank

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestFirst(t *testing.T) {
	if got := First(); got != "a0" {
		t.Fatalf("First() = %q, want a0", got)
	}
	if err := Validate(First()); err != nil {
		t.Fatalf("Validate(First()) = %v", err)
	}
}

func TestBetweenKnownKeys(t *testing.T) {
	cases := []struct{ a, b, want string }{
		{"", "", "a0"},
		{"", "a0", "Zz"},
		{"", "Zz", "Zy"},
		{"a0", "", "a1"},
		{"a1", "", "a2"},
		{"a0", "a1", "a0V"},
		{"a1", "a2", "a1V"},
		{"a0V", "a1", "a0l"},
		{"Zz", "a0", "ZzV"},
		{"Zz", "a1", "a0"},
		{"", "Y00", "Xzzz"},
		{"bzz", "", "c000"},
		{"a0", "a0V", "a0G"},
		{"a0", "a0G", "a08"},
		{"b125", "b129", "b127"},
		{"a0", "a1V", "a1"},
		{"Zz", "a01", "a0"},
		{"", "a0V", "a0"},
		{"", "b999", "b99"},
		{"az", "", "b00"},
		{"Yzz", "", "Z0"},
		{"", "Z0", "Yzz"},
		{"", "A000000000000000000000000001", "A000000000000000000000000000V"},
		{"zzzzzzzzzzzzzzzzzzzzzzzzzzy", "", "zzzzzzzzzzzzzzzzzzzzzzzzzzz"},
		{"zzzzzzzzzzzzzzzzzzzzzzzzzzz", "", "zzzzzzzzzzzzzzzzzzzzzzzzzzzV"},
	}
	for _, c := range cases {
		got, err := Between(c.a, c.b)
		if err != nil {
			t.Errorf("Between(%q, %q) error %v", c.a, c.b, err)
			continue
		}
		if got != c.want {
			t.Errorf("Between(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
		checkBetween(t, c.a, got, c.b)
	}
}

func TestBetweenRejectsOutOfOrder(t *testing.T) {
	for _, c := range []struct{ a, b string }{
		{"a", "a"},
		{"b", "a"},
		{"a0", "a0"},
		{"a1", "a0"},
		{"a0V", "a0V"},
	} {
		_, err := Between(c.a, c.b)
		if err == nil {
			t.Errorf("Between(%q, %q) returned no error", c.a, c.b)
		}
	}
	if _, err := Between("a1", "a0"); !errors.Is(err, ErrOrder) {
		t.Errorf("Between(a1, a0) error = %v, want ErrOrder", err)
	}
	if _, err := Between("a0", "a0"); !errors.Is(err, ErrOrder) {
		t.Errorf("Between(a0, a0) error = %v, want ErrOrder", err)
	}
}

func TestBetweenRejectsInvalidKeys(t *testing.T) {
	invalid := []string{
		"a",
		"b1",
		"a00",
		"a0V0",
		"0",
		"1",
		"a-",
		"a0 ",
		"a0é",
		"A00000000000000000000000000",
		"Z",
	}
	for _, k := range invalid {
		if err := Validate(k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Validate(%q) = %v, want ErrInvalidKey", k, err)
		}
		if _, err := Between(k, ""); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Between(%q, \"\") error = %v, want ErrInvalidKey", k, err)
		}
		if _, err := Between("", k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Between(\"\", %q) error = %v, want ErrInvalidKey", k, err)
		}
	}
	if err := Validate(""); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Validate(\"\") = %v, want ErrInvalidKey", err)
	}
}

func TestRandomInsertsStayOrdered(t *testing.T) {
	rng := &lcg{state: 13}
	for run := 0; run < 20; run++ {
		var keys []string
		for i := 0; i < 500; i++ {
			pos := rng.IntN(len(keys) + 1)
			a, b := "", ""
			if pos > 0 {
				a = keys[pos-1]
			}
			if pos < len(keys) {
				b = keys[pos]
			}
			k, err := Between(a, b)
			if err != nil {
				t.Fatalf("run %d insert %d: Between(%q, %q) error %v", run, i, a, b, err)
			}
			checkBetween(t, a, k, b)
			keys = slices.Insert(keys, pos, k)
		}
		checkStrictlySorted(t, keys)
	}
}

func TestRandomInsertsIntoOneGap(t *testing.T) {
	rng := &lcg{state: 7}
	keys := []string{"a0", "a1"}
	for i := 0; i < 200; i++ {
		pos := 1 + rng.IntN(len(keys)-1)
		k, err := Between(keys[pos-1], keys[pos])
		if err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
		checkBetween(t, keys[pos-1], k, keys[pos])
		keys = slices.Insert(keys, pos, k)
	}
	checkStrictlySorted(t, keys)
}

func TestAppendAndPrependStayShort(t *testing.T) {
	last := ""
	first := ""
	for i := 0; i < 100000; i++ {
		k, err := Between(last, "")
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		checkBetween(t, last, k, "")
		last = k
		k, err = Between("", first)
		if err != nil {
			t.Fatalf("prepend %d: %v", i, err)
		}
		checkBetween(t, "", k, first)
		first = k
	}
	if len(last) > 4 || len(first) > 4 {
		t.Fatalf("after 100000 appends and prepends keys are %q and %q, want at most 4 characters", last, first)
	}
}

func TestSpread(t *testing.T) {
	if got := Spread(0); len(got) != 0 {
		t.Fatalf("Spread(0) = %v, want empty", got)
	}
	if got := Spread(-1); len(got) != 0 {
		t.Fatalf("Spread(-1) = %v, want empty", got)
	}
	got := Spread(5)
	want := []string{"a0", "a1", "a2", "a3", "a4"}
	if !slices.Equal(got, want) {
		t.Fatalf("Spread(5) = %v, want %v", got, want)
	}
	keys := Spread(10000)
	if len(keys) != 10000 {
		t.Fatalf("Spread(10000) returned %d keys", len(keys))
	}
	checkStrictlySorted(t, keys)
	for _, k := range keys {
		if len(k) > RebalanceLength {
			t.Fatalf("Spread key %q longer than %d", k, RebalanceLength)
		}
	}
	if keys[0] != First() {
		t.Fatalf("Spread starts at %q, want %q", keys[0], First())
	}
	for i := 1; i < len(keys); i++ {
		if next, _ := Between(keys[i-1], ""); next != keys[i] {
			t.Fatalf("Spread key %d is %q, want the next integer %q", i, keys[i], next)
		}
	}
}

func TestSpreadRebalancesLongKeys(t *testing.T) {
	a, b := "a0", "a1"
	for i := 0; i < 1000; i++ {
		k, err := Between(a, b)
		if err != nil {
			t.Fatal(err)
		}
		b = k
	}
	if len(b) <= RebalanceLength {
		t.Fatalf("repeated inserts into one gap gave %d characters, want more than %d", len(b), RebalanceLength)
	}
	keys := Spread(3)
	if _, err := Between(keys[0], keys[1]); err != nil {
		t.Fatal(err)
	}
}

func checkBetween(t *testing.T, a, k, b string) {
	t.Helper()
	if err := Validate(k); err != nil {
		t.Fatalf("Between(%q, %q) = %q is not valid: %v", a, b, k, err)
	}
	if a != "" && strings.Compare(a, k) >= 0 {
		t.Fatalf("Between(%q, %q) = %q is not after %q", a, b, k, a)
	}
	if b != "" && strings.Compare(k, b) >= 0 {
		t.Fatalf("Between(%q, %q) = %q is not before %q", a, b, k, b)
	}
}

func checkStrictlySorted(t *testing.T, keys []string) {
	t.Helper()
	for i := 1; i < len(keys); i++ {
		if strings.Compare(keys[i-1], keys[i]) >= 0 {
			t.Fatalf("keys %d and %d out of byte order: %q, %q", i-1, i, keys[i-1], keys[i])
		}
	}
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	if !slices.Equal(sorted, keys) {
		t.Fatalf("keys are not byte-wise sorted")
	}
	for _, k := range keys {
		for j := 0; j < len(k); j++ {
			if !strings.ContainsRune(digits, rune(k[j])) {
				t.Fatalf("key %q has a byte outside the alphabet", k)
			}
		}
	}
}

type lcg struct {
	state int
}

func (g *lcg) IntN(n int) int {
	g.state = g.state*6364136223846793005 + 1442695040888963407
	return ((g.state >> 33) & 0x3fffffff) % n
}
