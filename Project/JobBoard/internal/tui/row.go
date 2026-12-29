package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const (
	leastTitleWidth = 24
	freshSync       = time.Hour
)

var (
	plain    = lipgloss.NewStyle()
	strong   = lipgloss.NewStyle().Bold(true)
	faint    = lipgloss.NewStyle().Faint(true)
	reversed = lipgloss.NewStyle().Reverse(true)
	alarm    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Red)
	caution  = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	chip     = lipgloss.NewStyle().Foreground(lipgloss.Magenta)
	tag      = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	person   = lipgloss.NewStyle().Foreground(lipgloss.Green)
)

var priorityMarks = map[string]struct {
	mark  string
	style lipgloss.Style
}{
	"urgent": {"!!", alarm},
	"high":   {"! ", caution},
	"medium": {"- ", plain},
	"low":    {". ", faint},
}

type row struct {
	id        string
	column    string
	title     string
	priority  string
	epic      string
	labels    []string
	who       string
	blocked   bool
	attention bool
	pulls     []client.PullRequestStatus
}

type segment struct {
	text  string
	style lipgloss.Style
	keep  int
}

func newRow(t client.ListedTicket) row {
	r := row{
		id:        sanitize.Line(t.ID),
		title:     sanitize.Line(t.Title),
		priority:  t.Priority,
		epic:      sanitize.Line(t.Epic),
		blocked:   t.Blocked,
		attention: t.Attention,
	}
	for _, label := range t.Labels {
		r.labels = append(r.labels, sanitize.Line(label))
	}
	switch {
	case t.Holder != nil:
		r.who = "held by " + personText(*t.Holder)
	case t.Assignee != nil:
		r.who = "for " + personText(*t.Assignee)
	}
	for _, p := range t.PullRequests {
		p.Owner, p.Repo = sanitize.Line(p.Owner), sanitize.Line(p.Repo)
		p.State, p.Checks = sanitize.Line(p.State), sanitize.Line(p.Checks)
		p.ReviewDecision = sanitize.Line(p.ReviewDecision)
		r.pulls = append(r.pulls, p)
	}
	return r
}

func personText(p client.Person) string {
	return sanitize.Line(p.Name) + " (" + sanitize.Line(p.Kind) + ")"
}

func (r row) segments(now time.Time) []segment {
	var out []segment
	add := func(text string, style lipgloss.Style, keep int) {
		out = append(out, segment{text: text, style: style, keep: keep})
	}
	if r.column != "" {
		add(columnTitles[r.column], plain, 7)
	}
	if r.epic != "" {
		add("["+r.epic+"]", chip, 2)
	}
	for _, label := range r.labels {
		add("#"+label, tag, 1)
	}
	if r.who != "" {
		add(r.who, person, 4)
	}
	if r.blocked {
		add("BLOCKED", alarm, 6)
	}
	if r.attention {
		add("ATTENTION", caution, 5)
	}
	if n := len(r.pulls); n > 0 {
		text := pullText(r.pulls[n-1], now)
		if n > 1 {
			text += fmt.Sprintf(" +%d", n-1)
		}
		add(text, faint, 3)
	}
	return out
}

func (r row) render(m marks, now time.Time, idWidth, width int, current bool) string {
	lead := "  "
	if current {
		lead = m.cursor + " "
	}
	marker, known := priorityMarks[r.priority]
	if !known {
		marker.mark = "  "
	}
	room := width - ansi.StringWidth(lead) - idWidth - 2 - len(marker.mark)
	segments := r.segments(now)
	least := min(leastTitleWidth, ansi.StringWidth(r.title))
	for len(segments) > 0 && room-widthOf(segments) < least {
		segments = dropLeast(segments)
	}
	title := ansi.Truncate(r.title, max(room-widthOf(segments), 0), m.ellipsis)
	paint := func(s lipgloss.Style, text string) string {
		if current {
			return text
		}
		return s.Render(text)
	}
	var b strings.Builder
	b.WriteString(lead + padded(r.id, idWidth) + " " + paint(marker.style, marker.mark) + " " + title)
	for _, s := range segments {
		b.WriteString("  " + paint(s.style, s.text))
	}
	line := ansi.Truncate(b.String(), width, "")
	if current {
		return reversed.Render(padded(line, width))
	}
	return line
}

func widthOf(segments []segment) int {
	total := 0
	for _, s := range segments {
		total += 2 + ansi.StringWidth(s.text)
	}
	return total
}

func dropLeast(segments []segment) []segment {
	least := len(segments) - 1
	for i := least; i >= 0; i-- {
		if segments[i].keep < segments[least].keep {
			least = i
		}
	}
	return append(segments[:least:least], segments[least+1:]...)
}

func padded(s string, width int) string {
	return s + strings.Repeat(" ", max(width-ansi.StringWidth(s), 0))
}

func pullText(p client.PullRequestStatus, now time.Time) string {
	name := fmt.Sprintf("PR #%d", p.Number)
	if p.SyncedAt.IsZero() {
		return name + " not synced"
	}
	state := p.State
	if p.Draft && state == "open" {
		state = "draft"
	}
	parts := []string{state}
	if p.Checks != "" && p.Checks != "none" {
		parts = append(parts, "checks "+p.Checks)
	}
	if p.ReviewDecision != "" {
		parts = append(parts, strings.ToLower(strings.ReplaceAll(p.ReviewDecision, "_", " ")))
	}
	link := " "
	if now.Sub(p.SyncedAt) > freshSync {
		link = " was "
	}
	return name + link + strings.Join(parts, ", ") + " (synced " + ago(now.Sub(p.SyncedAt)) + ")"
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
