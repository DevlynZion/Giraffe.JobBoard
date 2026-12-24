package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const timeLayout = "2006-01-02 15:04"

type detail struct {
	id      string
	request int
	loading bool
	stale   bool
	loaded  bool
	gone    string
	ticketRead
	pulls []client.PullRequestStatus
	pane  viewport.Model
	drawn bool
}

type ticketRead struct {
	ticket       client.Ticket
	comments     []client.Comment
	history      []client.HistoryEntry
	olderHistory bool
	noHistory    bool
}

type detailLoadedMsg struct {
	gen     int
	id      string
	request int
	read    ticketRead
	err     error
}

func (m *model) openDetail(id string) tea.Cmd {
	m.detail = &detail{id: id, stale: true, pane: viewport.New()}
	m.detail.pane.KeyMap = m.keys.scrolling()
	m.keepPulls()
	return m.loadDetail()
}

func (m *model) keepPulls() {
	if m.detail == nil {
		return
	}
	if at, ok := m.find(m.detail.id); ok {
		m.detail.pulls = m.groups[at.group].rows[at.row].pulls
	}
}

func (d *detail) concerns(change changedFields) bool {
	id := string(change.ID)
	related := func(r client.RelatedTicket) bool { return r.ID == id }
	return d.loading || id == "" || d.id == id || slices.Contains(change.BlockedBy, d.id) ||
		slices.ContainsFunc(d.ticket.BlockedBy, related) || slices.ContainsFunc(d.ticket.Blocks, related)
}

func (d *detail) inEpic(id string) bool {
	return d.ticket.Epic != nil && d.ticket.Epic.ID == id
}

func (d *detail) linkedPulls() []client.PullRequestStatus {
	return slices.DeleteFunc(slices.Clone(d.pulls), func(p client.PullRequestStatus) bool {
		return !slices.ContainsFunc(d.ticket.Links, func(l client.Link) bool {
			return l.PullRequest != nil && sanitize.Line(l.PullRequest.Owner) == p.Owner && sanitize.Line(l.PullRequest.Repo) == p.Repo && l.PullRequest.Number == p.Number
		})
	})
}

func (m *model) loadDetail() tea.Cmd {
	d := m.detail
	if d == nil || m.live.stream == nil || d.loading || !d.stale || d.gone != "" {
		return nil
	}
	m.live.requests++
	d.loading, d.stale, d.request = true, false, m.live.requests
	ctx, api := m.live.ctx, m.api
	msg := detailLoadedMsg{gen: m.live.gen, id: d.id, request: d.request}
	return func() tea.Msg {
		msg.read, msg.err = readTicket(ctx, api, msg.id)
		return msg
	}
}

func readTicket(ctx context.Context, api API, id string) (ticketRead, error) {
	t, err := api.Ticket(ctx, id)
	if err != nil {
		return ticketRead{}, err
	}
	read := ticketRead{ticket: t}
	if t.CommentPage != nil {
		read.comments = t.CommentPage.Items
		if t.CommentPage.NextCursor != "" {
			read.comments, err = allPages(func(page client.PageOptions) (client.Page[client.Comment], error) {
				return api.Comments(ctx, id, page)
			})
			if err != nil {
				return ticketRead{}, err
			}
		}
	}
	history, err := api.History(ctx, id, client.PageOptions{Limit: pageLimit})
	if err != nil {
		if endsSession(err) || connectionLost(err) {
			return ticketRead{}, err
		}
		read.noHistory = true
	}
	read.history, read.olderHistory = history.Items, history.NextCursor != ""
	return read, nil
}

func connectionLost(err error) bool {
	var known *client.Error
	return errors.As(err, &known) && known.ConnectionLost()
}

func endsSession(err error) bool {
	var known *client.Error
	if !errors.As(err, &known) {
		return false
	}
	switch known.Code {
	case contract.IdentityNotResolved, contract.AccountDisabled, contract.ClientTooOld:
		return true
	}
	return false
}

