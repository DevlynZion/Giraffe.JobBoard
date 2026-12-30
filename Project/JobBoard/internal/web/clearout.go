package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/clearout"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	clearOutPath = boardSettingsPath + "/clear-out"

	ageCookie         = "jb_clearout_age"
	ageCookieLifetime = 365 * 24 * time.Hour

	ageAll     = "all"
	ageCustom  = "custom"
	ageDate    = "date"
	ageDefault = "30d"

	fieldAge     = "age"
	fieldNumber  = "number"
	fieldAgeUnit = "unit"
	fieldDate    = "date"
	fieldTickets = "tickets"
	fieldEpics   = "epics"
)

var (
	agePresets = []settingOption{{"7d", "Older than 7 days"}, {"30d", "Older than 30 days"}, {"90d", "Older than 90 days"}, {"1y", "Older than 1 year"}}
	ageOthers  = []settingOption{{ageCustom, "Older than another age"}, {ageDate, "Before a date"}, {ageAll, "All, whenever they were closed"}}
	ageUnits   = []settingOption{{"d", "days"}, {"w", "weeks"}, {"mo", "months"}, {"y", "years"}}

	errAge         = errs.With(errs.ErrInvalidInput, errs.Details{Field: fieldAge, Reason: "choose one of the ages"})
	errCustomAge   = errs.With(errs.ErrInvalidInput, errs.Details{Field: clearout.FieldOlderThan, Reason: "must be a whole number of 1 or more, with a unit"})
	errNoDate      = errs.With(errs.ErrInvalidInput, errs.Details{Field: clearout.FieldClosedBefore, Reason: "choose a date"})
	errPreviewSums = errs.With(errs.ErrInvalidInput, errs.Details{Field: "expected", Reason: "must be the numbers of the preview"})
)

type clearOutView struct {
	Path   string
	Form   clearOutForm
	Recent []recentClearOut
	Done   string
}

type clearOutForm struct {
	Path     string
	Age      string
	Number   string
	Unit     string
	Date     string
	Problems map[string]string
	Preview  *clearout.Preview
}

type recentClearOut struct {
	clearout.Recent
	Path string
}

var clearOutWrites = []adminWrite{
	{path: clearOutPath, timeout: api.BackupWriteTimeout, do: (*Site).runClearOut},
	{path: clearOutPath + "/{id}/undo", do: (*Site).undoClearOut},
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, clearOutPath+"/preview", s.withSettings(s.previewClearOut))
	})
}

func (clearOutForm) Ages() []settingOption { return slices.Concat(agePresets, ageOthers) }

func (clearOutForm) AgeUnits() []settingOption { return ageUnits }

func (f clearOutForm) Cutoff() string {
	if f.Preview == nil || f.Preview.Cutoff.All() {
		return ""
	}
	return f.Preview.Cutoff.Time().Format(time.RFC3339)
}

func (r recentClearOut) Left() string { return roughly(r.UndoLeft) }

func roughly(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d >= 2*day:
		return strconv.FormatInt(int64(d/day), 10) + " days"
	case d >= 2*time.Hour:
		return strconv.FormatInt(int64(d/time.Hour), 10) + " hours"
	case d >= 2*time.Minute:
		return strconv.FormatInt(int64(d/time.Minute), 10) + " minutes"
	}
	return "a minute"
}

func (f clearOutForm) choice() (clearout.Choice, error) {
	switch f.Age {
	case ageAll:
		return clearout.Choice{All: true}, nil
	case ageDate:
		if f.Date == "" {
			return clearout.Choice{}, errNoDate
		}
		return clearout.Choice{ClosedBefore: f.Date}, nil
	case ageCustom:
		if n, err := strconv.ParseInt(f.Number, 10, 64); err != nil || n < 1 || !hasOption(ageUnits, f.Unit) {
			return clearout.Choice{}, errCustomAge
		}
		return clearout.Choice{OlderThan: f.Number + f.Unit}, nil
	}
	if !hasOption(agePresets, f.Age) {
		return clearout.Choice{}, errAge
	}
	return clearout.Choice{OlderThan: f.Age}, nil
}

func hasOption(options []settingOption, value string) bool {
	return slices.ContainsFunc(options, func(o settingOption) bool { return o.Value == value })
}

func (f clearOutForm) remembered() string {
	switch f.Age {
	case ageCustom:
		return f.Number + f.Unit
	case ageDate:
		return f.Date
	}
	return f.Age
}

