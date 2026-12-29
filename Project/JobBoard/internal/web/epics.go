package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const (
	epicsPath     = "/epics/"
	closedColumn  = "closed"
	closedHeading = "Closed"

	epicDialogHost   = "#epic-dialog"
	epicEditAttempts = 3
)

type epicsPage struct {
	Board board.Board
	List  epicList
	Form  epicForm
}

type epicList struct {
	Path     string
	Headings []columnHeading
	Shown    int
	More     bool
	Epics    []epicView
}

type epicPage struct {
	Epic    epicView
	Tickets epicTickets
	Edit    epicForm
	Branch  epicBranchForm
}

type epicTickets struct {
	Path  string
	Shown int
	More  bool
	Rows  []ticket.ListedTicket
}

type epicForm struct {
	Path string
	epicText
	Was     epicText
	Secret  string
	Saved   string
	Clashes []formField
}

type epicText struct {
	Title       string
	Description string
	Colour      string
}

type epicBranchForm struct {
	Path       string
	Branch     string
	BaseBranch string
	Saved      string
}

type epicWarning struct {
	Path string
	Ref  string
	Text string
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, boardsPath+"{key}/epics", s.epicsPage)
		s.handle(r, http.MethodGet, boardsPath+"{key}/epics/list", s.epicListPart)
		s.handle(r, http.MethodPost, boardsPath+"{key}/epics", s.createEpic)
		s.handle(r, http.MethodGet, epicsPath+"{id}", s.epicPage)
		s.handle(r, http.MethodGet, epicsPath+"{id}/overview", s.epicOverview)
		s.handle(r, http.MethodGet, epicsPath+"{id}/tickets", s.epicTicketsPart)
		s.handle(r, http.MethodPost, epicsPath+"{id}/edit", s.editEpic)
		s.handle(r, http.MethodPost, epicsPath+"{id}/branch", s.setEpicBranch)
		s.handle(r, http.MethodPost, epicsPath+"{id}/close", s.closeEpic)
		s.handle(r, http.MethodPost, epicsPath+"{id}/reopen", s.reopenEpic)
	})
}

func showURL(path string, show int) string {
	return path + "?" + url.Values{"show": {strconv.Itoa(show)}}.Encode()
}

func moreURL(path string, shown int) string {
	if shown >= columnMost {
		return ""
	}
	return showURL(path, shown+columnStep)
}

func asked(r *http.Request) int {
	show, err := strconv.Atoi(r.URL.Query().Get("show"))
	if err != nil {
		show = 0
	}
	return min(max(show, columnStep), columnMost)
}

func (l epicList) LiveURL() string { return showURL(l.Path, l.Shown) }

func (l epicList) MoreURL() string { return moreURL(l.Path, l.Shown) }

func (t epicTickets) LiveURL() string { return showURL(t.Path, t.Shown) }

func (t epicTickets) MoreURL() string { return moreURL(t.Path, t.Shown) }

func (t epicTickets) Heading(row ticket.ListedTicket) string {
	if row.Closed {
		return closedHeading
	}
	return columnName(row.Column)
}

func (f epicForm) Colours() []string { return epic.Palette[:] }

func (s *Site) epicsPage(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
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
	list, err := s.epicList(r, p, b.Key, columnStep)
	if err != nil {
		return err
	}
	page := epicsPage{Board: b, List: list, Form: epicForm{Path: boardsPath + b.Key + "/epics"}}
	return s.render(w, r, p, "epics", view{Title: b.Key + " · Epics", Live: updates, Data: page})
}

func (s *Site) epicListPart(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	list, err := s.epicList(r, p, strings.ToUpper(r.PathValue("key")), asked(r))
	if err != nil {
		return err
	}
	return s.fragment(w, "epics", "epic_list", list)
}

func (s *Site) epicList(r *http.Request, p auth.Principal, key string, show int) (epicList, error) {
	list := epicList{Path: boardsPath + url.PathEscape(key) + "/epics/list", Headings: columnHeadings, Shown: show}
	if s.deps.Epics == nil {
		return list, errEpicsNotConfigured
	}
	page := ticket.Page{}
	for len(list.Epics) < show {
		page.Limit = min(show-len(list.Epics), ticket.MaxPageLimit)
		found, err := s.deps.Epics.List(r.Context(), p.AccountID, key, page)
		if err != nil {
			return list, err
		}
		list.Epics = append(list.Epics, epicViews(found.Epics)...)
		page.Cursor = found.NextCursor
		if list.More = page.Cursor != ""; !list.More {
			break
		}
	}
	return list, nil
}

