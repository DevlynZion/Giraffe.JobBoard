package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const (
	headerHTMXRetarget = "HX-Retarget"
	headerHTMXReswap   = "HX-Reswap"

	confirmHost   = "#ticket-confirm"
	fieldConfirm  = "confirm"
	fieldRevision = "revision"
	epicKeySuffix = "/epic"
)

type ticketCall struct {
	ctx     context.Context
	actor   ticket.Actor
	ref     string
	form    url.Values
	item    int64
	blocker string
	through int64
}

type ticketWrite struct {
	path string
	part string
	text string
	do   func(s *Site, c *ticketCall) error
}

type formField struct {
	Name  string
	Value string
}

type confirmDialog struct {
	Title   string
	Text    string
	Button  string
	Action  string
	Target  string
	Fields  []formField
	Ref     string
	What    string
	By      string
	At      time.Time
	Diff    []diffLine
	Reload  string
	Changed bool
	Edited  bool
}

var ticketWrites = []ticketWrite{
	{path: "title", part: partTitle, text: ticket.FieldTitle, do: (*Site).saveTitle},
	{path: "description", part: partDescription, text: ticket.FieldDescription, do: (*Site).saveDescription},
	{path: "details", part: partDetails, do: (*Site).saveDetails},
	{path: "labels", part: partLabels, do: (*Site).addLabel},
	{path: "labels/remove", part: partLabels, do: (*Site).removeLabel},
	{path: "subtasks", part: partSubtasks, do: (*Site).addSubtask},
	{path: "subtasks/{item}/done", part: partSubtasks, do: (*Site).checkSubtask},
	{path: "subtasks/{item}/text", part: partSubtasks, do: (*Site).rewordSubtask},
	{path: "subtasks/{item}/place", part: partSubtasks, do: (*Site).placeSubtask},
	{path: "subtasks/{item}/remove", part: partSubtasks, do: (*Site).removeSubtask},
	{path: "links", part: partLinks, do: (*Site).addLink},
	{path: "links/{item}/remove", part: partLinks, do: (*Site).removeLink},
	{path: "blockers", part: partDependencies, do: (*Site).addBlocker},
	{path: "blockers/{blocker}/remove", part: partDependencies, do: (*Site).removeBlocker},
	{path: "comments", part: partComments, do: (*Site).addComment},
	{path: "comments/{item}/text", part: partComments, text: ticket.FieldComment, do: (*Site).editComment},
	{path: "comments/{item}/remove", part: partComments, do: (*Site).removeComment},
	{path: "attention/clear", part: partStatus, do: (*Site).clearAttention},
	{path: "claim", part: partStatus, do: (*Site).claimTicket},
	{path: "release", part: partStatus, do: (*Site).releaseTicket},
	{path: "takeover", part: partStatus, do: (*Site).takeOverTicket},
	{path: "handover", part: partStatus, do: (*Site).handOverTicket},
	{path: "approve", part: partStatus, do: (*Site).approveTicket},
	{path: "request-changes", part: partStatus, do: (*Site).requestChanges},
	{path: "close", part: partStatus, do: (*Site).closeTicket},
	{path: "reopen", part: partStatus, do: (*Site).reopenTicket},
}

func (c *ticketCall) confirmed() bool {
	return c.form.Get(fieldConfirm) != ""
}

func (c *ticketCall) text(name string) string {
	return unixLines(c.form.Get(name))
}

