package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const (
	fieldGroup  = "group"
	groupByEpic = "epic"
	noEpicLane  = "none"
)

var errLane = errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldEpic, Reason: "must be an epic ID, or " + noEpicLane})

type boardLanes struct {
	Path     string
	Filter   ticket.Filter
	DoneOpen bool
	Lanes    []boardLane
}

type boardLane struct {
	ID      string
	Epic    *epicView
	Columns []boardColumn
	Refresh bool
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, boardsPath+"{key}/lanes", s.boardLanes)
		s.handle(r, http.MethodGet, boardsPath+"{key}/lanes/progress", s.laneProgress)
	})
}

func (l boardLanes) url(doneOpen bool) string {
	query := filterQuery(l.Filter)
	if doneOpen {
		query.Set("done", "1")
	}
	return withQuery(l.Path, query)
}

func (l boardLanes) LiveURL() string { return l.url(l.DoneOpen) }

func (l boardLanes) ToggleURL() string { return l.url(!l.DoneOpen) }

func (l boardLanes) ProgressURL() string { return l.Path + "/progress" }

func (s *Site) boardLanes(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	filter, err := parseFilter(r.URL.Query())
	if err != nil {
		return err
	}
	lanes, err := s.lanes(r, p, strings.ToUpper(r.PathValue("key")), filter, r.URL.Query().Has("done"), shownCells(r.URL.Query()["cell"]))
	if err != nil {
		return err
	}
	return s.fragment(w, "board", "lanes", lanes)
}

func (s *Site) laneProgress(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	key := strings.ToUpper(r.PathValue("key"))
	epics, err := s.openEpics(r, p, key)
	if err != nil {
		return err
	}
	out := boardLanes{Path: lanesPath(key)}
	for _, e := range epics {
		out.Lanes = append(out.Lanes, boardLane{ID: e.Ref, Epic: &e, Refresh: true})
	}
	return s.fragment(w, "board", "lane_progress", out)
}

func shownCells(cells []string) map[string]int {
	out := map[string]int{}
	for _, cell := range cells {
		id, shown, _ := strings.Cut(cell, ":")
		if n, err := strconv.Atoi(shown); err == nil {
			out[id] = n
		}
	}
	return out
}

func lanesPath(key string) string {
	return boardsPath + url.PathEscape(key) + "/lanes"
}

func (s *Site) openEpics(r *http.Request, p auth.Principal, key string) ([]epicView, error) {
	if s.deps.Epics == nil {
		return nil, errEpicsNotConfigured
	}
	var out []epicView
	page := ticket.Page{Limit: ticket.MaxPageLimit}
	for {
		found, err := s.deps.Epics.List(r.Context(), p.AccountID, key, page)
		if err != nil {
			return nil, err
		}
		open := found.Epics
		if i := slices.IndexFunc(open, func(e epic.Summary) bool { return e.State == epic.Closed }); i >= 0 {
			open, found.NextCursor = open[:i], ""
		}
		out = append(out, epicViews(open)...)
		if page.Cursor = found.NextCursor; page.Cursor == "" {
			slices.SortFunc(out, byNumber)
			return out, nil
		}
	}
}

func (s *Site) lanes(r *http.Request, p auth.Principal, key string, filter ticket.Filter, doneOpen bool, shown map[string]int) (boardLanes, error) {
	out := boardLanes{Path: lanesPath(key), Filter: filter, DoneOpen: doneOpen}
	epics, err := s.openEpics(r, p, key)
	if err != nil {
		return out, err
	}
	for _, e := range epics {
		out.Lanes = append(out.Lanes, boardLane{ID: e.Ref, Epic: &e})
	}
	out.Lanes = append(out.Lanes, boardLane{ID: noEpicLane})
	for i := range out.Lanes {
		lane := &out.Lanes[i]
		for _, h := range columnHeadings {
			c := newColumn(key, lane.ID, filter, h, columnStep, h.Column == ticket.Done && !doneOpen)
			c.Shown = min(max(shown[c.ID()], columnStep), columnMost)
			if lane.Epic == nil || lane.Epic.count(h.Column) > 0 {
				if err := s.fillColumn(r, p, key, &c); err != nil {
					return out, err
				}
			}
			lane.Columns = append(lane.Columns, c)
		}
	}
	return out, nil
}

func laneFilter(filter ticket.Filter, lane string, column ticket.Column) ticket.Filter {
	filter.Columns = []string{string(column)}
	switch lane {
	case "":
	case noEpicLane:
		filter.NoOpenEpic = true
	default:
		filter.Epic = lane
	}
	return filter
}

func (s *Site) moveToLane(r *http.Request, actor ticket.Actor, id, lane string) error {
	if s.deps.Epics == nil {
		return errEpicsNotConfigured
	}
	if lane == "" {
		return errLane
	}
	if actor.Meta.RequestKey != "" {
		actor.Meta.RequestKey += epicKeySuffix
	}
	if lane == noEpicLane {
		lane = ""
	}
	_, err := s.deps.Epics.SetTicketEpic(r.Context(), actor, id, lane)
	return refusedEpic(err)
}

func refusedAfterLane(id, lane string, err error) error {
	code := contract.CodeOf(err)
	if code == contract.Internal {
		return err
	}
	now := "is now in " + lane
	if lane == noEpicLane {
		now = "now has no epic"
	}
	return errs.New(code, fmt.Sprintf("%s %s, but its place on the board did not change: %s", id, now, err))
}
