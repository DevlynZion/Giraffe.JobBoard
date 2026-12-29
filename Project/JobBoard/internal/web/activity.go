package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/activity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

var errActivityNotConfigured = errors.New("web: the activity service is not configured")

type activityRow struct {
	historyRow
	Ticket string
	Epic   string
}

type activityFeed struct {
	Path   string
	Cursor string
	Rows   []activityRow
	Next   string
}

type activityPage struct {
	BoardKey  string
	BoardName string
	Feed      activityFeed
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, boardsPath+"{key}/activity", s.activityPage)
		s.handle(r, http.MethodGet, boardsPath+"{key}/activity/entries", s.activityEntries)
	})
}

func (f activityFeed) LiveURL() string {
	return f.url(f.Path+"/entries", f.Cursor)
}

func (f activityFeed) OlderURL() string {
	return f.url(f.Path, f.Next)
}

func (f activityFeed) url(path, cursor string) string {
	query := url.Values{}
	if cursor != "" {
		query.Set(ticket.FieldCursor, cursor)
	}
	return withQuery(path, query)
}

func (s *Site) activityPage(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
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
	feed, err := s.activityFeed(r, p, b.Key)
	if err != nil {
		return err
	}
	return s.render(w, r, p, "activity", view{Title: b.Key + " · Activity", Live: updates, Data: activityPage{BoardKey: b.Key, BoardName: b.Name, Feed: feed}})
}

func (s *Site) activityEntries(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	feed, err := s.activityFeed(r, p, strings.ToUpper(r.PathValue("key")))
	if err != nil {
		return err
	}
	return s.fragment(w, "activity", "activity_entries", feed)
}

func (s *Site) activityFeed(r *http.Request, p auth.Principal, key string) (activityFeed, error) {
	feed := activityFeed{Path: boardsPath + url.PathEscape(key) + "/activity", Cursor: r.URL.Query().Get(ticket.FieldCursor)}
	if s.deps.Activity == nil {
		return feed, errActivityNotConfigured
	}
	found, err := s.deps.Activity.List(r.Context(), p, key, activity.Filter{}, ticket.Page{Cursor: feed.Cursor})
	if err != nil {
		return feed, err
	}
	for _, e := range found.Entries {
		feed.Rows = append(feed.Rows, activityRow{historyRow: historyRowOf(e.HistoryEntry), Ticket: e.Ticket, Epic: e.Epic})
	}
	feed.Next = found.NextCursor
	return feed, nil
}