func (m *model) detailLoaded(msg detailLoadedMsg) tea.Cmd {
	if msg.gen != m.live.gen {
		return nil
	}
	if msg.err != nil && (connectionLost(msg.err) || endsSession(msg.err)) {
		return m.disconnected(msg.err)
	}
	d := m.detail
	if d == nil || d.request != msg.request {
		return m.settled()
	}
	d.loading = false
	if msg.err != nil {
		d.gone = goneText(d.id, msg.err)
	} else {
		d.ticketRead, d.loaded = msg.read, true
	}
	return m.settled()
}

func goneText(id string, err error) string {
	var known *client.Error
	if errors.As(err, &known) && (known.Code == contract.NotFound || known.Code == contract.Forbidden || known.Status == http.StatusGone) {
		return id + " is no longer available to you."
	}
	return id + " cannot be shown: " + sanitize.Line(err.Error())
}

func (m *model) layoutDetail() {
	d := m.detail
	d.pane.SetWidth(m.width)
	d.pane.SetHeight(m.pageSize())
	if !d.drawn {
		d.pane.SetContentLines(m.detailLines())
		d.drawn = true
	}
}

func (m *model) detailView() []string {
	m.layoutDetail()
	return strings.Split(m.detail.pane.View(), "\n")
}

func (m *model) detailLines() []string {
	d := m.detail
	switch {
	case d.gone != "":
		return m.wrapped(d.gone, 0)
	case !d.loaded && !m.live.writable() && !d.loading:
		return m.wrapped(d.id+" is not loaded: it will be read once JobBoard is reachable again.", 0)
	case !d.loaded:
		return []string{d.id + ": loading" + m.marks.ellipsis}
	}
	lines := m.fieldLines()
	section := func(title string, body []string) {
		if len(body) > 0 {
			lines = append(append(lines, "", strong.Render(title)), body...)
		}
	}
	section("Description", m.textLines(d.ticket.Description, 2))
	section(fmt.Sprintf("Subtasks (%d of %d done)", d.ticket.Subtasks.Done, d.ticket.Subtasks.Total), m.subtaskLines())
	section("Links", m.linkLines())
	section(fmt.Sprintf("Comments (%d)", len(d.comments)), m.commentLines())
	section("History", m.historyLines())
	return lines
}

func (m *model) wrapped(text string, indent int) []string {
	margin := strings.Repeat(" ", indent)
	lines := strings.Split(ansi.Wrap(text, max(m.width-indent, 1), ""), "\n")
	for i, line := range lines {
		lines[i] = margin + line
	}
	return lines
}

func (m *model) textLines(text string, indent int) []string {
	text = strings.TrimRight(strings.ReplaceAll(sanitize.Terminal(text), "\t", "    "), "\n ")
	if text == "" {
		return nil
	}
	return m.wrapped(text, indent)
}

func (m *model) stamp(t time.Time) string {
	return t.In(m.now().Location()).Format(timeLayout)
}

