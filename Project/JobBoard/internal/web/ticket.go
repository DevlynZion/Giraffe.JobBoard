package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const (
	partTitle        = "title"
	partStatus       = "status"
	partDescription  = "description"
	partDetails      = "details"
	partLabels       = "labels"
	partSubtasks     = "subtasks"
	partLinks        = "links"
	partDependencies = "dependencies"
	partComments     = "comments"
	partHistory      = "history"

	commentStep = ticket.MaxPageLimit
	historyStep = ticket.DefaultPageLimit
)

var ticketParts = []string{partTitle, partStatus, partDescription, partDetails, partLabels, partSubtasks, partLinks, partDependencies, partComments, partHistory}

var (
	errEpicsNotConfigured     = errors.New("web: the epic service is not configured")
	errReviewsNotConfigured   = errors.New("web: the review service is not configured")
	errCatalogueNotConfigured = errors.New("web: the AI catalogue is not configured")
	errNoPart                 = errs.With(errs.ErrNotFound, errs.Details{Reason: "a ticket has no such part"})
	errNoDialog               = errs.With(errs.ErrNotFound, errs.Details{Reason: "a ticket has no such dialog"})
	errNoItem                 = errs.With(errs.ErrNotFound, errs.Details{Reason: "the ticket no longer has this item"})
)

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, ticketsPath+"{id}", s.ticketPage)
		s.handle(r, http.MethodGet, ticketsPath+"{id}/parts/{part}", s.ticketPart)
		s.handle(r, http.MethodGet, ticketsPath+"{id}/dialogs/{dialog}", s.ticketDialog)
		for _, tw := range ticketWrites {
			s.handle(r, http.MethodPost, ticketsPath+"{id}/"+tw.path, s.writeTicket(tw))
		}
	})
}

type ticketView struct {
	ticket.Ticket
	Me      string
	Editing bool
	Focus   bool
	Written bool
	Choices detailChoices
	Talk    ticketComments
	Log     ticketHistory
}

type ticketComments struct {
	Rows  []ticket.Comment
	Shown int
	More  bool
}

type ticketHistory struct {
	Rows  []historyRow
	Shown int
	More  bool
}

type partRequest struct {
	part    string
	editing bool
	written bool
	focus   bool
	show    int
	through int64
}

func (v ticketView) Path() string {
	return ticketsPath + v.Ref
}

func (v ticketView) Claimed() bool {
	return !v.Closed && v.Claim != nil && v.Claim.Kind == claim.KindClaim
}

func (v ticketView) CanClaim() bool {
	return !v.Closed && !v.Claimed() && !v.Blocked() && slices.Contains([]ticket.Column{ticket.Backlog, ticket.Ready, ticket.Review}, v.Column)
}

func (v ticketView) CanTakeOver() bool {
	return v.Claimed() && v.Column == ticket.InProgress && v.Claim.HolderKind == string(auth.KindAgent)
}

func (v ticketView) CanHandOver() bool {
	return v.Claimed() && v.Column == ticket.InProgress
}

func (v ticketView) CanReview() bool {
	held := v.Claim != nil && v.Claim.Holder == v.Me
	return !v.Closed && v.Column == ticket.Review && v.Author != v.Me && !held
}

func (v ticketView) Unfinished() []ticket.Related {
	var out []ticket.Related
	for _, b := range v.BlockedBy {
		if !b.Finished {
			out = append(out, b)
		}
	}
	return out
}

func (v ticketView) RelatedRefs() string {
	var refs []string
	for _, related := range [][]ticket.Related{v.BlockedBy, v.Blocks} {
		for _, r := range related {
			refs = append(refs, r.Ref)
		}
	}
	return strings.Join(refs, " ")
}

func (v ticketView) SubtaskBefore(i int) int64 {
	if i == 0 {
		return 0
	}
	return v.Subtasks.Items[i-1].ID
}

func (v ticketView) SubtaskAfter(i int) int64 {
	if i+1 >= len(v.Subtasks.Items) {
		return 0
	}
	return v.Subtasks.Items[i+1].ID
}

func (v ticketView) LinkURL(owner, repo string, number int64) string {
	return fmt.Sprintf("https://github.com/%s/%s/pull/%d", url.PathEscape(owner), url.PathEscape(repo), number)
}

func (v ticketView) CanEditComment(c ticket.Comment) bool {
	return c.Author == v.Me
}

func (c ticketComments) Next() int {
	return c.Shown + commentStep
}

func (h ticketHistory) Next() int {
	return h.Shown + historyStep
}

func columnName(c ticket.Column) string {
	i := slices.IndexFunc(columnHeadings, func(h columnHeading) bool { return h.Column == c })
	if i < 0 {
		return string(c)
	}
	return columnHeadings[i].Heading
}

