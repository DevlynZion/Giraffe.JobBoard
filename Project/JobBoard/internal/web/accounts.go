package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/enroll"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const (
	accountsPath     = "/accounts"
	accountNamesPath = accountsPath + "/names/"
	accountBoardPath = accountsPath + "/boards/"
	accountRowsStep  = 50

	queryDisabled = "disabled"
	queryCursor   = "cursor"
	queryBoard    = "board"
	queryAfter    = "after"
)

var errAccountsNotConfigured = errors.New("web: the account administration is not configured")

type accountsPage struct {
	List        accountList
	Tokens      tokenList
	Invitations invitationList
	Access      boardAccess
	CleanUp     cleanUp
}

type accountList struct {
	Rows     []accountRow
	Disabled bool
	More     string
	Swapped  bool
}

type accountRow struct {
	account.Listed
	Own     bool
	Changed bool
}

type tokenList struct {
	Account string
	Path    string
	Tokens  []account.Token
	Issued  *account.NewToken
}

type invitationList struct {
	Rows   []invitationRow
	Issued *invite.Issued
}

type invitationRow struct {
	invite.Invitation
	Changed bool
}

type boardAccess struct {
	Boards      []board.Board
	Key         string
	Credentials []credentialRow
	Issued      *enroll.Issued
	Agents      agentList
}

type credentialRow struct {
	enroll.Credential
	Changed bool
}

type agentList struct {
	Rows []agentRow
	More string
}

type agentRow struct {
	board.TriageMember
	Changed bool
}

type cleanUp struct {
	Preview *account.IdlePreview
	Result  *account.CleanUpResult
	List    accountList
}

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, accountsPath, s.administration(s.accountsPage))
		s.handle(r, http.MethodGet, accountsPath+"/list", s.administration(s.accountListPart))
		s.handle(r, http.MethodGet, accountNamesPath+"{name}/disable", s.administration(s.disableDialog))
		s.handle(r, http.MethodGet, accountsPath+"/boards", s.administration(s.boardAccessPart))
		s.handle(r, http.MethodGet, accountBoardPath+"{key}/agents", s.administration(s.agentsPart))
		s.handle(r, http.MethodGet, accountsPath+"/clean-up", s.administration(s.cleanUpPreview))
		for _, aw := range accountWrites {
			s.handle(r, http.MethodPost, accountsPath+aw.path, s.administration(s.administer("accounts", accountsDialogHost, aw)))
		}
	})
}

func (s *Site) administration(h pageHandler) pageHandler {
	return func(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
		d := s.deps
		if d.Accounts == nil || d.AccountTokens == nil || d.IdleAgents == nil || d.Invitations == nil || d.Enrollments == nil || d.Boards == nil || d.StepUps == nil {
			return errAccountsNotConfigured
		}
		return h(w, r, p)
	}
}

func accountPath(name string) string {
	return accountNamesPath + url.PathEscape(name)
}

func (a accountRow) Path() string { return accountPath(a.Name) }

func (a agentRow) Path() string {
	return accountBoardPath + a.Board + "/agents/" + url.PathEscape(a.Account)
}

func (i invitationRow) Revocable() bool {
	return i.Status == invite.StatusPending || i.Status == invite.StatusExpired
}

func (c credentialRow) Revocable() bool { return c.Status != enroll.StatusRevoked }

func (s *Site) accountsPage(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	list, err := s.accountList(r, p, r.URL.Query().Get(queryDisabled) != "", "")
	if err != nil {
		return err
	}
	tokens, err := s.ownTokens(r, p)
	if err != nil {
		return err
	}
	invitations, err := s.invitationList(r, p)
	if err != nil {
		return err
	}
	access, err := s.boardAccess(r, p, r.URL.Query().Get(queryBoard))
	if err != nil {
		return err
	}
	return s.render(w, r, p, "accounts", view{Title: "Accounts", Data: accountsPage{List: list, Tokens: tokens, Invitations: invitations, Access: access}})
}