func formFromAge(age string) (clearOutForm, bool) {
	form := clearOutForm{Age: age, Unit: "d"}
	if age != ageAll && !hasOption(agePresets, age) {
		if unit := strings.TrimLeftFunc(age, unicode.IsDigit); hasOption(ageUnits, unit) {
			form.Age, form.Number, form.Unit = ageCustom, strings.TrimSuffix(age, unit), unit
		} else {
			form.Age, form.Date = ageDate, age
		}
	}
	choice, err := form.choice()
	if err == nil {
		_, err = choice.Resolve(time.Now())
	}
	return form, err == nil
}

func rememberedForm(r *http.Request) clearOutForm {
	if c, err := r.Cookie(ageCookie); err == nil {
		if form, ok := formFromAge(c.Value); ok {
			return form
		}
	}
	return clearOutForm{Age: ageDefault, Unit: "d"}
}

func rememberAge(w http.ResponseWriter, r *http.Request, age string) {
	http.SetCookie(w, session.PreferenceCookie(ageCookie, age, "/boards", time.Now().Add(ageCookieLifetime), session.SecureFor(r)))
}

func (s *Site) clearOut(r *http.Request, p auth.Principal, boardKey string) (clearOutView, error) {
	found, err := s.deps.Clearouts.Recent(r.Context(), p, boardKey)
	if err != nil {
		return clearOutView{}, err
	}
	path := settingsPathOf(boardKey) + "/clear-out"
	out := clearOutView{Path: path, Form: rememberedForm(r)}
	out.Form.Path = path
	for _, c := range found {
		out.Recent = append(out.Recent, recentClearOut{Recent: c, Path: path + "/" + strconv.FormatInt(c.ID, 10)})
	}
	return out, nil
}

func (s *Site) previewClearOut(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	q, key := r.URL.Query(), r.PathValue("key")
	form := clearOutForm{
		Path:   settingsPathOf(key) + "/clear-out",
		Age:    q.Get(fieldAge),
		Number: strings.TrimSpace(q.Get(fieldNumber)),
		Unit:   q.Get(fieldAgeUnit),
		Date:   strings.TrimSpace(q.Get(fieldDate)),
	}
	preview, err := s.previewOf(r, p, key, form)
	if err != nil {
		form.Problems = fieldProblem(err, fieldAge, clearout.FieldOlderThan, clearout.FieldClosedBefore)
		if form.Problems == nil {
			return err
		}
		return s.fragment(w, "settings", "clear_out_form", form)
	}
	form.Preview = &preview
	rememberAge(w, r, form.remembered())
	return s.fragment(w, "settings", "clear_out_form", form)
}

func (s *Site) previewOf(r *http.Request, p auth.Principal, key string, form clearOutForm) (clearout.Preview, error) {
	choice, err := form.choice()
	if err != nil {
		return clearout.Preview{}, err
	}
	return s.deps.Clearouts.Preview(r.Context(), p, key, choice)
}

func previewed(form url.Values) (clearout.Cutoff, clearout.Counts, error) {
	var counts clearout.Counts
	for name, into := range map[string]*int64{fieldTickets: &counts.Tickets, fieldEpics: &counts.Epics} {
		n, err := strconv.ParseInt(form.Get(name), 10, 64)
		if err != nil || n < 0 {
			return clearout.Cutoff{}, counts, errPreviewSums
		}
		*into = n
	}
	cutoff, err := clearout.Choice{ClosedBefore: form.Get(clearout.FieldClosedBefore), All: form.Get(clearout.FieldAll) != ""}.Resolve(time.Now())
	return cutoff, counts, err
}

func (s *Site) runClearOut(c *adminCall) (adminAnswer, error) {
	cutoff, expected, err := previewed(c.form)
	if err != nil {
		return adminAnswer{}, err
	}
	done, err := s.deps.Clearouts.Run(c.r.Context(), c.actor, c.r.PathValue("key"), cutoff, expected)
	if err != nil {
		return adminAnswer{}, err
	}
	return s.changedClearOuts(c, "Cleared out "+done.Counts.String()+".")
}

func (s *Site) undoClearOut(c *adminCall) (adminAnswer, error) {
	id, err := c.id()
	if err != nil {
		return adminAnswer{}, err
	}
	undone, err := s.deps.Clearouts.UndoOnBoard(c.r.Context(), c.actor, c.r.PathValue("key"), id)
	if err != nil {
		return adminAnswer{}, err
	}
	return s.changedClearOuts(c, "Brought back "+undone.Counts.String()+".")
}

func (s *Site) changedClearOuts(c *adminCall, done string) (adminAnswer, error) {
	out, err := s.clearOut(c.r, c.actor.Principal, c.r.PathValue("key"))
	out.Done = done
	return adminAnswer{target: "#clear-out", name: "clear_out", data: out}, err
}
