package web

import (
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/enroll"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	accountsDialogHost = "#accounts-dialog"
	fieldAccountIDs    = "account_ids"

	maxCredentialDays = settings.MaxDuration / (24 * 60 * 60 * 1000)
)

var (
	errDays        = errs.With(errs.ErrInvalidInput, errs.Details{Field: "days", Reason: "must be a whole number from 1 to " + strconv.FormatInt(maxCredentialDays, 10)})
	errUses        = errs.With(errs.ErrInvalidInput, errs.Details{Field: "agents", Reason: "must be a whole number of 1 or more"})
	errLastDay     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "last_day", Reason: "must be a date, such as 2027-01-31"})
	errPreviewList = errs.With(errs.ErrInvalidInput, errs.Details{Field: "accounts", Reason: "must be the accounts of the preview"})
)

var accountWrites = []adminWrite{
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

func (s *Site) disableAccount(c *adminCall) (adminAnswer, error) {
	return c.changedAccount(s.deps.Accounts.Disable(c.r.Context(), c.actor, c.r.PathValue("name"), c.form.Get("reason")))
}

func (s *Site) enableAccount(c *adminCall) (adminAnswer, error) {
	return c.changedAccount(s.deps.Accounts.Enable(c.r.Context(), c.actor, c.r.PathValue("name")))
}

func (c *adminCall) changedAccount(a account.Listed, err error) (adminAnswer, error) {
	return adminAnswer{target: rowID("account", a.ID), name: "account_row", data: accountRow{Listed: a, Own: a.ID == c.actor.Principal.AccountID, Changed: true}}, err
}

func (s *Site) listTokensOf(c *adminCall) (adminAnswer, error) {
	name := c.r.PathValue("name")
	actor := account.TokenActor(c.actor)
	actor.Meta = write.Meta{Interface: c.actor.Meta.Interface}
	tokens, err := s.deps.AccountTokens.ListOf(c.r.Context(), actor, name)
	return adminAnswer{target: "#account-tokens", name: "account_tokens", data: tokenList{Account: name, Path: accountPath(name), Tokens: tokens}}, err
}

func (s *Site) revokeTokenOf(c *adminCall) (adminAnswer, error) {
	id, err := c.id()
	if err != nil {
		return adminAnswer{}, err
	}
	return revokedToken(id), s.deps.AccountTokens.RevokeOf(c.r.Context(), account.TokenActor(c.actor), c.r.PathValue("name"), id)
}

func (s *Site) revokeOwnToken(c *adminCall) (adminAnswer, error) {
	id, err := c.id()
	if err != nil {
		return adminAnswer{}, err
	}
	return revokedToken(id), s.deps.AccountTokens.RevokeOwn(c.r.Context(), account.TokenActor(c.actor), id)
}

func revokedToken(id int64) adminAnswer {
	return adminAnswer{target: rowID("token", id), name: "token_revoked", data: id}
}

func (s *Site) createToken(c *adminCall) (adminAnswer, error) {
	var expiry *time.Time
	if raw := c.form.Get("last_day"); raw != "" {
		day, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			return adminAnswer{}, errLastDay
		}
		end := day.AddDate(0, 0, 1)
		expiry = &end
	}
	issued, err := s.deps.AccountTokens.Create(c.r.Context(), account.TokenActor(c.actor), c.form.Get("label"), expiry)
	if err != nil {
		return adminAnswer{}, err
	}
	list, err := s.ownTokens(c.r, c.actor.Principal)
	list.Issued = &issued
	return adminAnswer{target: "#own-tokens", name: "own_tokens", data: list}, err
}

func (s *Site) inviteHuman(c *adminCall) (adminAnswer, error) {
	issued, err := s.deps.Invitations.Create(c.r.Context(), invite.Actor(c.actor), c.form.Get("suggested_name"))
	if err != nil {
		return adminAnswer{}, err
	}
	list, err := s.invitationList(c.r, c.actor.Principal)
	list.Issued = &issued
	return adminAnswer{target: "#invitations", name: "invitations", data: list}, err
}

func (s *Site) revokeInvitation(c *adminCall) (adminAnswer, error) {
	id, err := c.id()
	if err != nil {
		return adminAnswer{}, err
	}
	revoked, err := s.deps.Invitations.Revoke(c.r.Context(), invite.Actor(c.actor), id)
	return adminAnswer{target: rowID("invitation", id), name: "invitation_row", data: invitationRow{Invitation: revoked, Changed: true}}, err
}

func (s *Site) createCredential(c *adminCall) (adminAnswer, error) {
	var options enroll.Options
	days, err := c.number("days", maxCredentialDays, errDays)
	if err != nil {
		return adminAnswer{}, err
	}
	if days != nil {
		seconds := *days * 24 * 60 * 60
		options.LifetimeSeconds = &seconds
	}
	if options.MaxUses, err = c.number("agents", 0, errUses); err != nil {
		return adminAnswer{}, err
	}
	issued, err := s.deps.Enrollments.Create(c.r.Context(), enroll.Actor(c.actor), c.r.PathValue("key"), options)
	if err != nil {
		return adminAnswer{}, err
	}
	access, err := s.boardAccess(c.r, c.actor.Principal, issued.Credential.Board)
	access.Issued = &issued
	return adminAnswer{target: "#board-access", name: "board_access", data: access}, err
}

func (s *Site) revokeCredential(c *adminCall) (adminAnswer, error) {
	id, err := c.id()
	if err != nil {
		return adminAnswer{}, err
	}
	revoked, err := s.deps.Enrollments.Revoke(c.r.Context(), enroll.Actor(c.actor), c.r.PathValue("key"), id)
	return adminAnswer{target: rowID("credential", id), name: "credential_row", data: credentialRow{Credential: revoked, Changed: true}}, err
}

func (s *Site) grantTriage(c *adminCall) (adminAnswer, error) {
	return changedAgent(s.deps.Boards.GrantTriage(c.r.Context(), c.actor, c.r.PathValue("key"), c.r.PathValue("name")))
}

func (s *Site) revokeTriage(c *adminCall) (adminAnswer, error) {
	return changedAgent(s.deps.Boards.RevokeTriage(c.r.Context(), c.actor, c.r.PathValue("key"), c.r.PathValue("name")))
}

func changedAgent(m board.TriageMember, err error) (adminAnswer, error) {
	return adminAnswer{target: "#agent-" + textMark(m.Account), name: "agent_row", data: agentRow{TriageMember: m, Changed: true}}, err
}

func (s *Site) cleanUpAgents(c *adminCall) (adminAnswer, error) {
	var ids []int64
	for _, raw := range c.form[fieldAccountIDs] {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return adminAnswer{}, errPreviewList
		}
		ids = append(ids, id)
	}
	result, err := s.deps.IdleAgents.CleanUp(c.r.Context(), c.actor, ids)
	if err != nil {
		return adminAnswer{}, err
	}
	list, err := s.accountList(c.r, c.actor.Principal, false, "")
	list.Swapped = true
	return adminAnswer{target: "#clean-up", name: "clean_up", data: cleanUp{Result: &result, List: list}}, err
}
