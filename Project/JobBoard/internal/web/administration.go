package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
)

const fieldStepUp = "step_up"

var errNoRow = errs.With(errs.ErrNotFound, errs.Details{Reason: "no such entry"})

type adminWrite struct {
	path    string
	timeout time.Duration
	do      func(s *Site, c *adminCall) (adminAnswer, error)
	refused func(s *Site, c *adminCall, refusal error) (adminAnswer, error)
}

type adminCall struct {
	r     *http.Request
	actor stepup.Actor
	form  url.Values
}

type adminAnswer struct {
	target   string
	name     string
	data     any
	redirect string
}

type stepUpDialog struct {
	ID          string
	Host        string
	Path        string
	Action      string
	Description string
	Params      string
	Refused     string
	Fields      []formField
}

func (s *Site) administer(page, dialogHost string, aw adminWrite) pageHandler {
	return func(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
		actor, err := webActor(r, p)
		if err != nil {
			return err
		}
		c := &adminCall{r: r, form: r.PostForm, actor: stepup.Actor{
			Principal: p,
			Meta:      actor.Meta,
			StepUpID:  strings.TrimSpace(r.PostForm.Get(fieldStepUp)),
			SourceIP:  api.ClientOf(r).SourceIP,
		}}
		out, err := aw.do(s, c)
		refused := ""
		if contract.CodeOf(err) == contract.StepUpRequired && c.actor.StepUpID != "" {
			d, _ := errs.DetailsOf(err)
			refused = "Not done: " + d.Reason + ". Confirm it again."
			c.actor.StepUpID = ""
			out, err = aw.do(s, c)
		}
		if contract.CodeOf(err) == contract.StepUpRequired {
			out, err = s.askStepUp(c, dialogHost, err, refused)
		}
		if err != nil && aw.refused != nil {
			out, err = aw.refused(s, c, err)
		}
		if err != nil {
			return refusedAdministration(err)
		}
		if out.redirect != "" {
			w.Header().Set(headerHTMXRedirect, out.redirect)
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		w.Header().Set(headerHTMXRetarget, out.target)
		w.Header().Set(headerHTMXReswap, "outerHTML")
		if out.target == dialogHost {
			w.Header().Set(headerHTMXReswap, "innerHTML")
		}
		return s.fragment(w, page, out.name, out.data)
	}
}

func (s *Site) askStepUp(c *adminCall, dialogHost string, demand error, refused string) (adminAnswer, error) {
	d, _ := errs.DetailsOf(demand)
	request, err := s.deps.StepUps.Get(c.r.Context(), c.actor.Principal.AccountID, d.StepUpID)
	if err != nil {
		return adminAnswer{}, err
	}
	params, err := readableJSON(request.Params)
	if err != nil {
		return adminAnswer{}, err
	}
	return adminAnswer{target: dialogHost, name: "step_up_dialog", data: stepUpDialog{
		ID:          request.ID,
		Host:        dialogHost,
		Path:        c.r.URL.EscapedPath(),
		Action:      request.Action,
		Description: sanitize.Terminal(request.Description),
		Params:      params,
		Refused:     refused,
		Fields:      append(c.fields(), formField{Name: fieldStepUp, Value: request.ID}),
	}}, nil
}

func (c *adminCall) fields() []formField {
	var out []formField
	for name, values := range c.form {
		for _, value := range values {
			if name != fieldStepUp {
				out = append(out, formField{Name: name, Value: value})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b formField) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func refusedAdministration(err error) error {
	d, ok := errs.DetailsOf(err)
	if !ok || d.Reason == "" || d.RetryAfter > 0 {
		return err
	}
	text := d.Reason
	if code := contract.CodeOf(err); d.Field != "" && (code == contract.InvalidInput || code == contract.TooLarge) {
		text = strings.ReplaceAll(d.Field, "_", " ") + ": " + text
	}
	return errs.New(contract.CodeOf(err), sentence(text))
}

func sentence(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(first)) + text[size:] + "."
}

func fieldProblem(err error, fields ...string) map[string]string {
	d, ok := errs.DetailsOf(err)
	if !ok || d.Reason == "" || !slices.Contains(fields, d.Field) {
		return nil
	}
	switch contract.CodeOf(err) {
	case contract.InvalidInput, contract.TooLarge, contract.Conflict:
		return map[string]string{d.Field: sentence(d.Reason)}
	}
	return nil
}

func (c *adminCall) id() (int64, error) {
	id, err := strconv.ParseInt(c.r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errNoRow
	}
	return id, nil
}

func (c *adminCall) number(name string, most int64, refusal error) (*int64, error) {
	raw := strings.TrimSpace(c.form.Get(name))
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 || most > 0 && n > most {
		return nil, refusal
	}
	return &n, nil
}
