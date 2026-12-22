package secretscan

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

type Kind string

const (
	KindJobBoardToken Kind = "jobboard_token"
	KindGitHubToken   Kind = "github_token"
	KindAWSAccessKey  Kind = "aws_access_key"
	KindSlackToken    Kind = "slack_token"
	KindPrivateKey    Kind = "private_key"
	KindAnthropicKey  Kind = "anthropic_key"
	KindOpenAIKey     Kind = "openai_key"
	KindGenericSecret Kind = "generic_secret"
)

type Finding struct {
	Kind   Kind
	Offset int
}

func (f Finding) String() string {
	return fmt.Sprintf("%s at byte %d", f.Kind, f.Offset)
}

type pattern struct {
	kind       Kind
	re         *regexp.Regexp
	group      int
	exactEnd   bool
	looksValid func(string) bool
}

const (
	minGenericLength  = 32
	minGenericEntropy = 3.5
)

var patterns = []pattern{
	{kind: KindPrivateKey, re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)},
	{kind: KindJobBoardToken, re: regexp.MustCompile(`jb[te]_[A-Za-z0-9_-]{20,}`)},
	{kind: KindGitHubToken, re: regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{30,}`)},
	{kind: KindGitHubToken, re: regexp.MustCompile(`github_pat_[A-Za-z0-9_]{22,}`)},
	{kind: KindAWSAccessKey, re: regexp.MustCompile(`AKIA[0-9A-Z]{16}`), exactEnd: true},
	{kind: KindSlackToken, re: regexp.MustCompile(`xox[abposr]-[A-Za-z0-9-]{10,}`)},
	{kind: KindAnthropicKey, re: regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`)},
	{kind: KindOpenAIKey, re: regexp.MustCompile(`sk-[A-Za-z0-9_-]{32,}`), looksValid: hasMixedCaseAndDigit},
	{
		kind:       KindGenericSecret,
		re:         regexp.MustCompile(`(?i)(?:token|secret|password|passwd|api[_-]?key)[A-Za-z0-9_]*(?:\s+is)?[\s"'` + "`" + `:=>]{1,8}([A-Za-z0-9+/_.=-]{31,}[A-Za-z0-9+/_=-])`),
		group:      1,
		looksValid: looksHighEntropy,
	},
}

var (
	uuidShape   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	gitSHAShape = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	domainShape = regexp.MustCompile(`^(?:[a-z0-9-]{1,63}\.)+[a-z]{2,6}(?:/|$)`)
)

type match struct {
	start, end, priority int
	kind                 Kind
}

func Scan(text string) []Finding {
	var matches []match
	for priority, p := range patterns {
		for _, idx := range p.re.FindAllStringSubmatchIndex(text, -1) {
			start, end := idx[2*p.group], idx[2*p.group+1]
			if start < 0 {
				continue
			}
			if p.group == 0 && start > 0 && isAlphanumeric(text[start-1]) {
				continue
			}
			if p.exactEnd && end < len(text) && isAlphanumeric(text[end]) {
				continue
			}
			if p.looksValid != nil && !p.looksValid(text[start:end]) {
				continue
			}
			matches = append(matches, match{start: start, end: end, priority: priority, kind: p.kind})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].start != matches[j].start {
			return matches[i].start < matches[j].start
		}
		return matches[i].priority < matches[j].priority
	})
	var findings []Finding
	covered := 0
	for _, m := range matches {
		if m.start < covered {
			continue
		}
		findings = append(findings, Finding{Kind: m.kind, Offset: m.start})
		covered = m.end
	}
	return findings
}

func isAlphanumeric(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func hasMixedCaseAndDigit(s string) bool {
	var lower, upper, digit bool
	for i := 0; i < len(s); i++ {
		switch b := s[i]; {
		case b >= 'a' && b <= 'z':
			lower = true
		case b >= 'A' && b <= 'Z':
			upper = true
		case b >= '0' && b <= '9':
			digit = true
		}
	}
	return lower && upper && digit
}

func looksHighEntropy(s string) bool {
	if len(s) < minGenericLength || uuidShape.MatchString(s) || gitSHAShape.MatchString(s) || looksLikePathOrURL(s) {
		return false
	}
	var letter, digit bool
	for i := 0; i < len(s); i++ {
		b := s[i]
		letter = letter || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
		digit = digit || b >= '0' && b <= '9'
	}
	return letter && digit && shannonEntropy(s) >= minGenericEntropy
}

func shannonEntropy(s string) float64 {
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	entropy := 0.0
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		entropy -= p * math.Log2(p)
	}
	return entropy
}

func looksLikePathOrURL(s string) bool {
	return strings.Contains(s, "/") && strings.Contains(s, ".") || domainShape.MatchString(s)
}