func (s *Site) accountListPart(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	q := r.URL.Query()
	list, err := s.accountList(r, p, q.Get(queryDisabled) != "", q.Get(queryCursor))
	if err != nil {
		return err
	}
	name := "account_list"
	if q.Get(queryCursor) != "" {
		name = "account_rows"
	}
	return s.fragment(w, "accounts", name, list)
}

func (s *Site) accountList(r *http.Request, p auth.Principal, disabled bool, cursor string) (accountList, error) {
	found, err := s.deps.Accounts.List(r.Context(), p, disabled, ticket.Page{Limit: accountRowsStep, Cursor: cursor})
	if err != nil {
		return accountList{}, err
	}
	list := accountList{Disabled: disabled}
	for _, a := range found.Accounts {
		list.Rows = append(list.Rows, accountRow{Listed: a, Own: a.ID == p.AccountID})
	}
	if found.NextCursor != "" {
		q := url.Values{queryCursor: {found.NextCursor}}
		if disabled {
			q.Set(queryDisabled, "1")
		}
		list.More = accountsPath + "/list?" + q.Encode()
	}
	return list, nil
}

func (s *Site) disableDialog(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	name := r.PathValue("name")
	return s.fragment(w, "accounts", "account_disable", accountRow{Listed: account.Listed{Account: account.Account{Name: name}}, Own: name == p.Name})
}

func (s *Site) ownTokens(r *http.Request, p auth.Principal) (tokenList, error) {
	tokens, err := s.deps.AccountTokens.ListOwn(r.Context(), p)
	return tokenList{Path: accountsPath, Tokens: tokens}, err
}

func (s *Site) invitationList(r *http.Request, p auth.Principal) (invitationList, error) {
	found, err := s.deps.Invitations.List(r.Context(), p)
	if err != nil {
		return invitationList{}, err
	}
	var list invitationList
	for _, i := range found {
		list.Rows = append(list.Rows, invitationRow{Invitation: i})
	}
	return list, nil
}

func (s *Site) boardAccessPart(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	access, err := s.boardAccess(r, p, r.URL.Query().Get(queryBoard))
	if err != nil {
		return err
	}
	return s.fragment(w, "accounts", "board_access", access)
}

func (s *Site) boardAccess(r *http.Request, p auth.Principal, key string) (boardAccess, error) {
	boards, err := s.boards(r, p)
	if err != nil || len(boards) == 0 {
		return boardAccess{}, err
	}
	if key == "" {
		key = boards[0].Key
	}
	b, err := s.deps.Boards.Get(r.Context(), p.AccountID, strings.ToUpper(key))
	if err != nil {
		return boardAccess{}, err
	}
	access := boardAccess{Boards: boards, Key: b.Key}
	credentials, err := s.deps.Enrollments.List(r.Context(), p, b.Key)
	if err != nil {
		return boardAccess{}, err
	}
	for _, c := range credentials {
		access.Credentials = append(access.Credentials, credentialRow{Credential: c})
	}
	access.Agents, err = s.agentList(r, p, b.Key, "")
	return access, err
}

func (s *Site) agentsPart(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	list, err := s.agentList(r, p, r.PathValue("key"), r.URL.Query().Get(queryAfter))
	if err != nil {
		return err
	}
	return s.fragment(w, "accounts", "agent_rows", list)
}

func (s *Site) agentList(r *http.Request, p auth.Principal, key, after string) (agentList, error) {
	agents, more, err := s.deps.Boards.Agents(r.Context(), p, key, after, accountRowsStep)
	if err != nil {
		return agentList{}, err
	}
	var list agentList
	for _, a := range agents {
		list.Rows = append(list.Rows, agentRow{TriageMember: a})
	}
	if more {
		last := agents[len(agents)-1]
		list.More = accountBoardPath + last.Board + "/agents?" + url.Values{queryAfter: {last.Account}}.Encode()
	}
	return list, nil
}

func (s *Site) cleanUpPreview(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	preview, err := s.deps.IdleAgents.Preview(r.Context(), p)
	if err != nil {
		return err
	}
	return s.fragment(w, "accounts", "clean_up", cleanUp{Preview: &preview})
}

func rowID(kind string, id int64) string {
	return "#" + kind + "-" + strconv.FormatInt(id, 10)
}
