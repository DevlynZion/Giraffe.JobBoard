package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	boardsPath  = "/boards/"
	ticketsPath = "/tickets/"

	columnStep = 50
	columnMost = 1000

	headerHTMXTrigger = "HX-Trigger"
	eventCreated      = "jobboard:created"
	placeKeySuffix    = "/place"
)

var (
	errTicketsNotConfigured = errors.New("web: the ticket service is not configured")
	errClaimsNotConfigured  = errors.New("web: the claim service is not configured")
	errNoColumn             = errs.With(errs.ErrNotFound, errs.Details{Field: ticket.FieldColumn, Reason: "no such column"})
	errForm                 = errs.With(errs.ErrInvalidInput, errs.Details{Reason: "the form could not be read"})
	errPlace                = errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldPosition, Reason: "must be top or bottom"})
)

type columnHeading struct {
	Column  ticket.Column
	Heading string
}

var columnHeadings = []columnHeading{
	{ticket.Backlog, "Backlog"},
	{ticket.Ready, "Ready"},
	{ticket.InProgress, "In Progress"},
	{ticket.Review, "Review"},
	{ticket.Done, "Done"},
}

type boardPage struct {
	Board    board.Board
	Headings []columnHeading
	Columns  []boardColumn
	Create   quickCreate
	Lanes    *boardLanes
}

type boardColumn struct {
	columnHeading
	Path        string
	Lane        string
	Collapsible bool
	Collapsed   bool
	Shown       int
	More        bool
	Cards       []ticket.ListedTicket
}

type quickCreate struct {
	BoardKey string
	Title    string
	Priority string
	Secret   string
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, boardsPath+"{key}", s.boardPage)
		s.handle(r, http.MethodGet, boardsPath+"{key}/columns/{column}", s.boardColumn)
		s.handle(r, http.MethodGet, boardsPath+"{key}/cards", s.boardCards)
		s.handle(r, http.MethodPost, boardsPath+"{key}/tickets", s.createTicket)
		s.handle(r, http.MethodPost, ticketsPath+"{id}/move", s.moveTicket)
	})
}

func (c boardColumn) LiveURL() string {
	if c.Collapsed {
		return c.url(0)
	}
	return c.url(c.Shown)
}

func (c boardColumn) OpenURL() string {
	return c.url(columnStep)
}

func (c boardColumn) MoreURL() string {
	if c.Shown >= columnMost {
		return ""
	}
	return c.url(c.Shown + columnStep)
}

func (c boardColumn) url(show int) string {
	query := url.Values{}
	if c.Lane != "" {
		query.Set("lane", c.Lane)
	}
	if show > 0 {
		query.Set("show", strconv.Itoa(show))
	}
	if len(query) == 0 {
		return c.Path
	}
	return c.Path + "?" + query.Encode()
}

func (c boardColumn) ID() string {
	if c.Lane == "" {
		return string(c.Column)
	}
	return c.Lane + "-" + string(c.Column)
}

func (c boardColumn) LabelledBy() string {
	if c.Lane == "" {
		return "heading-" + string(c.Column)
	}
	return "lane-title-" + c.Lane + " heading-" + string(c.Column)
}

func (c boardColumn) Count() string {
	switch n := len(c.Cards); {
	case c.More:
		return fmt.Sprintf("%d+ tickets", n)
	case n == 0:
		return "No tickets"
	case n == 1:
		return "1 ticket"
	default:
		return fmt.Sprintf("%d tickets", n)
	}
}

func (s *Site) boardPage(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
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
	page := boardPage{Board: b, Headings: columnHeadings, Create: quickCreate{BoardKey: b.Key}}
	if r.URL.Query().Get("group") == groupByEpic {
		lanes, err := s.lanes(r, p, b.Key, false, nil)
		if err != nil {
			return err
		}
		page.Lanes = &lanes
		return s.render(w, r, p, "board", view{Title: b.Key + " · " + b.Name, Live: updates, Data: page})
	}
	for _, h := range columnHeadings {
		c := newColumn(b.Key, "", h, columnStep, h.Column == ticket.Done)
		if err := s.fillColumn(r, p, b.Key, &c); err != nil {
			return err
		}
		page.Columns = append(page.Columns, c)
	}
	return s.render(w, r, p, "board", view{Title: b.Key + " · " + b.Name, Live: updates, Data: page})
}

