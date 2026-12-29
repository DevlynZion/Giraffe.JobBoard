package output

import (
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const progressWidth = 10

type shownEpic struct {
	client.Epic
	TicketPage list[client.ListedTicket] `json:"ticket_page"`
}

func (p *Printer) Epic(e client.Epic, tickets client.Page[client.ListedTicket]) error {
	page := listOf(tickets)
	return p.result(p.epicText(e, page), shownEpic{Epic: e, TicketPage: page})
}

func (p *Printer) Epics(page client.Page[client.EpicSummary]) error {
	return printList(p, "epic", page, func(e client.EpicSummary) []string {
		return []string{e.ID, ProgressText(e.Progress, p.ASCII), epicListState(e), e.Title}
	})
}

func (p *Printer) epicText(e client.Epic, tickets list[client.ListedTicket]) string {
	var b strings.Builder
	b.WriteString(line(e.ID+" "+e.Title) + "  " + ProgressText(e.Progress, p.ASCII) + "\n")
	for _, fact := range epicFacts(e.EpicSummary) {
		b.WriteString(line(fact) + "\n")
	}
	if description := block(e.Description); description != "" {
		b.WriteString(contentBegin + "\n" + indent + "Description:\n")
		for text := range strings.SplitSeq(description, "\n") {
			b.WriteString(strings.TrimRight(indent+indent+text, " \t") + "\n")
		}
		b.WriteString(contentEnd + "\n")
	}
	if e.Progress.Total > 0 {
		b.WriteString(listText(tickets, "ticket", ticketRow))
	}
	return b.String()
}

func ProgressText(progress client.EpicProgress, ascii bool) string {
	if progress.Total <= 0 {
		return "no tickets"
	}
	percent := progress.Finished * 100 / progress.Total
	if progress.Percent != nil {
		percent = *progress.Percent
	}
	return fmt.Sprintf("%s %d/%d %d%%", progressBar(progress.Finished, progress.Total, ascii), progress.Finished, progress.Total, percent)
}

func progressBar(finished, total int64, ascii bool) string {
	full, empty := "█", "░"
	if ascii {
		full, empty = "#", "-"
	}
	filled := min((finished*progressWidth+total/2)/total, progressWidth)
	if filled == progressWidth && finished < total {
		filled--
	}
	return "[" + strings.Repeat(full, int(filled)) + strings.Repeat(empty, int(progressWidth-filled)) + "]"
}

func epicFacts(e client.EpicSummary) []string {
	state := "state: " + e.State
	switch {
	case e.State == client.EpicClosed && !e.ClosedAt.IsZero():
		state += " " + stamp(e.ClosedAt)
		if e.ClosedBy != "" {
			state += " by " + e.ClosedBy
		}
	case epicComplete(e):
		state += ", complete"
	}
	facts := []string{state}
	if e.Progress.Total > 0 {
		c := e.Progress.Columns
		facts = append(facts, fmt.Sprintf("tickets: backlog %d, ready %d, in_progress %d, review %d, done %d, closed %d",
			c.Backlog, c.Ready, c.InProgress, c.Review, c.Done, e.Progress.Closed))
	}
	if flags := epicFlags(e.Progress); len(flags) > 0 {
		facts = append(facts, "flags: "+strings.Join(flags, ", "))
	}
	if e.Branch != "" {
		facts = append(facts, "Branch: "+e.Branch+" → base: "+e.BaseBranch)
	}
	if e.MergeTicket != nil {
		facts = append(facts, "merge ticket: "+e.MergeTicket.ID+", "+MergeStateText(*e.MergeTicket))
	}
	return append(facts, fmt.Sprintf("revision: %d", e.Revision))
}

func epicListState(e client.EpicSummary) string {
	var state []string
	if e.State == client.EpicClosed {
		state = append(state, "closed")
	} else if epicComplete(e) {
		state = append(state, "complete")
	}
	state = append(state, epicFlags(e.Progress)...)
	if e.Branch != "" {
		state = append(state, "branch "+e.Branch)
	}
	if e.MergeTicket != nil {
		state = append(state, e.MergeTicket.ID+" "+MergeStateText(*e.MergeTicket))
	}
	if len(state) == 0 {
		return "-"
	}
	return strings.Join(state, ", ")
}

func epicComplete(e client.EpicSummary) bool {
	return e.State != client.EpicClosed && e.Branch == "" && e.Progress.Total > 0 && e.Progress.Finished == e.Progress.Total
}

func epicFlags(p client.EpicProgress) []string {
	var flags []string
	if p.Blocked > 0 {
		flags = append(flags, fmt.Sprintf("%d blocked", p.Blocked))
	}
	switch {
	case p.Flagged == 1:
		flags = append(flags, "1 needs attention")
	case p.Flagged > 1:
		flags = append(flags, fmt.Sprintf("%d need attention", p.Flagged))
	}
	return flags
}

func MergeStateText(m client.EpicMergeTicket) string {
	switch {
	case m.State == client.MergeWaiting && m.WaitingFor == 1:
		return "waiting for 1 ticket"
	case m.State == client.MergeWaiting:
		return fmt.Sprintf("waiting for %d tickets", m.WaitingFor)
	case m.State == client.MergeReady:
		return "ready to merge"
	}
	return m.State
}
