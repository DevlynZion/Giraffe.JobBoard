package issueimport

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const ellipsis = "…"

var issuePattern = regexp.MustCompile(`(?i)^https?://(?:www\.)?github\.com/([^/?#]+/[^/?#]+)/issues/([1-9][0-9]*)(?:[/?#].*)?$`)

func issueURL(r github.Repository, number int64) string {
	return fmt.Sprintf("https://%s/%s/%s/issues/%d", board.RepositoryHost, r.Owner, r.Name, number)
}

func parseIssueURL(raw string) (repository string, number int64, ok bool) {
	m := issuePattern.FindStringSubmatch(raw)
	if m == nil {
		return "", 0, false
	}
	number, err := strconv.ParseInt(m[2], 10, 64)
	return m[1], number, err == nil
}

func fit(issue github.Issue, url string) ticket.Import {
	item := ticket.Import{Title: fitTitle(issue), Description: fitDescription(issue.Body, url), IssueURL: url}
	for _, name := range issue.Labels {
		name = plain(name)
		if validate.NewLabelName(name) == nil && len(item.Labels) < validate.MaxLabelsPerTicket {
			item.Labels = append(item.Labels, name)
		}
	}
	return item
}

func fitTitle(issue github.Issue) string {
	title := plain(issue.Title)
	if title == "" {
		return fmt.Sprintf("Issue #%d", issue.Number)
	}
	if utf8.RuneCountInString(title) <= validate.MaxTitleRunes {
		return title
	}
	return strings.TrimSpace(string([]rune(title)[:validate.MaxTitleRunes-1])) + ellipsis
}

func fitDescription(body, url string) string {
	if len(body) <= validate.MaxDescriptionBytes {
		return body
	}
	note := ellipsis + "\n\nThe rest is in the original issue: " + url
	cut := validate.MaxDescriptionBytes - len(note)
	for !utf8.RuneStart(body[cut]) {
		cut--
	}
	return body[:cut] + note
}

func plain(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text))
}