func (m *model) fieldLines() []string {
	t := m.detail.ticket
	var lines []string
	for _, line := range m.wrapped(sanitize.Line(t.ID+"  "+t.Title), 0) {
		lines = append(lines, strong.Render(line))
	}
	field := func(name, value string) {
		if value != "" {
			lines = append(lines, m.wrapped(name+": "+sanitize.Line(value), 0)...)
		}
	}
	hold := func(h *client.TicketHold) string {
		if h == nil {
			return ""
		}
		return h.Holder + " since " + m.stamp(h.ClaimedAt)
	}
	entry := func(c *client.CatalogueEntry) string {
		if c == nil {
			return ""
		}
		return c.Name
	}
	when := func(at time.Time, by string) string {
		if at.IsZero() {
			return ""
		}
		if by == "" {
			return m.stamp(at)
		}
		return m.stamp(at) + " by " + by
	}
	column := columnTitles[t.Column]
	if t.Closed {
		column += " (closed)"
	}
	field("Column", column)
	field("Priority", t.Priority)
	if t.Epic != nil {
		field("Epic", t.Epic.ID+"  "+t.Epic.Title)
	}
	if t.MergeTicket {
		field("Merge ticket", "yes")
	}
	field("Labels", strings.Join(t.Labels, ", "))
	field("Held by", hold(t.Claim))
	field("In review by", hold(t.ReviewClaim))
	field("Assignee", t.Assignee)
	field("Author", t.Author)
	field("Blocked by", relatedText(t.BlockedBy))
	field("Blocks", relatedText(t.Blocks))
	if t.Attention {
		field("Needs attention", cmp.Or(t.AttentionReason, "yes"))
	}
	for _, p := range m.detail.linkedPulls() {
		field("Pull request", p.Owner+"/"+p.Repo+" "+pullText(p, m.now()))
	}
	field("Requested AI agent", entry(t.AIAgent))
	field("Requested AI model", entry(t.AIModel))
	field("Branch", t.Branch)
	field("Base branch", t.BaseBranch)
	field("Approved", when(t.ApprovedAt, t.ApprovedBy))
	field("Agent approval", when(t.AgentApprovedAt, t.AgentApprovedBy))
	field("Created", when(t.CreatedAt, t.CreatedBy))
	field("Updated", when(t.UpdatedAt, t.UpdatedBy))
	field("Done", when(t.DoneAt, ""))
	if t.Closed {
		field("Closed", when(t.ClosedAt, t.ClosedBy))
		field("Close reason", t.CloseReason)
	}
	field("Revision", fmt.Sprint(t.Revision))
	return lines
}

func relatedText(related []client.RelatedTicket) string {
	names := make([]string, len(related))
	for i, r := range related {
		names[i] = r.ID + " " + r.Title
		if r.Finished {
			names[i] += " (finished)"
		}
	}
	return strings.Join(names, "; ")
}

func (m *model) subtaskLines() []string {
	var lines []string
	for _, s := range m.detail.ticket.Subtasks.Items {
		box := "[ ] "
		if s.Done {
			box = "[x] "
		}
		lines = append(lines, m.wrapped(box+sanitize.Line(s.Text), 2)...)
	}
	return lines
}

func (m *model) linkLines() []string {
	var lines []string
	for _, l := range m.detail.ticket.Links {
		lines = append(lines, m.wrapped(sanitize.Line(l.Kind+": "+l.Value), 2)...)
	}
	return lines
}

func (m *model) commentLines() []string {
	var lines []string
	for _, c := range m.detail.comments {
		head := sanitize.Line(c.Author) + ", " + m.stamp(c.CreatedAt)
		if !c.EditedAt.IsZero() {
			head += " (edited)"
		}
		if c.Removed && !c.Redacted {
			head += ": removed by " + sanitize.Line(c.RemovedBy)
		}
		for _, line := range m.wrapped(head, 2) {
			lines = append(lines, person.Render(line))
		}
		lines = append(lines, m.textLines(c.Body, 4)...)
	}
	return lines
}

func (m *model) historyLines() []string {
	d := m.detail
	if d.noHistory {
		return []string{"  The history is not available."}
	}
	var lines []string
	for _, e := range d.history {
		who := "system"
		if e.Actor != nil {
			who = personText(*e.Actor)
		}
		what := sanitize.Line(e.Message)
		if what == "" {
			what = strings.TrimSpace(sanitize.Line(e.Action + " " + e.Field))
		}
		lines = append(lines, m.wrapped(m.stamp(e.At)+"  "+who+" via "+sanitize.Line(e.Interface)+": "+what, 2)...)
	}
	if d.olderHistory {
		lines = append(lines, fmt.Sprintf("  Older entries are not shown (only the latest %d are).", len(d.history)))
	}
	return lines
}
