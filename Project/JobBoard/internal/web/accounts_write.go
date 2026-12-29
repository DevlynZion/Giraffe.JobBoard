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
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/enroll"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	accountsDialogHost = "#accounts-dialog"
	fieldStepUp        = "step_up"
	fieldAccountIDs    = "account_ids"

	maxCredentialDays = settings.MaxDuration / (24 * 60 * 60 * 1000)
)

var (
	errNoRow       = errs.With(errs.ErrNotFound, errs.Details{Reason: "no such entry"})
	errDays        = errs.With(errs.ErrInvalidInput, errs.Details{Field: "days", Reason: "must be a whole number from 1 to " + strconv.FormatInt(maxCredentialDays, 10)})
	errUses        = errs.With(errs.ErrInvalidInput, errs.Details{Field: "agents", Reason: "must be a whole number of 1 or more"})
	errLastDay     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "last_day", Reason: "must be a date, such as 2027-01-31"})
	errPreviewList = errs.With(errs.ErrInvalidInput, errs.Details{Field: "accounts", Reason: "must be the accounts of the preview"})
)

type accountWrite struct {
	path string
	do   func(s *Site, c *accountCall) (accountAnswer, error)
}

type accountCall struct {
	r     *http.Request
	actor stepup.Actor
	form  url.Values
}

type accountAnswer struct {
	target string
	name   string
	data   any
}

type stepUpDialog struct {
	ID          string
	Path        string
	Action      string
	Description string
	Params      string
	Refused     string
	Fields      []formField
}

var accountWrites = []accountWrite{
	{path: "/names/{name}/disable", do: (*Site).disableAccount},
	{path: "/names/{name}/enable", do: (*Site).enableAccount},
	{path: "/names/{name}/tokens", do: (*Site).listTokensOf},
	{path: "/names/{name}/tokens/{id}/revoke", do: (*Site).revokeTokenOf},
	{path: "/tokens", do: (*Site).createToken},
	{path: "/tokens/{id}/revoke", do: (*Site).revokeOwnToken},
	{path: "/invitations", do: (*Site).inviteHuman},
	{path: "/invitations/{id}/revoke", do: (*Site).revokeInvitation},
	{path: "/boards/{key}/credentials", do: (*Site).createCredential},
	{path: "/boards/{key}/credentials/{id}/revoke", do: (*Site).revokeCredential},
	{path: "/boards/{key}/agents/{name}/grant", do: (*Site).grantTriage},
	{path: "/boards/{key}/agents/{name}/revoke", do: (*Site).revokeTriage},
	{path: "/clean-up", do: (*Site).cleanUpAgents},
}

