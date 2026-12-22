package validate

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var pullRequestPattern = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9_-]{0,38})/([A-Za-z0-9._-]{1,100})/pull/([1-9][0-9]*)$`)

func PullRequestURL(raw string) (owner, repo string, number int64, err error) {
	if err := LinkURL(raw); err != nil {
		return "", "", 0, err
	}
	refused := invalid("link", "a pull request link must be https://github.com/<owner>/<repo>/pull/<number>")
	m := pullRequestPattern.FindStringSubmatch(raw)
	if m == nil || m[2] == "." || m[2] == ".." {
		return "", "", 0, refused
	}
	number, err = strconv.ParseInt(m[3], 10, 64)
	if err != nil {
		return "", "", 0, refused
	}
	return m[1], m[2], number, nil
}

func LinkURL(raw string) error {
	const field = "link"
	if raw == "" {
		return invalid(field, "must not be empty")
	}
	if !utf8.ValidString(raw) {
		return invalid(field, "must be valid UTF-8")
	}
	if utf8.RuneCountInString(raw) > MaxLinkURLRunes {
		return tooLarge(field, MaxLinkURLRunes, "characters")
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return invalid(field, "must not contain spaces or control characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return invalid(field, "not a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return invalid(field, "only http and https links are accepted")
	}
	if u.Host == "" || u.Hostname() == "" {
		return invalid(field, "must include a host")
	}
	if u.User != nil {
		return invalid(field, "must not contain a user name or password")
	}
	return nil
}
