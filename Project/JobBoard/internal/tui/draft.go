package tui

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type draft struct {
	id        string
	title     string
	field     string
	text      string
	saved     string
	optional  bool
	long      bool
	inEditor  bool
	revision  int64
	confirmed bool
	key       string
	unsure    bool
	read      func(client.Ticket) string
	send      func(ctx context.Context, api API, d draft, opts ...client.WriteOption) (done string, err error)
}

func (d *draft) setText(text string) {
	if text != d.text {
		d.text, d.confirmed = text, false
		d.newRequest()
	}
}

func (d *draft) newRequest() {
	d.key, d.unsure = "", false
}

type editedMsg struct {
	draft *draft
	text  string
	err   error
}

func titleOf(t client.Ticket) string {
	return sanitize.Line(t.Title)
}

func descriptionOf(t client.Ticket) string {
	return unixLines(t.Description)
}

func unixLines(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func (m *model) askNew() tea.Cmd {
	board := m.board.Key
	return m.write(&draft{
		title: "Title of the new ticket",
		send: func(ctx context.Context, api API, d draft, opts ...client.WriteOption) (string, error) {
			got, err := api.CreateTicket(ctx, board, client.NewTicket{Title: d.text, ConfirmPossibleSecret: d.confirmed}, opts...)
			return "Created " + sanitize.Line(got.Data.ID) + " in " + columnTitles[got.Data.Column] + ".", err
		},
	})
}

func (m *model) askEdit(t target) tea.Cmd {
	return m.open((&prompt{title: "Edit " + t.id, choices: []choice{
		{"t", "title", func() tea.Cmd {
			return m.editText(draft{id: t.id, field: "title", read: titleOf})
		}},
		{"d", "description, in your editor", func() tea.Cmd {
			return m.editText(draft{id: t.id, field: "description", read: descriptionOf, inEditor: true})
		}},
	}}).cancellable())
}

func (m *model) editText(d draft) tea.Cmd {
	d.title = "New " + d.field + " of " + d.id
	d.send = func(ctx context.Context, api API, d draft, opts ...client.WriteOption) (string, error) {
		edit := client.TicketEdit{Revision: d.revision, Title: &d.text, ConfirmPossibleSecret: d.confirmed}
		if d.field == "description" {
			edit.Title, edit.Description = nil, &d.text
		}
		_, err := api.EditTicket(ctx, d.id, edit, opts...)
		return "Changed the " + d.field + " of " + d.id + ".", err
	}
	return m.readTicket(d.id, func(t client.Ticket) tea.Cmd {
		d.saved, d.revision = d.read(t), t.Revision
		d.text = d.saved
		return m.write(&d)
	}, m.complain)
}

func (m *model) askComment(t target) tea.Cmd {
	return m.write(&draft{
		id: t.id, title: "Comment on " + t.id, long: true,
		send: func(ctx context.Context, api API, d draft, opts ...client.WriteOption) (string, error) {
			_, err := api.AddComment(ctx, d.id, client.CommentText{Body: d.text, ConfirmPossibleSecret: d.confirmed}, opts...)
			return "Commented on " + d.id + ".", err
		},
	})
}

func (m *model) askAssignee(t target) tea.Cmd {
	return m.readTicket(t.id, func(read client.Ticket) tea.Cmd {
		assignee := sanitize.Line(read.Assignee)
		return m.write(&draft{
			id: t.id, title: "Account that should do " + t.id + " (empty for nobody)", text: assignee, saved: assignee,
			send: func(ctx context.Context, api API, d draft, opts ...client.WriteOption) (string, error) {
				_, err := api.EditTicket(ctx, d.id, client.TicketEdit{Assignee: &d.text}, opts...)
				if d.text == "" {
					return d.id + " is assigned to nobody now.", err
				}
				return d.id + " is assigned to " + d.text + " now.", err
			},
		})
	}, m.complain)
}

func (m *model) askClose(t target) tea.Cmd {
	return m.write(&draft{
		id: t.id, title: "Close " + t.id + ": reason (may be empty)", optional: true,
		send: func(ctx context.Context, api API, d draft, opts ...client.WriteOption) (string, error) {
			_, err := api.CloseTicket(ctx, d.id, client.TicketClosing{Reason: d.text, ConfirmPossibleSecret: d.confirmed}, opts...)
			return "Closed " + d.id + ".", err
		},
	})
}

func (m *model) write(d *draft) tea.Cmd {
	if d.inEditor {
		m.busy = true
		return m.editor(d.text, func(text string, err error) tea.Msg { return editedMsg{draft: d, text: text, err: err} })
	}
	p := &prompt{title: d.title, input: m.newInput(d.text), confirm: "save", enter: func(text string) tea.Cmd {
		return m.offer(d, strings.TrimSpace(text))
	}}
	if d.long {
		p.choices = []choice{{"ctrl+o", "write it in your editor", func() tea.Cmd {
			d.setText(p.input.Value())
			d.inEditor = true
			return m.write(d)
		}}}
	}
	return m.open(p)
}

func (m *model) edited(msg editedMsg) tea.Cmd {
	m.busy = false
	d := msg.draft
	if msg.err != nil {
		err := errors.New("the editor (EDITOR) did not finish: " + msg.err.Error())
		if d.text == d.saved {
			return m.complain(err)
		}
		return m.refuse(d, err)
	}
	text := unixLines(strings.TrimPrefix(msg.text, "\ufeff"))
	if !strings.HasSuffix(d.text, "\n") {
		text = strings.TrimSuffix(text, "\n")
	}
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	return m.offer(d, text)
}

func (m *model) offer(d *draft, text string) tea.Cmd {
	d.setText(text)
	if text == d.saved && !d.optional {
		m.say("Nothing changed.")
		return nil
	}
	if !utf8.ValidString(text) {
		return m.refuse(d, errors.New("the text is not valid UTF-8"))
	}
	if d.key == "" {
		d.key = client.NewRequestKey()
	}
	sent := *d
	return m.save(change{
		id: d.id,
		send: func(ctx context.Context, api API, opts ...client.WriteOption) (string, error) {
			return sent.send(ctx, api, sent, append([]client.WriteOption{client.WithRequestKey(sent.key)}, opts...)...)
		},
		refused: func(err error) tea.Cmd { return m.refuse(d, err) },
	})
}

func (m *model) refuse(d *draft, err error) tea.Cmd {
	again := func() tea.Cmd { return m.offer(d, d.text) }
	var known *client.Error
	code := contract.Unexpected
	if errors.As(err, &known) {
		code = known.Code
	}
	unanswered := known == nil || known.Status == 0 || known.ConnectionLost()
	d.unsure = code == contract.OutcomeUnknown || d.unsure && unanswered
	switch {
	case d.unsure:
		return m.askAgain(d, "Perhaps not saved", refusalText(err, m.now()), "try again, which does not do it twice", again)
	case code == contract.PossibleSecret:
		return m.askAgain(d, "Possible secret", "Not saved: "+known.Details.Reason+".", "save it anyway", func() tea.Cmd {
			d.confirmed = true
			d.newRequest()
			return again()
		})
	case code == contract.Conflict && known.Details.Field == "revision" && d.read != nil:
		return m.readTicket(d.id, func(t client.Ticket) tea.Cmd { return m.resolve(d, t, again) }, func(err error) tea.Cmd {
			return m.askAgain(d, "Not saved", refusalText(err, m.now()), "try again", again)
		})
	}
	return m.askAgain(d, "Not saved", refusalText(err, m.now()), "try again", again)
}

func (m *model) resolve(d *draft, t client.Ticket, again func() tea.Cmd) tea.Cmd {
	now, before := d.read(t), d.saved
	d.saved, d.revision = now, t.Revision
	d.newRequest()
	last := "Last change " + sinceText(m.now().Sub(t.UpdatedAt))
	if t.UpdatedBy != "" {
		last += " by " + sanitize.Line(t.UpdatedBy)
	}
	title := d.id + " changed while you were editing"
	switch now {
	case d.text:
		m.say("Somebody else already saved the same " + d.field + ".")
		return nil
	case before:
		return m.askAgain(d, title, last+". Nobody changed the "+d.field+". Nothing was saved.", "save yours", again)
	case "":
		now = "(empty)"
	}
	return m.askAgain(d, title, last+". Nothing was saved. The "+d.field+" is now:\n\n"+now, "replace it with yours", again)
}

func (m *model) askAgain(d *draft, title, text, yes string, again func() tea.Cmd) tea.Cmd {
	return m.open(&prompt{title: title, text: text, choices: []choice{
		{"y", yes, again},
		{"e", "change your text", func() tea.Cmd { return m.write(d) }},
		{keyCancel, "drop your text", nil},
	}})
}
