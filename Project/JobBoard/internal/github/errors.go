package github

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	headerRetryAfter = "Retry-After"
	defaultRetry     = time.Minute
	maxRetry         = 24 * time.Hour
	maxMessage       = 300
	graphQLLimited   = "RATE_LIMITED"
)

var (
	ErrAppRefused = errors.New("github: GitHub refuses the App an installation token")
	ErrBadAnswer  = errors.New("github: unusable answer")
)

type RateLimitError struct {
	RetryAt   time.Time
	Secondary bool
}

func (e *RateLimitError) Error() string {
	return "github: rate limited; the next call is possible at " + e.RetryAt.UTC().Format(time.RFC3339)
}

type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	text := fmt.Sprintf("github: answered %d %s", e.Status, http.StatusText(e.Status))
	if e.Message == "" {
		return text
	}
	return text + ": " + shorten(e.Message)
}

type GraphQLError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

type GraphQLErrors []GraphQLError

func (e GraphQLErrors) Error() string {
	if len(e) == 0 {
		return "github: the GraphQL query failed"
	}
	return "github: the GraphQL query failed: " + e.Reason()
}

func (e GraphQLErrors) Reason() string {
	if len(e) == 0 {
		return ""
	}
	text := shorten(e[0].Message)
	if len(e) > 1 {
		text += fmt.Sprintf(" (and %d more)", len(e)-1)
	}
	return text
}

func (e GraphQLErrors) rateLimited() bool {
	for _, one := range e {
		if one.Type == graphQLLimited || mentionsRateLimit(one.Message) {
			return true
		}
	}
	return false
}

func statusLimit(status int, header http.Header, message string, now time.Time) *RateLimitError {
	limited := status == http.StatusTooManyRequests ||
		status == http.StatusForbidden && (header.Get(headerRetryAfter) != "" || header.Get(headerRemaining) == "0" || mentionsRateLimit(message))
	if !limited {
		return nil
	}
	return limitFrom(header, now)
}

func limitFrom(header http.Header, now time.Time) *RateLimitError {
	if value := header.Get(headerRetryAfter); value != "" {
		return &RateLimitError{RetryAt: now.Add(retryAfter(value, now)).UTC(), Secondary: true}
	}
	if seen, ok := parseRate(header); ok && seen.remaining == 0 && seen.reset.After(now) {
		return &RateLimitError{RetryAt: seen.reset.UTC()}
	}
	return &RateLimitError{RetryAt: now.Add(defaultRetry).UTC(), Secondary: true}
}

func retryAfter(value string, now time.Time) time.Duration {
	wait := defaultRetry
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil {
		wait = time.Duration(seconds) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		wait = at.Sub(now)
	}
	return min(max(wait, 0), maxRetry)
}

func mentionsRateLimit(message string) bool {
	return strings.Contains(strings.ToLower(message), "rate limit")
}

func shorten(message string) string {
	if runes := []rune(message); len(runes) > maxMessage {
		return string(runes[:maxMessage]) + "..."
	}
	return message
}