func (s *Site) boardColumn(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	i := slices.IndexFunc(columnHeadings, func(h columnHeading) bool { return string(h.Column) == r.PathValue("column") })
	if i < 0 {
		return errNoColumn
	}
	show, err := strconv.Atoi(r.URL.Query().Get("show"))
	asked := err == nil
	show = min(max(show, columnStep), columnMost)
	key, lane := strings.ToUpper(r.PathValue("key")), r.URL.Query().Get("lane")
	c := newColumn(key, lane, columnHeadings[i], show, columnHeadings[i].Column == ticket.Done && !asked)
	if err := s.fillColumn(r, p, key, &c); err != nil {
		return err
	}
	return s.fragment(w, "board", "board_column", c)
}

func newColumn(key, lane string, h columnHeading, show int, collapsed bool) boardColumn {
	return boardColumn{
		columnHeading: h,
		Path:          boardsPath + url.PathEscape(key) + "/columns/" + string(h.Column),
		Lane:          lane,
		Collapsible:   h.Column == ticket.Done && lane == "",
		Collapsed:     collapsed,
		Shown:         show,
	}
}

func (s *Site) fillColumn(r *http.Request, p auth.Principal, key string, c *boardColumn) error {
	if c.Collapsed {
		return nil
	}
	var err error
	c.Cards, c.More, err = s.ticketsUpTo(r, p, key, laneFilter(c.Lane, c.Column), c.Shown)
	return err
}

func (s *Site) ticketsUpTo(r *http.Request, p auth.Principal, key string, filter ticket.Filter, show int) (out []ticket.ListedTicket, more bool, err error) {
	if s.deps.Tickets == nil {
		return nil, false, errTicketsNotConfigured
	}
	page := ticket.Page{}
	for len(out) < show {
		page.Limit = min(show-len(out), ticket.MaxPageLimit)
		found, err := s.deps.Tickets.List(r.Context(), p.AccountID, key, filter, page)
		if err != nil {
			return nil, false, err
		}
		out = append(out, found.Tickets...)
		page.Cursor = found.NextCursor
		if more = page.Cursor != ""; !more {
			break
		}
	}
	return out, more, nil
}

func (s *Site) boardCards(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	key := strings.ToUpper(r.PathValue("key"))
	var numbers []int64
	for _, id := range r.URL.Query()["id"] {
		on, number, err := ticket.ParseRef(id)
		if err != nil {
			return err
		}
		if on == key {
			numbers = append(numbers, number)
		}
	}
	return s.cards(w, r, p, key, numbers)
}

func (s *Site) cards(w http.ResponseWriter, r *http.Request, p auth.Principal, key string, numbers []int64) error {
	if s.deps.Tickets == nil {
		return errTicketsNotConfigured
	}
	found, err := s.deps.Tickets.ListOpen(r.Context(), p.AccountID, key, numbers)
	if err != nil {
		return err
	}
	return s.fragment(w, "board", "board_cards", found)
}

func (s *Site) moveTicket(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.Tickets == nil {
		return errTicketsNotConfigured
	}
	if s.deps.Claims == nil {
		return errClaimsNotConfigured
	}
	id := r.PathValue("id")
	key, number, err := ticket.ParseRef(id)
	if err != nil {
		return err
	}
	actor, err := webActor(r, p)
	if err != nil {
		return err
	}
	at, err := formPosition(r.PostForm)
	if err != nil {
		return err
	}
	to := r.PostForm.Get(ticket.FieldTo)
	lane, laneAsked := r.PostForm.Get(ticket.FieldEpic), r.PostForm.Has(ticket.FieldEpic)
	if laneAsked {
		if err := s.moveToLane(r, actor, id, lane); err != nil {
			return err
		}
	}
	if !laneAsked || to != "" {
		if err := s.move(r, actor, key, number, to, at); err != nil {
			err = refusedMove(err, time.Now())
			if laneAsked {
				err = refusedAfterLane(ticket.Ref(key, number), lane, err)
			}
			return err
		}
	}
	return s.cards(w, r, p, key, []int64{number})
}

