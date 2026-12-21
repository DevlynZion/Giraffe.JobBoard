package board

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	MinKeyLetters = 2
	MaxKeyLetters = 6
)

var keyPattern = regexp.MustCompile(`^[A-Z]{2,6}$`)

var errKeyFormat = errs.With(errs.ErrInvalidInput, errs.Details{Field: "key", Reason: "a board key is 2 to 6 uppercase letters A-Z"})

func ValidKey(key string) bool {
	return keyPattern.MatchString(key)
}

func checkKey(key string) error {
	if !ValidKey(key) {
		return errKeyFormat
	}
	return nil
}

func SuggestKeyFrom(repoName string, taken func(string) bool) (string, bool) {
	words := splitWords(repoName)
	if len(words) == 0 {
		return "", false
	}
	for _, candidate := range keyCandidates(words) {
		if ValidKey(candidate) && !taken(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func splitWords(name string) []string {
	var words []string
	var current []rune
	flush := func() {
		if len(current) > 0 {
			words = append(words, strings.ToUpper(string(current)))
			current = nil
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		if !isASCIILetter(r) {
			flush()
			continue
		}
		if len(current) > 0 && unicode.IsUpper(r) {
			prev := current[len(current)-1]
			nextLower := i+1 < len(runes) && isASCIILetter(runes[i+1]) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		current = append(current, r)
	}
	flush()
	return words
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func keyCandidates(words []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if len(s) > MaxKeyLetters {
			s = s[:MaxKeyLetters]
		}
		if len(s) >= MinKeyLetters && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	initials := make([]byte, len(words))
	for i, w := range words {
		initials[i] = w[0]
	}
	add(string(initials))
	for n := len(initials) - 1; n >= MinKeyLetters; n-- {
		add(string(initials[:n]))
	}
	for i, w := range words {
		for extra := 1; extra < len(w); extra++ {
			add(string(initials[:i]) + w[:extra+1] + string(initials[i+1:]))
		}
	}
	all := strings.Join(words, "")
	add(all)
	for n := MinKeyLetters; n < len(all) && n <= MaxKeyLetters; n++ {
		add(all[:n])
	}
	stem := all
	if len(out) > 0 {
		stem = out[0]
	}
	stem = stem[:min(len(stem), MaxKeyLetters-1)]
	for a := 'A'; a <= 'Z'; a++ {
		add(stem + string(a))
	}
	stem = stem[:min(len(stem), MaxKeyLetters-2)]
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			add(stem + string(a) + string(b))
		}
	}
	return out
}
