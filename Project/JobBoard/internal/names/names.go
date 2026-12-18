package names

import (
	_ "embed"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const MaxNameLength = 64

//go:embed confusables.txt
var confusablesData string

type confusable struct {
	source string
	target string
}

var confusables = mustParseConfusables(confusablesData)

func ValidName(name string) bool {
	if !utf8.ValidString(name) {
		return false
	}
	name = norm.NFC.String(name)
	count := utf8.RuneCountInString(name)
	if count < 1 || count > MaxNameLength {
		return false
	}
	for i, r := range name {
		if invisible(r) {
			return false
		}
		alphanumeric := unicode.IsLetter(r) || unicode.IsDigit(r)
		if i == 0 && !alphanumeric {
			return false
		}
		if i > 0 && unicode.In(r, unicode.Mn, unicode.Mc) {
			continue
		}
		if !alphanumeric && !strings.ContainsRune("-_.@", r) {
			return false
		}
	}
	return true
}

func Skeleton(name string) string {
	s := norm.NFKC.String(name)
	s = stripInvisible(norm.NFD.String(s))
	s = mapConfusables(s)
	s = cases.Fold().String(s)
	s = stripInvisible(norm.NFD.String(s))
	return mapConfusables(s)
}

func stripInvisible(s string) string {
	return strings.Map(func(r rune) rune {
		if invisible(r) || unicode.In(r, unicode.Mn, unicode.Me) {
			return -1
		}
		return r
	}, s)
}

func invisible(r rune) bool {
	return unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

func mapConfusables(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		matched := false
		for _, c := range confusables {
			if strings.HasPrefix(s[i:], c.source) {
				b.WriteString(c.target)
				i += len(c.source)
				matched = true
				break
			}
		}
		if !matched {
			_, size := utf8.DecodeRuneInString(s[i:])
			b.WriteString(s[i : i+size])
			i += size
		}
	}
	return b.String()
}

func mustParseConfusables(data string) []confusable {
	table, err := parseConfusables(data)
	if err != nil {
		panic(err)
	}
	return table
}

func parseConfusables(data string) ([]confusable, error) {
	var table []confusable
	seen := map[string]bool{}
	for number, line := range strings.Split(data, "\n") {
		if hash := strings.IndexByte(line, '#'); hash >= 0 {
			line = line[:hash]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		source, target, ok := strings.Cut(line, ";")
		if !ok {
			return nil, fmt.Errorf("confusables line %d: missing ';'", number+1)
		}
		from, err := parseCodePoints(source)
		if err != nil || from == "" {
			return nil, fmt.Errorf("confusables line %d: bad source %q", number+1, source)
		}
		to, err := parseCodePoints(target)
		if err != nil || to == "" {
			return nil, fmt.Errorf("confusables line %d: bad target %q", number+1, target)
		}
		if seen[from] {
			return nil, fmt.Errorf("confusables line %d: duplicate source %q", number+1, source)
		}
		seen[from] = true
		table = append(table, confusable{source: from, target: to})
	}
	sort.SliceStable(table, func(i, j int) bool {
		return len(table[i].source) > len(table[j].source)
	})
	return table, nil
}

func parseCodePoints(field string) (string, error) {
	var b strings.Builder
	for _, hex := range strings.Fields(field) {
		value, err := strconv.ParseUint(hex, 16, 32)
		if err != nil {
			return "", err
		}
		if value > unicode.MaxRune || !utf8.ValidRune(rune(value)) {
			return "", fmt.Errorf("invalid code point %s", hex)
		}
		b.WriteRune(rune(value))
	}
	return b.String(), nil
}
