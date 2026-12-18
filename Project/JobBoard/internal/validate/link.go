package validate

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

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
	if strings.TrimSpace(raw) != raw {
		return invalid(field, "must not start or end with spaces")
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
	return nil
}
