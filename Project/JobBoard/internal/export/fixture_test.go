package export

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/activity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/redact"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const (
	redactedText = "the zanzibar text nobody may read again"
	sourceClock  = 5000
	targetClock  = 90000
)

type instance struct {
	t       *testing.T
	st      *store.Store
	now     time.Time
	p       *write.Pipeline
	tickets *ticket.Service
	epics   *epic.Service
	claims  *claim.Service
	redacts *redact.Service
	stepUps *stepup.Service
	alice   auth.Principal
	robot   auth.Principal
}

func newInstance(t *testing.T, uid string, clock int64) *instance {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	i := &instance{t: t, st: st, now: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)}
	i.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_itime, clock_saved_at, created_at) VALUES (1, ?, 'Home', 'solo', ?, 1, 1)`, uid, clock)
	i.p = write.New(st, i.clock)
	i.stepUps = stepup.New(st)
	i.stepUps.Now = i.clock
	itime := func() int64 { return clock }
	i.tickets = ticket.New(st, i.p, itime)
	i.epics = epic.New(st, i.p, i.tickets, i.stepUps)
	i.claims = claim.New(st, i.p, i.tickets, itime)
	i.redacts = redact.New(st, i.p, i.stepUps)
	return i
}

func (i *instance) clock() time.Time {
	i.now = i.now.Add(time.Millisecond)
	return i.now
}

func (i *instance) exec(query string, args ...any) {
	i.t.Helper()
	if _, err := i.st.Task.Writer.Exec(query, args...); err != nil {
		i.t.Fatalf("%s: %v", query, err)
	}
}

func (i *instance) one(query string, args ...any) string {
	i.t.Helper()
	var value string
	if err := i.st.Task.Reader.QueryRow(query, args...).Scan(&value); err != nil {
		i.t.Fatalf("%s: %v", query, err)
	}
	return value
}

func (i *instance) want(want, query string, args ...any) {
	i.t.Helper()
	if got := i.one(query, args...); got != want {
		i.t.Errorf("%s = %q, want %q", query, got, want)
	}
}

func must[T any](i *instance) func(T, error) T {
	return func(value T, err error) T {
		i.t.Helper()
		if err != nil {
			i.t.Fatal(err)
		}
		return value
	}
}

func by(p auth.Principal) ticket.Actor {
	return ticket.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}}
}

func (i *instance) redact(target redact.Target) {
	i.t.Helper()
	ctx := context.Background()
	_, err := i.redacts.Redact(ctx, redact.Actor{Principal: i.alice, Meta: write.Meta{Interface: write.InterfaceAPI}}, target, "leaked")
	details, _ := errs.DetailsOf(err)
	if contract.CodeOf(err) != contract.StepUpRequired {
		i.t.Fatalf("Redact = %v, want a step-up", err)
	}
	now := i.clock().UnixMilli()
	i.exec(`INSERT INTO web_session (id, account_id, session_hash, epoch, created_at, expires_at, last_reauth_at)
		VALUES ((SELECT COALESCE(MAX(id), 0) + 1 FROM web_session), 1, randomblob(32), 1, ?, ?, ?)`, now, now+3600000, now)
	var session int64
	if err := i.st.Task.Reader.QueryRow(`SELECT MAX(id) FROM web_session`).Scan(&session); err != nil {
		i.t.Fatal(err)
	}
	if err := i.stepUps.Approve(ctx, details.StepUpID, session); err != nil {
		i.t.Fatal(err)
	}
	if _, err := i.redacts.Redact(ctx, redact.Actor{Principal: i.alice, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: details.StepUpID}, target, "leaked"); err != nil {
		i.t.Fatal(err)
	}
}

func newSource(t *testing.T) *instance {
	t.Helper()
	ctx := context.Background()
	i := newInstance(t, "source-uid", sourceClock)
	i.alice = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	i.robot = auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	i.exec(`INSERT INTO ai_product (id, product_key, display_name, detect, source, updated_at) VALUES (4, 'other', 'Other', NULL, 'builtin', 1), (7, 'aider', 'Aider', '{"env":["AIDER"]}', 'custom', 1)`)
	i.exec(`INSERT INTO ai_model (id, product_id, model_key, display_name, source, updated_at) VALUES (3, 7, 'aider-1', 'Aider 1', 'custom', 1)`)
	i.exec(`INSERT INTO account (id, name, name_skeleton, display_name, kind, agent_product_id, state, disabled_at, disabled_by, disabled_reason, created_at, created_by) VALUES
		(1, 'alice', 'alice', 'Alice', 'human', NULL, 'active', NULL, NULL, NULL, 1, NULL),
		(2, 'robot', 'robot', NULL, 'agent', 7, 'active', NULL, NULL, NULL, 1, NULL),
		(3, 'retired', 'retired', NULL, 'agent', NULL, 'disabled', 5, 1, 'no longer needed', 1, 1),
		(4, 'elsewhere', 'elsewhere', NULL, 'agent', 4, 'active', NULL, NULL, NULL, 1, 1)`)
	i.exec(`INSERT INTO board (id, key, name, default_branch, repo_host, repo_owner, repo_name, repo_github_id, created_at, created_by, updated_at) VALUES
		(1, 'OLD', 'Giraffe', 'main', 'github.com', 'Zoo', 'Giraffe', 77, 1, 1, 1), (2, 'ZOO', 'Zoo', 'main', NULL, NULL, NULL, NULL, 2, 1, 2)`)
	i.exec(`UPDATE board SET key = 'GJ' WHERE id = 1`)
	i.exec(`INSERT INTO board_member (board_id, account_id, triage, added_at) VALUES (1, 1, 0, 1), (2, 1, 0, 1), (1, 2, 1, 1), (1, 3, 0, 1), (2, 4, 0, 1)`)
	s := settings.New(i.st, i.p)
	for key, value := range map[string]string{settings.StaleTimeout: "3600000", settings.ReviewModel: `"human"`} {
		if err := s.Set(ctx, settings.BoardScope(1), key, json.RawMessage(value), write.Meta{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Set(ctx, settings.InstanceScope(), settings.AutoCloseAfter, json.RawMessage("1000"), write.Meta{}); err != nil {
		t.Fatal(err)
	}

	alice, robot := by(i.alice), by(i.robot)
	tk := must[ticket.Ticket](i)
	e := must[epic.Epic](i)(i.epics.Create(ctx, alice, "GJ", epic.Fields{Title: "Epic <one>", Description: "About the épique"}))
	branch := "epic/one"
	must[epic.Epic](i)(i.epics.SetBranch(ctx, alice, e.Ref, &branch, nil))
	first := tk(i.tickets.Create(ctx, alice, "GJ", ticket.Fields{Title: "First <b>", Description: "Find the giraffe & feed it", Column: string(ticket.Ready)}))
	second := tk(i.tickets.Create(ctx, alice, "GJ", ticket.Fields{Title: "Second", Description: redactedText, Column: string(ticket.Ready)}))
	third := tk(i.tickets.Create(ctx, alice, "GJ", ticket.Fields{Title: "Third", Column: string(ticket.Ready), Priority: "high"}))
	done := tk(i.tickets.Create(ctx, alice, "GJ", ticket.Fields{Title: "Done"}))
	i.exec(`UPDATE ticket SET ai_product_id = 7, ai_model_id = 3 WHERE title LIKE 'First%'`)
	closed := tk(i.tickets.Create(ctx, alice, "GJ", ticket.Fields{Title: "Closed"}))
	tk(i.tickets.Create(ctx, alice, "ZOO", ticket.Fields{Title: "Elephant", Description: "Only on the other board"}))
	tk(i.tickets.SetEpic(ctx, alice, first.Ref, e.Ref))
	tk(i.tickets.AddDependency(ctx, alice, second.Ref, first.Ref))
	tk(i.tickets.AddLabel(ctx, alice, first.Ref, ticket.LabelName{Name: "Area: zoo"}))
	sub := must[ticket.Subtask](i)(i.tickets.AddSubtask(ctx, alice, first.Ref, ticket.SubtaskText{Text: "Buy leaves"}, nil))
	must[ticket.Subtask](i)(i.tickets.SetSubtaskDone(ctx, alice, sub.ID, true))
	must[ticket.Link](i)(i.tickets.AddLink(ctx, alice, first.Ref, ticket.NewLink{Kind: "pr", Value: "https://github.com/Zoo/Giraffe/pull/5"}))
	i.exec(`INSERT INTO pull_request (id, repo_github_id, number, url, state, etag, last_error) VALUES (9, 77, 5, 'https://github.com/Zoo/Giraffe/pull/5', 'open', 'secret-etag', 'secret-error')`)
	i.exec(`UPDATE ticket_link SET pull_request_id = 9`)
	kept := must[ticket.Comment](i)(i.tickets.AddComment(ctx, alice, first.Ref, ticket.CommentText{Body: "A kept comment"}))
	must[ticket.Comment](i)(i.tickets.EditComment(ctx, alice, kept.ID, ticket.CommentText{Body: "An edited comment"}, kept.Revision))
	removed := must[ticket.Comment](i)(i.tickets.AddComment(ctx, alice, first.Ref, ticket.CommentText{Body: "A removed comment"}))
	must[ticket.Comment](i)(i.tickets.RemoveComment(ctx, alice, removed.ID))
	leaked := must[ticket.Comment](i)(i.tickets.AddComment(ctx, alice, first.Ref, ticket.CommentText{Body: redactedText + " either"}))
	i.redact(redact.Target{Kind: redact.Comment, ID: leaked.ID})
	i.redact(redact.Target{Kind: redact.Description, Ticket: second.Ref})
	must[claim.Claimed](i)(i.claims.Claim(ctx, robot, first.Ref, claim.Options{}))
	must[claim.Claimed](i)(i.claims.Claim(ctx, alice, third.Ref, claim.Options{}))
	tk(i.tickets.Move(ctx, alice, third.Ref, string(ticket.Review), nil))
	tk(i.tickets.Move(ctx, alice, done.Ref, string(ticket.Done), nil))
	tk(i.tickets.Close(ctx, alice, closed.Ref, ticket.Closing{Reason: "no longer needed"}))
	return i
}

type boardView struct {
	List     ticket.ListPage
	Archive  ticket.ArchivePage
	Tickets  []ticket.Ticket
	Comments []ticket.CommentPage
	Epics    epic.ListPage
	Epic     epic.Epic
	History  activity.Page
	Settings []settings.Value
	Found    ticket.ListPage
}

func (i *instance) view() string {
	i.t.Helper()
	ctx := context.Background()
	const me = 1
	v := boardView{
		List:     must[ticket.ListPage](i)(i.tickets.List(ctx, me, "GJ", ticket.Filter{}, ticket.Page{Limit: 100})),
		Archive:  must[ticket.ArchivePage](i)(i.tickets.ArchiveList(ctx, me, "GJ", ticket.Filter{}, ticket.Page{Limit: 100})),
		Epics:    must[epic.ListPage](i)(i.epics.List(ctx, me, "GJ", ticket.Page{})),
		Epic:     must[epic.Epic](i)(i.epics.Show(ctx, me, "GJ-E1")),
		History:  must[activity.Page](i)(activity.New(i.st).List(ctx, auth.Principal{AccountID: me, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}, "GJ", activity.Filter{}, ticket.Page{Limit: 200})),
		Settings: must[[]settings.Value](i)(settings.New(i.st, i.p).ListBoard(ctx, me, "GJ")),
		Found:    must[ticket.ListPage](i)(i.tickets.List(ctx, me, "GJ", ticket.Filter{Text: "edited"}, ticket.Page{})),
	}
	for _, ref := range []string{"GJ-1", "GJ-2", "GJ-3", "GJ-4", "GJ-5", "GJ-6"} {
		v.Tickets = append(v.Tickets, must[ticket.Ticket](i)(i.tickets.Show(ctx, me, ref)))
		v.Comments = append(v.Comments, must[ticket.CommentPage](i)(i.tickets.ListComments(ctx, me, ref, ticket.Page{})))
	}
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		i.t.Fatal(err)
	}
	return string(data)
}

var anyID = regexp.MustCompile(`("(?:ID|BoardID|HolderID|id)": )\d+`)

func (i *instance) viewWithoutIDs() string {
	i.t.Helper()
	var v any
	if err := json.Unmarshal([]byte(i.view()), &v); err != nil {
		i.t.Fatal(err)
	}
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		i.t.Fatal(err)
	}
	return anyID.ReplaceAllString(string(data), "${1}0")
}

func (i *instance) export(board string) string {
	i.t.Helper()
	dir := filepath.Join(i.t.TempDir(), "out")
	if _, err := Write(context.Background(), i.st, dir, Options{Board: board, AppVersion: "test", Now: i.now}); err != nil {
		i.t.Fatal(err)
	}
	return dir
}

func (i *instance) load(dir string) (Imported, error) {
	return Read(context.Background(), i.st, i.p, dir, ImportOptions{})
}

func (i *instance) dump() string {
	i.t.Helper()
	var out strings.Builder
	for _, database := range []*store.Database{i.st.Task, i.st.Security} {
		names, err := database.Reader.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name`)
		if err != nil {
			i.t.Fatal(err)
		}
		var queries []string
		for names.Next() {
			var name string
			if err := names.Scan(&name); err != nil {
				i.t.Fatal(err)
			}
			queries = append(queries, "SELECT * FROM "+name)
		}
		if err := names.Err(); err != nil {
			i.t.Fatal(err)
		}
		_ = names.Close()
		for _, query := range queries {
			rows, err := database.Reader.Query(query)
			if err != nil {
				i.t.Fatal(err)
			}
			columns, err := rows.Columns()
			if err != nil {
				i.t.Fatal(err)
			}
			values, targets := make([]any, len(columns)), make([]any, len(columns))
			for n := range values {
				targets[n] = &values[n]
			}
			for rows.Next() {
				if err := rows.Scan(targets...); err != nil {
					i.t.Fatal(err)
				}
				data, err := json.Marshal(values)
				if err != nil {
					i.t.Fatal(err)
				}
				out.WriteString(query + " " + string(data) + "\n")
			}
			if err := rows.Err(); err != nil {
				i.t.Fatal(err)
			}
			_ = rows.Close()
		}
	}
	return out.String()
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func changeManifest(t *testing.T, dir string, change func(m *Manifest)) {
	t.Helper()
	var m Manifest
	if err := json.Unmarshal([]byte(readFile(t, dir, ManifestFileName)), &m); err != nil {
		t.Fatal(err)
	}
	change(&m)
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ManifestFileName, string(data))
}

func forge(t *testing.T, dir, name, from, to string) {
	t.Helper()
	content := readFile(t, dir, name)
	if !strings.Contains(content, from) {
		t.Fatalf("%s has no %q:\n%s", name, from, content)
	}
	content = strings.Replace(content, from, to, 1)
	writeFile(t, dir, name, content)
	changeManifest(t, dir, func(m *Manifest) {
		for n := range m.Files {
			if m.Files[n].Name == name {
				sum := sha256.Sum256([]byte(content))
				m.Files[n].Bytes, m.Files[n].SHA256 = int64(len(content)), hex.EncodeToString(sum[:])
			}
		}
	})
}

func sameView(t *testing.T, name, got, want string) {
	t.Helper()
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for n := range min(len(g), len(w)) {
		if g[n] != w[n] {
			from := max(0, n-12)
			t.Errorf("%s: the view changed at line %d\ngot\n%s\nwant\n%s", name, n+1, strings.Join(g[from:min(len(g), n+4)], "\n"), strings.Join(w[from:min(len(w), n+4)], "\n"))
			return
		}
	}
	if len(g) != len(w) {
		t.Errorf("%s: the view has %d lines, want %d", name, len(g), len(w))
	}
}