func (s *Site) showEpic(r *http.Request, p auth.Principal) (epicView, error) {
	if s.deps.Epics == nil {
		return epicView{}, errEpicsNotConfigured
	}
	e, err := s.deps.Epics.Show(r.Context(), p.AccountID, r.PathValue("id"))
	return epicView{Summary: e.Summary, Description: e.Description}, err
}

func (s *Site) epicPage(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	key, _, err := ticket.ParseEpicRef(r.PathValue("id"))
	if err != nil {
		return err
	}
	updates, err := s.liveBoard(r.Context(), p, key, events.Selector{})
	if err != nil {
		return err
	}
	e, err := s.showEpic(r, p)
	if err != nil {
		return err
	}
	tickets, err := s.epicTickets(r, p, e.BoardKey, e.Ref, columnStep)
	if err != nil {
		return err
	}
	page := epicPage{Epic: e, Tickets: tickets, Edit: editForm(e), Branch: branchForm(e)}
	return s.render(w, r, p, "epic", view{Title: e.Ref + " · " + e.Title, Live: updates, Data: page})
}

func (s *Site) epicOverview(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	e, err := s.showEpic(r, p)
	if err != nil {
		return err
	}
	return s.fragment(w, "epic", "epic_overview", e)
}

func (s *Site) epicTicketsPart(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	key, number, err := ticket.ParseEpicRef(r.PathValue("id"))
	if err != nil {
		return err
	}
	tickets, err := s.epicTickets(r, p, key, ticket.EpicRef(key, number), asked(r))
	if err != nil {
		return err
	}
	return s.fragment(w, "epic", "epic_tickets", tickets)
}

func (s *Site) epicTickets(r *http.Request, p auth.Principal, key, ref string, show int) (epicTickets, error) {
	out := epicTickets{Path: epicsPath + ref + "/tickets", Shown: show}
	filter := ticket.Filter{Epic: ref, Columns: []string{closedColumn}}
	for _, h := range columnHeadings {
		filter.Columns = append(filter.Columns, string(h.Column))
	}
	var err error
	out.Rows, out.More, err = s.ticketsUpTo(r, p, key, filter, show)
	return out, err
}

func editForm(e epicView) epicForm {
	text := savedText(e)
	return epicForm{Path: e.Path() + "/edit", epicText: text, Was: text.marks()}
}

func savedText(e epicView) epicText {
	return epicText{Title: e.Title, Description: unixLines(e.Description), Colour: e.Colour}
}

func (t epicText) marks() epicText {
	return epicText{Title: textMark(t.Title), Description: textMark(t.Description), Colour: textMark(t.Colour)}
}

func branchForm(e epicView) epicBranchForm {
	return epicBranchForm{Path: e.Path() + "/branch", Branch: e.Branch, BaseBranch: e.BaseBranch}
}

func (s *Site) epicWrite(r *http.Request, p auth.Principal) (ticket.Actor, error) {
	if s.deps.Epics == nil {
		return ticket.Actor{}, errEpicsNotConfigured
	}
	return webActor(r, p)
}

func submittedText(r *http.Request, prefix string) epicText {
	return epicText{
		Title:       strings.TrimSpace(r.PostForm.Get(prefix + epic.FieldTitle)),
		Description: unixLines(r.PostForm.Get(prefix + epic.FieldDescription)),
		Colour:      r.PostForm.Get(prefix + epic.FieldColour),
	}
}

func saveAnyway(r *http.Request) bool {
	return r.PostForm.Get(fieldConfirm) != ""
}

func (s *Site) createEpic(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	actor, err := s.epicWrite(r, p)
	if err != nil {
		return err
	}
	form := epicForm{Path: r.URL.Path, epicText: submittedText(r, "")}
	e, err := s.deps.Epics.Create(r.Context(), actor, r.PathValue("key"), epic.Fields{
		Title: form.Title, Description: form.Description, Colour: form.Colour, ConfirmPossibleSecret: saveAnyway(r),
	})
	if contract.CodeOf(err) == contract.PossibleSecret {
		d, _ := errs.DetailsOf(err)
		form.Secret = d.Reason
		return s.fragment(w, "epics", "epic_create", form)
	}
	if err != nil {
		return err
	}
	return s.fragment(w, "epics", "epic_create", epicForm{Path: form.Path, Saved: "Created " + e.Ref + "."})
}

