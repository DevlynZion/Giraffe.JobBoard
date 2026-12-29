package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

var errNotOnBoard = errs.With(errs.ErrNotFound, errs.Details{Field: "ticket", Reason: "is not on this board"})

type archiveView struct {
	Path     string
	Text     string
	Cursor   string
	Tickets  []ticket.ArchivedTicket
	Next     string
	Reopened *ticket.Ticket
}

type archivePage struct {
	BoardKey  string
	BoardName string
	Text      string
	Problem   string
	List      archiveView
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, boardsPath+"{key}/archive", s.archivePage)
		s.handle(r, http.MethodGet, boardsPath+"{key}/archive/tickets", s.archiveTickets)
		s.handle(r, http.MethodPost, boardsPath+"{key}/archive/{id}/reopen", s.reopenArchived)
	})
}

func (p archivePage) MaxText() int {
	return validate.MaxSearchTextRunes
}

func (v archiveView) query(cursor string) url.Values {
	query := url.Values{}
	if v.Text != "" {
		query.Set(ticket.FieldQuery, v.Text)
	}
	if cursor != "" {
		query.Set(ticket.FieldCursor, cursor)
	}
	return query
}

func (v archiveView) LiveURL() string {
	return withQuery(v.Path+"/tickets", v.query(v.Cursor))
}

func (v archiveView) NewestURL() string {
	return withQuery(v.Path, v.query(""))
}

func (v archiveView) OlderURL() string {
	return withQuery(v.Path, v.query(v.Next))
}

func (v archiveView) ReopenURL(ref string) string {
	return withQuery(v.Path+"/"+url.PathEscape(ref)+"/reopen", v.query(v.Cursor))
}

func (s *Site) archivePage(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.Boards == nil {
		return errBoardsNotConfigured
	}
	b, err := s.deps.Boards.Get(r.Context(), p.AccountID, strings.ToUpper(r.PathValue("key")))
	if err != nil {
		return err
	}
	updates, err := s.liveBoard(r.Context(), p, b.Key, events.Selector{})
	if err != nil {
		return err
	}
	list, err := s.archive(r, p, b.Key)
	problem, isProblem := filterProblem(err)
	if err != nil && !isProblem {
		return err
	}
	page := archivePage{BoardKey: b.Key, BoardName: b.Name, Text: list.Text, Problem: problem, List: list}
	return s.render(w, r, p, "archive", view{Title: b.Key + " · Archive", Live: updates, Data: page})
}

func (s *Site) archive(r *http.Request, p auth.Principal, key string) (archiveView, error) {
	query := r.URL.Query()
	v := archiveView{
		Path:   boardsPath + url.PathEscape(key) + "/archive",
		Text:   strings.TrimSpace(query.Get(ticket.FieldQuery)),
		Cursor: query.Get(ticket.FieldCursor),
	}
	if s.deps.Tickets == nil {
		return v, errTicketsNotConfigured
	}
	found, err := s.deps.Tickets.ArchiveList(r.Context(), p.AccountID, key, ticket.Filter{Text: v.Text}, ticket.Page{Cursor: v.Cursor})
	v.Tickets, v.Next = found.Tickets, found.NextCursor
	return v, err
}

func (s *Site) archiveTickets(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	list, err := s.archive(r, p, strings.ToUpper(r.PathValue("key")))
	if err != nil {
		return err
	}
	return s.fragment(w, "archive", "archive_tickets", list)
}

func (s *Site) reopenArchived(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.Tickets == nil {
		return errTicketsNotConfigured
	}
	key, number, err := ticket.ParseRef(r.PathValue("id"))
	if err != nil {
		return err
	}
	if key != strings.ToUpper(r.PathValue("key")) {
		return errNotOnBoard
	}
	actor, err := webActor(r, p)
	if err != nil {
		return err
	}
	reopened, err := s.deps.Tickets.Reopen(r.Context(), actor, ticket.Ref(key, number), string(ticket.Backlog))
	if err != nil {
		return err
	}
	list, err := s.archive(r, p, key)
	if err != nil {
		return err
	}
	list.Reopened = &reopened
	return s.fragment(w, "archive", "archive_tickets", list)
}