func (s *Site) move(r *http.Request, actor ticket.Actor, key string, number int64, to string, at *ticket.Position) error {
	ctx, id := r.Context(), ticket.Ref(key, number)
	claimed := false
	if ticket.Column(to) == ticket.InProgress {
		found, err := s.deps.Tickets.ListOpen(ctx, actor.Principal.AccountID, key, []int64{number})
		if err != nil {
			return err
		}
		if len(found) != 1 || found[0].Column != ticket.InProgress {
			if _, err := s.deps.Claims.Claim(ctx, actor, id, claim.Options{}); err != nil || at == nil {
				return err
			}
			claimed = true
		}
		if actor.Meta.RequestKey != "" {
			actor.Meta.RequestKey += placeKeySuffix
		}
	}
	_, err := s.deps.Tickets.Move(ctx, actor, id, to, at)
	if claimed && contract.CodeOf(err) != contract.Internal {
		return nil
	}
	return err
}

func webActor(r *http.Request, p auth.Principal) (ticket.Actor, error) {
	if err := r.ParseForm(); err != nil {
		return ticket.Actor{}, errForm
	}
	return ticket.Actor{Principal: p, Meta: write.Meta{
		Interface:   write.InterfaceWeb,
		SessionID:   p.SessionID,
		RequestKey:  api.IdempotencyKey(r),
		RequestHash: write.RequestHash(r.Method, r.URL.Path, []byte(r.PostForm.Encode())),
	}}, nil
}

func formPosition(form url.Values) (*ticket.Position, error) {
	at := ticket.Position{Before: form.Get("before"), After: form.Get("after")}
	switch form.Get("place") {
	case "":
	case "top":
		at.Top = true
	case "bottom":
		at.Bottom = true
	default:
		return nil, errPlace
	}
	if at == (ticket.Position{}) {
		return nil, nil
	}
	return &at, nil
}

func refusedMove(err error, now time.Time) error {
	d, ok := errs.DetailsOf(err)
	if !ok {
		return err
	}
	switch code := contract.CodeOf(err); {
	case code == contract.AlreadyClaimed && d.Holder != "":
		return errs.New(code, fmt.Sprintf("Claimed by %s %s.", d.Holder, ago(now.Sub(d.Since))))
	case code == contract.Blocked && d.Reason != "":
		return errs.New(code, fmt.Sprintf("Blocked: %s.", d.Reason))
	}
	return err
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func (s *Site) createTicket(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.Tickets == nil {
		return errTicketsNotConfigured
	}
	actor, err := webActor(r, p)
	if err != nil {
		return err
	}
	key := strings.ToUpper(r.PathValue("key"))
	fields := ticket.Fields{
		Title:                 r.PostForm.Get(ticket.FieldTitle),
		Priority:              r.PostForm.Get(ticket.FieldPriority),
		ConfirmPossibleSecret: r.PostForm.Get("confirm") != "",
	}
	t, err := s.deps.Tickets.Create(r.Context(), actor, key, fields)
	if d, _ := errs.DetailsOf(err); contract.CodeOf(err) == contract.PossibleSecret {
		return s.fragment(w, "board", "quick_create", quickCreate{BoardKey: key, Title: fields.Title, Priority: fields.Priority, Secret: d.Reason})
	}
	if err != nil {
		return err
	}
	created, err := json.Marshal(map[string]map[string]string{eventCreated: {"id": t.Ref}})
	if err != nil {
		return fmt.Errorf("web: encode the created ticket: %w", err)
	}
	w.Header().Set(headerHTMXTrigger, string(created))
	return s.fragment(w, "board", "quick_create", quickCreate{BoardKey: key})
}