func (s *Site) editEpic(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	actor, err := s.epicWrite(r, p)
	if err != nil {
		return err
	}
	form := epicForm{Path: r.URL.Path, epicText: submittedText(r, ""), Was: submittedText(r, fieldBefore)}
	for range epicEditAttempts {
		var current epicView
		if current, err = s.showEpic(r, p); err != nil {
			return err
		}
		patch, clashes := form.compare(savedText(current))
		if len(clashes) > 0 {
			return s.fragment(w, "epic", "epic_edit", form.clashing(savedText(current), clashes))
		}
		if patch == (epic.Patch{}) {
			form = editForm(current)
			form.Saved = "Nothing to save."
			return s.fragment(w, "epic", "epic_edit", form)
		}
		patch.ConfirmPossibleSecret = saveAnyway(r)
		_, err = s.deps.Epics.Edit(r.Context(), actor, current.Ref, patch, current.Revision)
		if d, _ := errs.DetailsOf(err); contract.CodeOf(err) != contract.Conflict || d.Field != fieldRevision {
			break
		}
	}
	if contract.CodeOf(err) == contract.PossibleSecret {
		d, _ := errs.DetailsOf(err)
		form.Secret = d.Reason
		return s.fragment(w, "epic", "epic_edit", form)
	}
	if err != nil {
		return err
	}
	saved, err := s.showEpic(r, p)
	if err != nil {
		return err
	}
	form = editForm(saved)
	form.Saved = "Saved."
	return s.fragment(w, "epic", "epic_edit", form)
}

func (f epicForm) compare(saved epicText) (patch epic.Patch, clashes []formField) {
	check := func(name, mine, was, now string, out **string) {
		if textMark(mine) == was {
			return
		}
		*out = &mine
		if textMark(now) != was && now != mine {
			clashes = append(clashes, formField{Name: name, Value: now})
		}
	}
	check("Title", f.Title, f.Was.Title, saved.Title, &patch.Title)
	check("Description", f.Description, f.Was.Description, saved.Description, &patch.Description)
	check("Colour", f.Colour, f.Was.Colour, saved.Colour, &patch.Colour)
	return patch, clashes
}

func (f epicForm) clashing(saved epicText, clashes []formField) epicForm {
	keep := func(mine *string, was, now string) {
		if textMark(*mine) == was {
			*mine = now
		}
	}
	keep(&f.Title, f.Was.Title, saved.Title)
	keep(&f.Description, f.Was.Description, saved.Description)
	keep(&f.Colour, f.Was.Colour, saved.Colour)
	f.Was, f.Clashes = saved.marks(), clashes
	return f
}

func (s *Site) setEpicBranch(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	actor, err := s.epicWrite(r, p)
	if err != nil {
		return err
	}
	var branch, base *string
	if name := strings.TrimSpace(r.PostForm.Get(epic.FieldBranch)); name != "" {
		branch = &name
		if name := strings.TrimSpace(r.PostForm.Get(epic.FieldBaseBranch)); name != "" {
			base = &name
		}
	}
	if _, err := s.deps.Epics.SetBranch(r.Context(), actor, r.PathValue("id"), branch, base); err != nil {
		return refusedEpic(err)
	}
	saved, err := s.showEpic(r, p)
	if err != nil {
		return err
	}
	form := branchForm(saved)
	form.Saved = "Saved."
	return s.fragment(w, "epic", "epic_branch", form)
}

func (s *Site) closeEpic(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	actor, err := s.epicWrite(r, p)
	if err != nil {
		return err
	}
	e, err := s.deps.Epics.Close(r.Context(), actor, r.PathValue("id"), saveAnyway(r))
	if d, _ := errs.DetailsOf(err); contract.CodeOf(err) == contract.Conflict && d.Field == epic.FieldConfirmOpenTickets {
		w.Header().Set(headerHTMXRetarget, epicDialogHost)
		return s.fragment(w, "epics", "epic_close", epicWarning{Path: r.URL.Path, Ref: strings.ToUpper(r.PathValue("id")), Text: d.Reason})
	}
	if err != nil {
		return refusedEpic(err)
	}
	return s.fragment(w, "epics", "epic_answer", "Closed "+e.Ref+".")
}

func refusedEpic(err error) error {
	d, _ := errs.DetailsOf(err)
	if code := contract.CodeOf(err); code == contract.Conflict && d.Reason != "" {
		return errs.New(code, d.Reason+".")
	}
	return err
}

func (s *Site) reopenEpic(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	actor, err := s.epicWrite(r, p)
	if err != nil {
		return err
	}
	e, err := s.deps.Epics.Reopen(r.Context(), actor, r.PathValue("id"))
	if err != nil {
		return refusedEpic(err)
	}
	return s.fragment(w, "epics", "epic_answer", "Reopened "+e.Ref+". Its tickets stay closed.")
}
