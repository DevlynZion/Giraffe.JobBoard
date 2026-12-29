package web

import (
	"cmp"
	"fmt"
	"html/template"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/markdown"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const keyFinished = "done"

type epicView struct {
	epic.Summary
	Description string
}

type barSegment struct {
	Key   string
	Name  string
	Start int64
	Count int64
}

type epicCount struct {
	Key     string
	Heading string
	Count   int64
}

func epicViews(found []epic.Summary) []epicView {
	out := make([]epicView, len(found))
	for i, e := range found {
		out[i] = epicView{Summary: e}
	}
	return out
}

func (v epicView) Path() string {
	return epicsPath + v.Ref
}

func (v epicView) Closed() bool {
	return v.State == epic.Closed
}

func (v epicView) Complete() bool {
	return !v.Closed() && v.Branch == "" && v.Progress.Total > 0 && v.Progress.Finished() == v.Progress.Total
}

func (v epicView) DescriptionHTML() template.HTML {
	return markdown.Render(v.Description)
}

func (v epicView) count(c ticket.Column) int64 {
	return map[ticket.Column]int64{
		ticket.Backlog:    v.Progress.Backlog,
		ticket.Ready:      v.Progress.Ready,
		ticket.InProgress: v.Progress.InProgress,
		ticket.Review:     v.Progress.Review,
		ticket.Done:       v.Progress.Done,
	}[c]
}

func (v epicView) Counts() []epicCount {
	out := make([]epicCount, 0, len(columnHeadings)+1)
	for _, h := range columnHeadings {
		out = append(out, epicCount{Key: string(h.Column), Heading: h.Heading, Count: v.count(h.Column)})
	}
	return append(out, epicCount{Key: keyFinished, Heading: closedHeading, Count: v.Progress.Closed})
}

func (v epicView) Bar() []barSegment {
	var out []barSegment
	start := int64(0)
	add := func(key, name string, count int64) {
		if count > 0 {
			out = append(out, barSegment{Key: key, Name: name, Start: start, Count: count})
			start += count
		}
	}
	add(keyFinished, "Done or closed", v.Progress.Finished())
	for i := len(columnHeadings) - 1; i >= 0; i-- {
		if h := columnHeadings[i]; h.Column != ticket.Done {
			add(string(h.Column), h.Heading, v.count(h.Column))
		}
	}
	return out
}

func (v epicView) BarText() string {
	var parts []string
	for _, s := range v.Bar() {
		parts = append(parts, fmt.Sprintf("%s: %d", s.Name, s.Count))
	}
	return strings.Join(parts, ", ")
}

func (v epicView) ProgressText() string {
	percent, ok := v.Progress.Percent()
	if !ok {
		return "No tickets"
	}
	return fmt.Sprintf("%d / %d done · %d %%", v.Progress.Finished(), v.Progress.Total, percent)
}

func (v epicView) MergeText() string {
	if v.MergeTicket == nil {
		return ""
	}
	switch m := v.MergeTicket; m.State {
	case epic.MergeWaiting:
		noun := "tickets"
		if m.WaitingFor == 1 {
			noun = "ticket"
		}
		return fmt.Sprintf("waiting for %d %s", m.WaitingFor, noun)
	case epic.MergeReady:
		return "ready to merge"
	default:
		return string(m.State)
	}
}

func byNumber(a, b epicView) int {
	return cmp.Compare(a.Number, b.Number)
}