func unixLines(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func textMark(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (c *ticketCall) revision() int64 {
	n, err := strconv.ParseInt(c.form.Get(fieldRevision), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (c *ticketCall) fields(except ...string) []formField {
	var out []formField
	for name, values := range c.form {
		if !slices.Contains(except, name) && len(values) > 0 {
			out = append(out, formField{Name: name, Value: c.text(name)})
		}
	}
	slices.SortFunc(out, func(a, b formField) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (s *Site) writeTicket(tw ticketWrite) pageHandler {
	return func(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
		if err := s.ticketServices(); err != nil {
			return err
		}
		key, number, err := ticket.ParseRef(r.PathValue("id"))
		if err != nil {
			return err
		}
		actor, err := webActor(r, p)
		if err != nil {
			return err
		}
		c := &ticketCall{ctx: r.Context(), actor: actor, ref: ticket.Ref(key, number), form: r.PostForm, blocker: r.PathValue("blocker")}
		if item := r.PathValue("item"); item != "" {
			if c.item, err = strconv.ParseInt(item, 10, 64); err != nil {
				return errNoItem
			}
		}
		if err := tw.do(s, c); err != nil {
			return s.refusedWrite(w, r, tw, c, err)
		}
		return s.answerPart(w, r, p, c.ref, partRequest{part: tw.part, written: true, through: c.through})
	}
}

func (s *Site) refusedWrite(w http.ResponseWriter, r *http.Request, tw ticketWrite, c *ticketCall, err error) error {
	d, _ := errs.DetailsOf(err)
	dialog := confirmDialog{Action: r.URL.Path, Target: "#ticket-" + tw.part, Ref: c.ref}
	switch code := contract.CodeOf(err); {
	case code == contract.PossibleSecret:
		dialog.Title, dialog.Text, dialog.Button = "Possible secret", "Not saved: "+d.Reason+".", "Save it anyway"
	case code == contract.Conflict && d.Field == claim.FieldConfirm && d.Warning != "":
		dialog.Title, dialog.Text, dialog.Button = "Take over "+c.ref, d.Warning, "Take over"
	case code == contract.Conflict && d.Field == fieldRevision && tw.text != "":
		return s.answerConflict(w, tw, c, dialog)
	default:
		return refusedMove(err, time.Now())
	}
	dialog.Fields = append(c.fields(fieldConfirm), formField{Name: fieldConfirm, Value: "1"})
	return s.answerDialog(w, "ticket_confirm", dialog)
}

func (s *Site) answerConflict(w http.ResponseWriter, tw ticketWrite, c *ticketCall, dialog confirmDialog) error {
	p := c.actor.Principal
	v, err := s.ticketView(c.ctx, p, c.ref)
	if err != nil {
		return err
	}
	dialog.What, dialog.Reload = tw.text, ticketsPath+c.ref+"/parts/"+tw.part+"?focus=1"
	saved, revision := v.Title, v.Revision
	switch tw.text {
	case ticket.FieldDescription:
		saved = v.Description
	case ticket.FieldComment:
		found, err := s.findComment(c.ctx, p, c.ref, c.item)
		if err != nil {
			return err
		}
		saved, revision = found.Body, found.Revision
		id := strconv.FormatInt(c.item, 10)
		dialog.What, dialog.By, dialog.At, dialog.Edited = "comment "+id, found.Author, found.EditedAt, true
		dialog.Reload += "&through=" + id
	}
	was := fieldBefore + tw.text
	if tw.text != ticket.FieldComment && c.form.Get(was) != textMark(saved) {
		if dialog.By, dialog.At, dialog.Edited, err = s.lastEdit(c.ctx, p, c.ref, tw.text); err != nil {
			return err
		}
	}
	shown, mine := unixLines(saved), c.text(tw.text)
	dialog.Changed = shown != mine
	dialog.Diff = diffLines(shown, mine)
	dialog.Fields = append(c.fields(fieldRevision, was), formField{Name: fieldRevision, Value: strconv.FormatInt(revision, 10)}, formField{Name: was, Value: textMark(saved)})
	return s.answerDialog(w, "ticket_conflict", dialog)
}

func (s *Site) lastEdit(ctx context.Context, p auth.Principal, ref, field string) (by string, at time.Time, found bool, err error) {
	page := ticket.Page{Limit: ticket.MaxPageLimit}
	for {
		history, err := s.deps.Tickets.History(ctx, p.AccountID, ref, page)
		if err != nil {
			return "", time.Time{}, false, err
		}
		i := slices.IndexFunc(history.Entries, func(e ticket.HistoryEntry) bool { return e.Field == field })
		if i >= 0 {
			row := historyRowOf(history.Entries[i])
			return row.Who, row.At, true, nil
		}
		if page.Cursor = history.NextCursor; page.Cursor == "" {
			return "", time.Time{}, false, nil
		}
	}
}

func (s *Site) answerDialog(w http.ResponseWriter, name string, dialog confirmDialog) error {
	w.Header().Set(headerHTMXRetarget, confirmHost)
	w.Header().Set(headerHTMXReswap, "innerHTML")
	return s.fragment(w, "ticket", name, dialog)
}