func (s *Site) writeAccounts(aw accountWrite) pageHandler {
	return func(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
		actor, err := webActor(r, p)
		if err != nil {
			return err
		}
		c := &accountCall{r: r, form: r.PostForm, actor: stepup.Actor{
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
			out, err = s.askStepUp(c, err, refused)
		}
		if err != nil {
			return refusedAdministration(err)
		}
		w.Header().Set(headerHTMXRetarget, out.target)
		w.Header().Set(headerHTMXReswap, "outerHTML")
		if out.target == accountsDialogHost {
			w.Header().Set(headerHTMXReswap, "innerHTML")
		}
		return s.fragment(w, "accounts", out.name, out.data)
	}
}

func (s *Site) askStepUp(c *accountCall, demand error, refused string) (accountAnswer, error) {
	d, _ := errs.DetailsOf(demand)
	request, err := s.deps.StepUps.Get(c.r.Context(), c.actor.Principal.AccountID, d.StepUpID)
	if err != nil {
		return accountAnswer{}, err
	}
	params, err := readableJSON(request.Params)
	if err != nil {
		return accountAnswer{}, err
	}
	return accountAnswer{target: accountsDialogHost, name: "step_up_dialog", data: stepUpDialog{
		ID:          request.ID,
		Path:        c.r.URL.EscapedPath(),
		Action:      request.Action,
		Description: sanitize.Terminal(request.Description),
		Params:      params,
		Refused:     refused,
		Fields:      append(c.fields(), formField{Name: fieldStepUp, Value: request.ID}),
	}}, nil
}

func (c *accountCall) fields() []formField {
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
	first, size := utf8.DecodeRuneInString(text)
	return errs.New(contract.CodeOf(err), string(unicode.ToUpper(first))+text[size:]+".")
}

func (c *accountCall) id() (int64, error) {
	id, err := strconv.ParseInt(c.r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errNoRow
	}
	return id, nil
}

func (c *accountCall) number(name string, most int64, refusal error) (*int64, error) {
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

func (s *Site) disableAccount(c *accountCall) (accountAnswer, error) {
	return c.changedAccount(s.deps.Accounts.Disable(c.r.Context(), c.actor, c.r.PathValue("name"), c.form.Get("reason")))
}

func (s *Site) enableAccount(c *accountCall) (accountAnswer, error) {
	return c.changedAccount(s.deps.Accounts.Enable(c.r.Context(), c.actor, c.r.PathValue("name")))
}

func (c *accountCall) changedAccount(a account.Listed, err error) (accountAnswer, error) {
	return accountAnswer{target: rowID("account", a.ID), name: "account_row", data: accountRow{Listed: a, Own: a.ID == c.actor.Principal.AccountID, Changed: true}}, err
}

func (s *Site) listTokensOf(c *accountCall) (accountAnswer, error) {
	name := c.r.PathValue("name")
	actor := account.TokenActor(c.actor)
	actor.Meta = write.Meta{Interface: c.actor.Meta.Interface}
	tokens, err := s.deps.AccountTokens.ListOf(c.r.Context(), actor, name)
	return accountAnswer{target: "#account-tokens", name: "account_tokens", data: tokenList{Account: name, Path: accountPath(name), Tokens: tokens}}, err
}

func (s *Site) revokeTokenOf(c *accountCall) (accountAnswer, error) {
	id, err := c.id()
	if err != nil {
		return accountAnswer{}, err
	}
	return revokedToken(id), s.deps.AccountTokens.RevokeOf(c.r.Context(), account.TokenActor(c.actor), c.r.PathValue("name"), id)
}

func (s *Site) revokeOwnToken(c *accountCall) (accountAnswer, error) {
	id, err := c.id()
	if err != nil {
		return accountAnswer{}, err
	}
	return revokedToken(id), s.deps.AccountTokens.RevokeOwn(c.r.Context(), account.TokenActor(c.actor), id)
}

func revokedToken(id int64) accountAnswer {
	return accountAnswer{target: rowID("token", id), name: "token_revoked", data: id}
}

func (s *Site) createToken(c *accountCall) (accountAnswer, error) {
	var expiry *time.Time
	if raw := c.form.Get("last_day"); raw != "" {
		day, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			return accountAnswer{}, errLastDay
		}
		end := day.AddDate(0, 0, 1)
		expiry = &end
	}
	issued, err := s.deps.AccountTokens.Create(c.r.Context(), account.TokenActor(c.actor), c.form.Get("label"), expiry)
	if err != nil {
		return accountAnswer{}, err
	}
	list, err := s.ownTokens(c.r, c.actor.Principal)
	list.Issued = &issued
	return accountAnswer{target: "#own-tokens", name: "own_tokens", data: list}, err
}

func (s *Site) inviteHuman(c *accountCall) (accountAnswer, error) {
	issued, err := s.deps.Invitations.Create(c.r.Context(), invite.Actor(c.actor), c.form.Get("suggested_name"))
	if err != nil {
		return accountAnswer{}, err
	}
	list, err := s.invitationList(c.r, c.actor.Principal)
	list.Issued = &issued
	return accountAnswer{target: "#invitations", name: "invitations", data: list}, err
}

func (s *Site) revokeInvitation(c *accountCall) (accountAnswer, error) {
	id, err := c.id()
	if err != nil {
		return accountAnswer{}, err
	}
	revoked, err := s.deps.Invitations.Revoke(c.r.Context(), invite.Actor(c.actor), id)
	return accountAnswer{target: rowID("invitation", id), name: "invitation_row", data: invitationRow{Invitation: revoked, Changed: true}}, err
}

func (s *Site) createCredential(c *accountCall) (accountAnswer, error) {
	var options enroll.Options
	days, err := c.number("days", maxCredentialDays, errDays)
	if err != nil {
		return accountAnswer{}, err
	}
	if days != nil {
		seconds := *days * 24 * 60 * 60
		options.LifetimeSeconds = &seconds
	}
	if options.MaxUses, err = c.number("agents", 0, errUses); err != nil {
		return accountAnswer{}, err
	}
	issued, err := s.deps.Enrollments.Create(c.r.Context(), enroll.Actor(c.actor), c.r.PathValue("key"), options)
	if err != nil {
		return accountAnswer{}, err
	}
	access, err := s.boardAccess(c.r, c.actor.Principal, issued.Credential.Board)
	access.Issued = &issued
	return accountAnswer{target: "#board-access", name: "board_access", data: access}, err
}

func (s *Site) revokeCredential(c *accountCall) (accountAnswer, error) {
	id, err := c.id()
	if err != nil {
		return accountAnswer{}, err
	}
	revoked, err := s.deps.Enrollments.Revoke(c.r.Context(), enroll.Actor(c.actor), c.r.PathValue("key"), id)
	return accountAnswer{target: rowID("credential", id), name: "credential_row", data: credentialRow{Credential: revoked, Changed: true}}, err
}

func (s *Site) grantTriage(c *accountCall) (accountAnswer, error) {
	return changedAgent(s.deps.Boards.GrantTriage(c.r.Context(), c.actor, c.r.PathValue("key"), c.r.PathValue("name")))
}

func (s *Site) revokeTriage(c *accountCall) (accountAnswer, error) {
	return changedAgent(s.deps.Boards.RevokeTriage(c.r.Context(), c.actor, c.r.PathValue("key"), c.r.PathValue("name")))
}

func changedAgent(m board.TriageMember, err error) (accountAnswer, error) {
	return accountAnswer{target: "#agent-" + textMark(m.Account), name: "agent_row", data: agentRow{TriageMember: m, Changed: true}}, err
}

func (s *Site) cleanUpAgents(c *accountCall) (accountAnswer, error) {
	var ids []int64
	for _, raw := range c.form[fieldAccountIDs] {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return accountAnswer{}, errPreviewList
		}
		ids = append(ids, id)
	}
	result, err := s.deps.IdleAgents.CleanUp(c.r.Context(), c.actor, ids)
	if err != nil {
		return accountAnswer{}, err
	}
	list, err := s.accountList(c.r, c.actor.Principal, false, "")
	list.Swapped = true
	return accountAnswer{target: "#clean-up", name: "clean_up", data: cleanUp{Result: &result, List: list}}, err
}