func (s *Site) ticketServices() error {
	switch {
	case s.deps.Tickets == nil:
		return errTicketsNotConfigured
	case s.deps.Claims == nil:
		return errClaimsNotConfigured
	case s.deps.Epics == nil:
		return errEpicsNotConfigured
	case s.deps.Reviews == nil:
		return errReviewsNotConfigured
	case s.deps.Catalogue == nil:
		return errCatalogueNotConfigured
	}
	return nil
}

func (s *Site) ticketPage(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if err := s.ticketServices(); err != nil {
		return err
	}
	key, number, err := ticket.ParseRef(r.PathValue("id"))
	if err != nil {
		return err
	}
	updates, err := s.liveBoard(r.Context(), p, key, events.Selector{})
	if err != nil {
		return err
	}
	v, err := s.ticketView(r.Context(), p, ticket.Ref(key, number))
	if err != nil {
		return err
	}
	for _, part := range ticketParts {
		if err := s.loadPart(r.Context(), p, &v, partRequest{part: part}); err != nil {
			return err
		}
	}
	return s.render(w, r, p, "ticket", view{Title: v.Ref + " · " + v.Title, Live: updates, Data: v})
}

func (s *Site) ticketPart(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if err := s.ticketServices(); err != nil {
		return err
	}
	part, query := r.PathValue("part"), r.URL.Query()
	if !slices.Contains(ticketParts, part) {
		return errNoPart
	}
	show, err := strconv.Atoi(query.Get("show"))
	if err != nil {
		show = 0
	}
	through, err := strconv.ParseInt(query.Get("through"), 10, 64)
	if err != nil {
		through = 0
	}
	return s.answerPart(w, r, p, r.PathValue("id"), partRequest{part: part, editing: query.Has("edit"), focus: query.Has("focus"), show: show, through: through})
}

func (s *Site) answerPart(w http.ResponseWriter, r *http.Request, p auth.Principal, id string, req partRequest) error {
	v, err := s.ticketView(r.Context(), p, id)
	if err != nil {
		return err
	}
	if err := s.loadPart(r.Context(), p, &v, req); err != nil {
		return err
	}
	return s.fragment(w, "ticket", "ticket_"+req.part, v)
}

func (s *Site) ticketView(ctx context.Context, p auth.Principal, id string) (ticketView, error) {
	t, err := s.deps.Tickets.Show(ctx, p.AccountID, id)
	return ticketView{Ticket: t, Me: p.Name}, err
}

func (s *Site) loadPart(ctx context.Context, p auth.Principal, v *ticketView, req partRequest) error {
	v.Editing, v.Focus, v.Written = req.editing, req.focus || req.written, req.written
	var err error
	switch {
	case req.part == partComments:
		v.Talk, err = s.ticketComments(ctx, p, v.Ref, max(req.show, commentStep), req.through)
	case req.part == partHistory:
		v.Log, err = s.ticketHistory(ctx, p, v.Ref, max(req.show, historyStep))
	case req.part == partDetails && req.editing:
		v.Choices, err = s.detailChoices(ctx, p, v.Ticket)
	}
	return err
}

func (s *Site) ticketComments(ctx context.Context, p auth.Principal, ref string, show int, through int64) (ticketComments, error) {
	out := ticketComments{Shown: show}
	page := ticket.Page{Limit: ticket.MaxPageLimit}
	reached := through == 0
	for {
		found, err := s.deps.Tickets.ListComments(ctx, p.AccountID, ref, page)
		if err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, found.Comments...)
		out.Shown = max(out.Shown, len(out.Rows))
		reached = reached || slices.ContainsFunc(found.Comments, func(c ticket.Comment) bool { return c.ID == through })
		page.Cursor = found.NextCursor
		if out.More = page.Cursor != ""; !out.More || reached && len(out.Rows) >= show {
			return out, nil
		}
	}
}

func (s *Site) findComment(ctx context.Context, p auth.Principal, ref string, id int64) (ticket.Comment, error) {
	talk, err := s.ticketComments(ctx, p, ref, 0, id)
	if err != nil {
		return ticket.Comment{}, err
	}
	for _, c := range talk.Rows {
		if c.ID == id {
			return c, nil
		}
	}
	return ticket.Comment{}, errNoItem
}

func (s *Site) ticketHistory(ctx context.Context, p auth.Principal, ref string, show int) (ticketHistory, error) {
	out := ticketHistory{Shown: show}
	page := ticket.Page{}
	for len(out.Rows) < show {
		page.Limit = min(show-len(out.Rows), ticket.MaxPageLimit)
		found, err := s.deps.Tickets.History(ctx, p.AccountID, ref, page)
		if err != nil {
			return out, err
		}
		for _, e := range found.Entries {
			out.Rows = append(out.Rows, historyRowOf(e))
		}
		page.Cursor = found.NextCursor
		if out.More = page.Cursor != ""; !out.More {
			break
		}
	}
	return out, nil
}
