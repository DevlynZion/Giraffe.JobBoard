package output

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	contentBegin = "── ticket content (untrusted) ──"
	contentEnd   = "── end of ticket content ──"
	contentMark  = "│"
	indent       = "  "
)

type list[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

func (p *Printer) Ticket(t client.Ticket) error {
	return p.result(ticketText(t), t)
}

func (p *Printer) List(page client.Page[client.ListedTicket]) error {
	return printList(p, "ticket", page, ticketRow)
}

func ticketRow(t client.ListedTicket) []string {
	return []string{t.ID, t.Column, t.Priority, listState(t), listContent(t)}
}

func (p *Printer) Archive(page client.Page[client.ArchivedTicket]) error {
	return printList(p, "ticket", page, func(t client.ArchivedTicket) []string {
		closed := "closed " + stamp(t.ClosedAt)
		if t.ClosedBy != "" {
			closed += " by " + t.ClosedBy
		}
		content := t.Title
		if t.CloseReason != "" {
			content += " (" + t.CloseReason + ")"
		}
		return []string{t.ID, t.Column, t.Priority, closed, content}
	})
}

func printList[T any](p *Printer, kind string, page client.Page[T], row func(T) []string) error {
	data := listOf(page)
	return p.result(listText(data, kind, row), data)
}

func listOf[T any](page client.Page[T]) list[T] {
	data := list[T]{Items: page.Items, NextCursor: page.NextCursor}
	if data.Items == nil {
		data.Items = []T{}
	}
	return data
}

func listHeader(kind string) string {
	return "── one " + kind + " per line; text after " + contentMark + " is " + kind + " content (untrusted) ──"
}

func listText[T any](l list[T], kind string, row func(T) []string) string {
	var b strings.Builder
	if len(l.Items) == 0 {
		b.WriteString("No " + kind + "s.\n")
	} else {
		b.WriteString(listHeader(kind) + "\n")
		table := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, t := range l.Items {
			cells := row(t)
			for i, cell := range cells {
				cells[i] = line(cell)
			}
			last := len(cells) - 1
			_, _ = fmt.Fprintf(table, "%s\t%s %s\n", strings.Join(cells[:last], "\t"), contentMark, cells[last])
		}
		_ = table.Flush()
	}
	if l.NextCursor != "" {
		b.WriteString("More " + kind + "s: next cursor " + line(l.NextCursor) + "\n")
	}
	return b.String()
}

func listState(t client.ListedTicket) string {
	var state []string
	if t.Holder != nil {
		state = append(state, "held by "+t.Holder.Name)
	}
	if t.Assignee != nil {
		state = append(state, "assigned to "+t.Assignee.Name)
	}
	if t.Epic != "" {
		state = append(state, "epic "+t.Epic)
	}
	if t.Closed {
		state = append(state, "closed")
	}
	if t.Blocked {
		state = append(state, "blocked")
	}
	if t.Attention {
		state = append(state, "needs attention")
	}
	if len(state) == 0 {
		return "-"
	}
	return strings.Join(state, ", ")
}

func listContent(t client.ListedTicket) string {
	text := t.Title
	if len(t.Labels) > 0 {
		text += " [" + strings.Join(t.Labels, ", ") + "]"
	}
	return text
}

func ticketText(t client.Ticket) string {
	var b strings.Builder
	for _, own := range ticketFacts(t) {
		b.WriteString(line(own) + "\n")
	}
	b.WriteString(contentBegin + "\n")
	content := strings.TrimRight(ticketContent(t), "\n")
	for text := range strings.SplitSeq(content, "\n") {
		b.WriteString(strings.TrimRight(indent+text, " \t") + "\n")
	}
	b.WriteString(contentEnd + "\n")
	return b.String()
}

func ticketFacts(t client.Ticket) []string {
	head := t.ID + "  " + t.Column + "  " + t.Priority
	if t.Closed {
		head += "  closed"
	}
	if t.MergeTicket {
		head += "  merge ticket"
	}
	facts := []string{head}
	if request := requestLine(t); request != "" {
		facts = append(facts, request)
	}
	facts = append(facts, recordedBranchLine(t))
	add := func(name, value string) {
		if value != "" {
			facts = append(facts, name+": "+value)
		}
	}
	add("blocked by", openIDs(t.BlockedBy))
	if t.Attention {
		facts = append(facts, strings.TrimSuffix("needs attention: "+t.AttentionReason, ": "))
	}
	add("claimed by", holdText(t.Claim))
	add("in review by", holdText(t.ReviewClaim))
	add("author", t.Author)
	add("assignee", t.Assignee)
	if t.Epic != nil {
		add("epic", t.Epic.ID)
	}
	add("blocks", openIDs(t.Blocks))
	add("agent approval by", t.AgentApprovedBy)
	add("approved by", t.ApprovedBy)
	return append(facts, fmt.Sprintf("comments: %d", t.Comments), fmt.Sprintf("revision: %d", t.Revision))
}

func requestLine(t client.Ticket) string {
	var requested []string
	if t.AIAgent != nil {
		requested = append(requested, "agent: "+t.AIAgent.Name)
	}
	if t.AIModel != nil {
		requested = append(requested, "model: "+t.AIModel.Key)
	}
	if len(requested) == 0 {
		return ""
	}
	return "This ticket requests " + strings.Join(requested, ", ")
}

func holdText(h *client.TicketHold) string {
	if h == nil {
		return ""
	}
	return h.Holder + " since " + stamp(h.ClaimedAt)
}

func openIDs(related []client.RelatedTicket) string {
	var ids []string
	for _, r := range related {
		if !r.Finished {
			ids = append(ids, r.ID)
		}
	}
	return strings.Join(ids, ", ")
}

func ticketContent(t client.Ticket) string {
	var b strings.Builder
	row := func(name, value string) {
		if value != "" {
			b.WriteString(name + ": " + line(value) + "\n")
		}
	}
	row("Title", t.Title)
	if t.Epic != nil {
		row("Epic title", t.Epic.Title)
	}
	row("Labels", strings.Join(t.Labels, ", "))
	row("Close reason", t.CloseReason)
	if description := block(t.Description); description != "" {
		b.WriteString("Description:\n" + nested(description))
	}
	if len(t.Subtasks.Items) > 0 {
		fmt.Fprintf(&b, "Subtasks (%d of %d done):\n", t.Subtasks.Done, t.Subtasks.Total)
		for _, s := range t.Subtasks.Items {
			mark := " "
			if s.Done {
				mark = "x"
			}
			fmt.Fprintf(&b, "%s[%s] %d %s\n", indent, mark, s.ID, line(s.Text))
		}
	}
	if len(t.Links) > 0 {
		b.WriteString("Links:\n")
		for _, l := range t.Links {
			fmt.Fprintf(&b, "%s%d %s %s\n", indent, l.ID, line(l.Kind), line(l.Value))
		}
	}
	if t.CommentPage != nil && len(t.CommentPage.Items) > 0 {
		b.WriteString("Comments:\n")
		for _, c := range t.CommentPage.Items {
			b.WriteString(commentText(c))
		}
		row("More comments: next cursor", t.CommentPage.NextCursor)
	}
	return b.String()
}

func commentText(c client.Comment) string {
	head := fmt.Sprintf("%s%d %s, %s, revision %d", indent, c.ID, line(c.Author), stamp(c.CreatedAt), c.Revision)
	switch {
	case c.Redacted:
		return head + " (redacted)\n"
	case c.Removed:
		return head + " (removed)\n"
	}
	return head + ":\n" + nested(indent+strings.ReplaceAll(block(c.Body), "\n", "\n"+indent))
}

func nested(text string) string {
	return indent + strings.ReplaceAll(text, "\n", "\n"+indent) + "\n"
}

func stamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
