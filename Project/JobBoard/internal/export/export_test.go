package export

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/redact"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestARoundTripIntoAFreshInstanceGivesTheSameBoard(t *testing.T) {
	source := newSource(t)
	want := source.view()
	for _, board := range []string{"", "gj"} {
		target := newInstance(t, "target-uid", targetClock)
		out, err := target.load(source.export(board))
		if err != nil {
			t.Fatalf("board %q: %v", board, err)
		}
		if board != "" {
			target.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('auto_close_after_ms', '1000', 1)`)
		}
		sameView(t, "board "+board, target.view(), want)
		boards, accounts := []string{"GJ"}, []string{"alice", "robot", "retired"}
		if board == "" {
			boards, accounts = []string{"GJ", "ZOO"}, append(accounts, "elsewhere")
		}
		if !slices.Equal(out.Boards, boards) || !slices.Equal(out.AccountsAdded, accounts) || len(out.AccountsMatched) != 0 || out.InstanceUID != "source-uid" {
			t.Errorf("board %q: %+v", board, out)
		}
		target.want("1", `SELECT COUNT(*) FROM activity WHERE action = 'instance.import'`)
	}
}

func TestAnImportKeepsWhatTheViewDoesNotShow(t *testing.T) {
	source, target := newSource(t), newInstance(t, "target-uid", targetClock)
	if _, err := target.load(source.export("")); err != nil {
		t.Fatal(err)
	}
	target.want("OLD", `SELECT key FROM board_key_reservation WHERE board_id = 1 AND key <> 'GJ'`)
	target.want("90000", `SELECT done_itime FROM ticket WHERE title = 'Done'`)
	target.want("90000", `SELECT last_seen_itime FROM claim WHERE kind = 'claim'`)
	target.want("90000", `SELECT MIN(last_active_itime) FROM account`)
	target.want("1", `SELECT unfinished_blockers FROM ticket WHERE title = 'Second'`)
	target.want("1000", `SELECT value FROM instance_setting WHERE key = 'auto_close_after_ms'`)
	target.want("1", `SELECT triage FROM board_member m JOIN account a ON a.id = m.account_id WHERE a.name = 'robot'`)
	target.want("retired", `SELECT name FROM account WHERE state = 'disabled' AND disabled_reason = 'no longer needed'`)
	err := target.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		mark, err := sec.HighWater(context.Background(), "GJ", store.CounterTicket)
		if mark != 100 {
			t.Errorf("high-water mark = %d, want 100", mark)
		}
		states, serr := sec.AccountStates(context.Background())
		if len(states) != 1 || states[0].AccountName != "retired" || states[0].State != store.AccountDisabled {
			t.Errorf("account states = %+v", states)
		}
		events, eerr := sec.Events(context.Background())
		if len(events) != 1 || events[0].Event != EventImport || !strings.Contains(string(events[0].Details), `"instance_uid":"source-uid"`) || !strings.Contains(string(events[0].Details), `"instance_settings":["auto_close_after_ms"]`) {
			t.Errorf("security events = %+v", events)
		}
		return errors.Join(err, serr, eerr)
	})
	if err != nil {
		t.Fatal(err)
	}
	next, err := target.tickets.Create(context.Background(), by(source.alice), "GJ", ticket.Fields{Title: "Next"})
	if err != nil || next.Ref != "GJ-7" {
		t.Errorf("the next ticket = %s, %v, want GJ-7", next.Ref, err)
	}
}

func TestAnImportIntoAUsedInstanceMovesIDsAndMatchesNames(t *testing.T) {
	source, target := newSource(t), newInstance(t, "target-uid", targetClock)
	target.alice = source.alice
	target.exec(`INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (1, 'aider', 'Here', 'custom', 1)`)
	target.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'bob', 'bob', 'human', 1), (9, 'robot', 'robot', 'agent', 1)`)
	target.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'OWN', 'Own', 1, 1)`)
	target.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 2, 1)`)
	target.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('auto_close_after_ms', '5000', 1)`)
	ctx := context.Background()
	own := must[ticket.Ticket](target)(target.tickets.Create(ctx, by(target.alice), "OWN", ticket.Fields{Title: "Own", Description: "Own text"}))
	for n := range 3 {
		sub := must[ticket.Subtask](target)(target.tickets.AddSubtask(ctx, by(target.alice), own.Ref, ticket.SubtaskText{Text: "Own item"}, nil))
		must[ticket.Comment](target)(target.tickets.AddComment(ctx, by(target.alice), own.Ref, ticket.CommentText{Body: "Own comment"}))
		if n > 0 {
			must[ticket.Subtask](target)(target.tickets.RemoveSubtask(ctx, by(target.alice), sub.ID))
		}
	}
	before := target.one(`SELECT group_concat(id || action || COALESCE(new_value, ''), ';') FROM (SELECT * FROM activity ORDER BY id)`)
	last := target.one(`SELECT MAX(id) FROM activity`)

	out, err := target.load(source.export(""))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.AccountsMatched, []string{"alice", "robot"}) || !slices.Equal(out.AccountsAdded, []string{"retired", "elsewhere"}) {
		t.Errorf("accounts = %+v", out)
	}
	got, want := target.viewWithoutIDs(), source.viewWithoutIDs()
	want = strings.ReplaceAll(want, `"Name": "Aider"`, `"Name": "Here"`)
	want = strings.ReplaceAll(want, `"value": 1000`, `"value": 5000`)
	sameView(t, "used instance", got, want)
	if after := target.one(`SELECT group_concat(id || action || COALESCE(new_value, ''), ';') FROM (SELECT * FROM activity WHERE id <= ? ORDER BY id)`, last); after != before {
		t.Errorf("the target's own history changed\ngot  %s\nwant %s", after, before)
	}
	target.want("5000", `SELECT value FROM instance_setting`)
	target.want("4", `SELECT MIN(id) FROM subtask WHERE text = 'Buy leaves'`)
	target.want("0", `SELECT triage FROM board_member m JOIN board b ON b.id = m.board_id WHERE m.account_id = 9 AND b.key = 'GJ'`)
	target.want("2", `SELECT COUNT(*) FROM board_member m JOIN board b ON b.id = m.board_id WHERE m.account_id = 2 AND b.key <> 'OWN'`)
	target.want("0", `SELECT COUNT(*) FROM activity v JOIN ticket t ON t.id = v.ticket_id WHERE v.field = 'comment' AND v.redacted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM comment c WHERE c.ticket_id = t.id AND c.id = COALESCE(json_extract(v.new_value, '$.id'), json_extract(v.old_value, '$.id')))`)

	var comment int64
	if err := target.st.Task.Reader.QueryRow(`SELECT c.id FROM comment c JOIN text_blob b ON b.hash = c.body_blob WHERE b.content = 'An edited comment'`).Scan(&comment); err != nil {
		t.Fatal(err)
	}
	target.redact(redact.Target{Kind: redact.Comment, ID: comment})
	target.want("0", `SELECT COUNT(*) FROM text_blob WHERE content IN ('An edited comment', 'A kept comment')`)
}

func TestAnExportHoldsNoSecretsAndNoRedactedText(t *testing.T) {
	source := newSource(t)
	secret := func(n int) []byte { return []byte(strings.Repeat("pqrstuvwxy"[n:n+1], 32)) }
	source.exec(`UPDATE instance SET bootstrap_code_hash = ?`, secret(0))
	source.exec(`INSERT INTO passkey (account_id, credential_id, public_key, name, created_at) VALUES (1, ?, ?, 'marker-passkey', 1)`, secret(1), secret(2))
	source.exec(`INSERT INTO api_token (id, account_id, token_hash, hint, label, created_at) VALUES (50, 1, ?, 'hint', 'marker-token', 1)`, secret(3))
	source.exec(`INSERT INTO web_session (id, account_id, session_hash, epoch, created_at, expires_at, user_agent, source_ip) VALUES (60, 1, ?, 1, 1, 9, 'marker-agent', '192.0.2.7')`, secret(4))
	source.exec(`INSERT INTO invitation (kind, code_hash, account_id, suggested_name, created_at, expires_at) VALUES ('recovery', ?, 1, 'marker-recovery', 1, 9), ('invite', ?, NULL, 'marker-invite', 1, 9)`, secret(5), secret(6))
	source.exec(`INSERT INTO cli_signin (public_id, poll_secret_hash, user_code, client_label, created_at, expires_at) VALUES ('marker-signin', ?, 'marker-code', 'x', 1, 9)`, secret(7))
	source.exec(`INSERT INTO enrollment_credential (id, board_id, secret_hash, created_at, expires_at) VALUES (70, 1, ?, 1, 9)`, secret(8))
	source.exec(`UPDATE account SET enrolled_via = 70 WHERE id = 2`)
	source.exec(`INSERT INTO worktree (worktree_uid, account_id, board_id, folder_name, enrolled_at) VALUES ('marker-worktree', 2, 1, 'marker-folder', 1)`)
	source.exec(`INSERT INTO idempotency_key (account_id, request_key, request_hash, status, response, created_at) VALUES (1, 'marker-request', ?, 200, '{"token":"marker-response"}', 1)`, secret(9))
	source.exec(`INSERT INTO step_up (public_id, requested_by, action, params, description, epoch, created_at, expires_at) VALUES ('marker-stepup', 1, 'x', '{}', 'x', 1, 1, 9)`)
	source.exec(`INSERT INTO activity (board_id, at, interface, token_id, session_id, action) VALUES (1, 1, 'api', 50, 60, 'x')`)
	source.exec(`INSERT INTO text_blob (hash, content, created_at) VALUES (randomblob(32), 'marker-unused', 1)`)

	for _, board := range []string{"", "GJ"} {
		dir := source.export(board)
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != len(groups)+1 {
			t.Fatalf("%d files, %v", len(entries), err)
		}
		for _, entry := range entries {
			content := readFile(t, dir, entry.Name())
			forbidden := []string{"marker-", "zanzibar", "secret-", "192.0.2.7", "token_id", "session", "enrolled_via"}
			if board != "" {
				forbidden = append(forbidden, "Elephant", "Only on the other board", "elsewhere", "ZOO", `"other"`, "auto_close_after_ms")
			}
			for n := range 10 {
				forbidden = append(forbidden, string(secret(n)), hex.EncodeToString(secret(n)))
			}
			for _, text := range forbidden {
				if strings.Contains(content, text) {
					t.Errorf("board %q: %s holds %q", board, entry.Name(), text)
				}
			}
		}
	}
	target := newInstance(t, "target-uid", targetClock)
	if _, err := target.load(source.export("")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(target.dump(), "zanzibar") {
		t.Error("the redacted text came back")
	}
	target.want("2", `SELECT COUNT(*) FROM text_blob b WHERE content = 'redacted by alice, reason: leaked' OR EXISTS (SELECT 1 FROM comment c WHERE c.redacted_at IS NOT NULL AND c.body_blob <> b.hash AND b.content = 'x') OR b.content = 'About the épique'`)
	target.want("1", `SELECT COUNT(*) FROM comment WHERE redacted_at IS NOT NULL AND redaction_reason = 'leaked'`)
}

func TestARefusedImportChangesNothing(t *testing.T) {
	source := newSource(t)
	size := func(dir, name string) int64 { return int64(len(readFile(t, dir, name))) }
	forged := func(name, from, to string) func(string) {
		return func(dir string) { forge(t, dir, name, from, to) }
	}
	for name, c := range map[string]struct {
		change func(dir string)
		reason string
	}{
		"changed text": {func(dir string) {
			writeFile(t, dir, "tickets.jsonl", strings.Replace(readFile(t, dir, "tickets.jsonl"), "Third", "Turd!", 1))
		}, "does not match its checksum"},
		"truncated file": {func(dir string) {
			content := readFile(t, dir, "history.jsonl")
			writeFile(t, dir, "history.jsonl", content[:len(content)/2])
		}, "does not match its checksum"},
		"missing file":     {func(dir string) { _ = os.Remove(filepath.Join(dir, "claims.jsonl")) }, "claims.jsonl is missing"},
		"missing manifest": {func(dir string) { _ = os.Remove(filepath.Join(dir, ManifestFileName)) }, "not a complete export"},
		"half a manifest": {func(dir string) {
			writeFile(t, dir, ManifestFileName, readFile(t, dir, ManifestFileName)[:200])
		}, "not the manifest"},
		"another kind of file": {func(dir string) { writeFile(t, dir, ManifestFileName, "{}") }, "not the manifest"},
		"huge manifest":        {func(dir string) { writeFile(t, dir, ManifestFileName, strings.Repeat(" ", maxManifestBytes+1)) }, "too large"},
		"newer format": {func(dir string) {
			writeFile(t, dir, ManifestFileName, `{"format":"jobboard-export","format_version":2,"something":"new"}`)
		}, "upgrade jobboard"},
		"format 0":          {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.FormatVersion = 0 }) }, "does not exist"},
		"path outside":      {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Files[0].Name = "../catalogue.jsonl" }) }, "must list catalogue.jsonl"},
		"file listed twice": {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Files[1] = m.Files[0] }) }, "must list accounts.jsonl"},
		"fewer files":       {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Files = m.Files[:3] }) }, "must list 10 files"},
		"negative size":     {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Files[0].Bytes = -1 }) }, "wrong entry"},
		"unknown table": {func(dir string) {
			changeManifest(t, dir, func(m *Manifest) { m.Files[1].Rows = map[string]int64{"api_token": 1} })
		}, "wrong entry"},
		"wrong count":              {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Files[1].Rows["account"]++ }) }, "4 rows of account"},
		"wrong boards":             {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Boards = []string{"GJ"} }) }, "other boards"},
		"control characters":       {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Instance.Name = "a\x1b[2J" }) }, "unprintable"},
		"impossible clock":         {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Instance.ClockITime = -1 }) }, "impossible"},
		"no last IDs":              {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.LastIDs = nil }) }, "no valid last ID"},
		"huge last ID":             {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.LastIDs["subtask"] = maxID + 1 }) }, "no valid last ID"},
		"negative last ID":         {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.LastIDs["ticket_link"] = -1 }) }, "no valid last ID"},
		"last ID of another table": {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.LastIDs["account"] = 1 }) }, "needs none"},
		"huge ID in history":       {forged("history.jsonl", `{\"id\":1,`, `{\"id\":999999999999999999,`), "an ID that is not one"},
		"unknown scope":            {func(dir string) { changeManifest(t, dir, func(m *Manifest) { m.Scope = "everything" }) }, "what the export holds"},
		"folder as a file": {func(dir string) {
			_ = os.Remove(filepath.Join(dir, "claims.jsonl"))
			_ = os.Mkdir(filepath.Join(dir, "claims.jsonl"), 0o700)
		}, "not a regular file"},
		"size grown": {func(dir string) {
			writeFile(t, dir, "accounts.jsonl", strings.Repeat("x", int(size(dir, "accounts.jsonl"))+1))
		}, "does not match its checksum"},
		"not JSON":              {forged("accounts.jsonl", `{"table"`, `"table"`), "line 1 is not a row"},
		"unknown field":         {forged("accounts.jsonl", `"kind":"human"`, `"kind":"human","token":"x"`), "a field that account does not have"},
		"table of another file": {forged("accounts.jsonl", `"table":"account"`, `"table":"api_token"`), "does not belong there"},
		"text as a number":      {forged("accounts.jsonl", `"created_at":1`, `"created_at":"1"`), "must be a whole number"},
		"huge ID":               {forged("history.jsonl", `"row":{"id":1,`, `"row":{"id":9223372036854775807,`), "must be from 1 to"},
		"negative ID":           {forged("accounts.jsonl", `"row":{"id":1,`, `"row":{"id":-1,`), "must be from 1 to"},
		"ID twice":              {forged("accounts.jsonl", `"row":{"id":2,`, `"row":{"id":1,`), "must be given and rise"},
		"name twice":            {forged("accounts.jsonl", `"name":"robot"`, `"name":"alice"`), "is there twice"},
		"look-alike name":       {forged("accounts.jsonl", `"name":"robot"`, `"name":"ALICE"`), "looks like the account alice"},
		"bad name":              {forged("accounts.jsonl", `"name":"robot"`, `"name":"ro bot"`), "not a valid account name"},
		"unknown kind":          {forged("accounts.jsonl", `"kind":"agent"`, `"kind":"root"`), "the database refused the row"},
		"unknown account":       {forged("tickets.jsonl", `"created_by":1`, `"created_by":99`), "not in the export"},
		"unknown ticket":        {forged("tickets.jsonl", `"blocker_id":2`, `"blocker_id":99`), "must be on the dependency board"},
		"unknown label":         {forged("tickets.jsonl", `"label_id":1`, `"label_id":99`), "does not exist"},
		"text changed":          {forged("texts.jsonl", `giraffe & feed`, `giraffe & eat!`), "does not match its hash"},
		"script link":           {forged("tickets.jsonl", `"kind":"pr","value":"https:`, `"kind":"url","value":"javascript:`), "only http and https"},
		"option as a branch":    {forged("tickets.jsonl", `"branch":"epic/one"`, `"branch":"--upload-pack=x"`), "not a valid Git branch name"},
		"bad position":          {forged("tickets.jsonl", `"rank":"a0"`, `"rank":"!!"`), "not a valid position"},
		"unknown setting":       {forged("settings.jsonl", `"key":"review_model"`, `"key":"no_such_setting"`), "unknown setting"},
		"bad detection sign":    {forged("catalogue.jsonl", `{\"env\":`, `{\"run\":`), "lists of signs"},
		"bad former key":        {forged("boards.jsonl", `"key":"OLD"`, `"key":"o/d"`), "is not a board key"},
		"setting out of range":  {forged("settings.jsonl", `"value":"3600000"`, `"value":"1"`), "stale_timeout_ms"},
		"bad history value":     {forged("history.jsonl", `"new_value":"3600000"`, `"new_value":"{"`), "must hold JSON"},
		"far future":            {forged("history.jsonl", `"at":17`, `"at":9917`), "must be from 0 to"},
		"label of another board": {forged("tickets.jsonl", `"row":{"id":1,"board_id":1,"name":"Area: zoo"`, `"row":{"id":1,"board_id":2,"name":"Area: zoo"`),
			"a label of another board"},
		"used number": {forged("boards.jsonl", `"next_ticket_number":7`, `"next_ticket_number":3`), "already used"},
		"circle":      {forged("tickets.jsonl", `"ticket_id":3,"blocker_id":2`, `"ticket_id":2,"blocker_id":1`), "circle"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := source.export("")
			c.change(dir)
			target := newInstance(t, "target-uid", targetClock)
			before := target.dump()
			_, err := target.load(dir)
			if err == nil || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("Read = %v, want %q", err, c.reason)
			}
			if code := contract.CodeOf(err); code != contract.InvalidInput && code != contract.Conflict && code != contract.TooLarge {
				t.Errorf("code = %s", code)
			}
			if after := target.dump(); after != before {
				t.Errorf("the refused import changed the instance")
			}
		})
	}
}

func TestATakenKeyOrNameIsRefused(t *testing.T) {
	source := newSource(t)
	dir := source.export("GJ")
	ctx := context.Background()
	for name, c := range map[string]struct {
		prepare func(i *instance)
		reason  string
	}{
		"key in use": {func(i *instance) {
			i.exec(`INSERT INTO board (key, name, created_at, updated_at) VALUES ('GJ', 'x', 1, 1)`)
		}, "the board key GJ is or was used"},
		"key of a deleted board": {func(i *instance) {
			i.exec(`INSERT INTO board (key, name, created_at, updated_at, deleted_at) VALUES ('GJ', 'x', 1, 1, 1)`)
		}, "the board key GJ is or was used"},
		"former key": {func(i *instance) {
			i.exec(`INSERT INTO board (key, name, created_at, updated_at) VALUES ('OLD', 'x', 1, 1)`)
		}, "the board key OLD is or was used"},
		"key lost in a restore": {func(i *instance) {
			err := i.st.SecurityWrite(ctx, func(sec *store.Security) error {
				_, err := sec.EnsureHighWater(ctx, "GJ", store.CounterTicket, 1)
				return err
			})
			if err != nil {
				i.t.Fatal(err)
			}
		}, "the board key GJ is or was used"},
		"name of another kind": {func(i *instance) {
			i.exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('robot', 'robot', 'human', 1)`)
		}, "robot is the name of an account of another kind"},
		"look-alike": {func(i *instance) {
			i.exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES ('Alice', ?, 'human', 1)`, names.Skeleton("alice"))
		}, "looks like the account Alice"},
	} {
		t.Run(name, func(t *testing.T) {
			target := newInstance(t, "target-uid", targetClock)
			c.prepare(target)
			before := target.dump()
			_, err := target.load(dir)
			if contract.CodeOf(err) != contract.Conflict || !strings.Contains(err.Error(), c.reason) {
				t.Errorf("Read = %v, want a conflict: %s", err, c.reason)
			}
			if target.dump() != before {
				t.Error("the refused import changed the instance")
			}
		})
	}
	t.Run("the same instance", func(t *testing.T) {
		if _, err := source.load(dir); contract.CodeOf(err) != contract.Conflict {
			t.Errorf("Read = %v, want a conflict", err)
		}
	})
}

func TestAnAccountDisabledOnTheTargetStaysDisabled(t *testing.T) {
	source, target := newSource(t), newInstance(t, "target-uid", targetClock)
	ctx := context.Background()
	source.exec(`UPDATE account SET created_at = ? WHERE name IN ('alice', 'robot')`, target.now.UnixMilli()+3600000)
	source.exec(`UPDATE ticket SET assignee_id = 2 WHERE title = 'Second'`)
	for _, name := range []string{"alice", "robot"} {
		err := target.st.SecurityWrite(ctx, func(sec *store.Security) error {
			return sec.RecordAccountState(ctx, name, store.AccountDisabled, "stolen", target.clock())
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := target.load(source.export("")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "robot"} {
		a, err := account.New(target.st, target.p, nil).GetByName(ctx, name)
		if err != nil || !a.Disabled() || a.DisabledReason != "stolen" {
			t.Errorf("%s = %+v, %v", name, a, err)
		}
	}
	target.want("0", `SELECT COUNT(*) FROM ticket WHERE assignee_id IS NOT NULL`)
}

func TestAMatchedAgentThatIsDisabledGetsNoWork(t *testing.T) {
	source, target := newSource(t), newInstance(t, "target-uid", targetClock)
	ctx := context.Background()
	source.exec(`UPDATE ticket SET assignee_id = 2 WHERE title = 'Second'`)
	target.exec(`INSERT INTO account (id, name, name_skeleton, kind, state, disabled_at, disabled_reason, created_at) VALUES (5, 'robot', 'robot', 'agent', 'disabled', 1, 'unused', 1)`)
	if _, err := target.load(source.export("")); err != nil {
		t.Fatal(err)
	}
	target.want("0", `SELECT COUNT(*) FROM ticket WHERE assignee_id IS NOT NULL`)
	target.want("Unassigned robot (agent): account disabled", `SELECT message FROM activity WHERE message LIKE 'Unassigned%'`)
	target.want("1", `SELECT COUNT(*) FROM claim WHERE account_id = 5`)
	if _, err := claim.NewStaleReleaser(target.st, target.p).Run(ctx, targetClock+3600001); err != nil {
		t.Fatal(err)
	}
	target.want("0", `SELECT COUNT(*) FROM claim WHERE account_id = 5`)
	target.want("ready", `SELECT stage FROM ticket WHERE title LIKE 'First%'`)
}

func TestIDsOfRemovedItemsAreNotUsedAgain(t *testing.T) {
	ctx := context.Background()
	link := func(n int) ticket.NewLink {
		return ticket.NewLink{Kind: "url", Value: fmt.Sprintf("https://example.com/%d", n)}
	}
	for name, change := range map[string]func(source *instance, dir string) (subtask, link int64){
		"counter": func(*instance, string) (int64, int64) { return 2, 2 },
		"ID that nothing shows": func(source *instance, dir string) (int64, int64) {
			changeManifest(source.t, dir, func(m *Manifest) { m.LastIDs = map[string]int64{"subtask": 40, "ticket_link": 50} })
			return 40, 50
		},
		"counter behind the history": func(source *instance, dir string) (int64, int64) {
			changeManifest(source.t, dir, func(m *Manifest) { m.LastIDs = map[string]int64{"subtask": 0, "ticket_link": 0} })
			return 2, 2
		},
	} {
		for _, used := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, used %v", name, used), func(t *testing.T) {
				source, target := newSource(t), newInstance(t, "target-uid", targetClock)
				sub := must[ticket.Subtask](source)(source.tickets.AddSubtask(ctx, by(source.alice), "GJ-2", ticket.SubtaskText{Text: "Removed"}, nil))
				must[ticket.Subtask](source)(source.tickets.RemoveSubtask(ctx, by(source.alice), sub.ID))
				l := must[ticket.Link](source)(source.tickets.AddLink(ctx, by(source.alice), "GJ-2", link(1)))
				must[ticket.Link](source)(source.tickets.RemoveLink(ctx, by(source.alice), l.ID))
				if sub.ID != 2 || l.ID != 2 {
					t.Fatalf("removed subtask %d and link %d, want 2 and 2", sub.ID, l.ID)
				}
				offset := int64(0)
				if used {
					offset = 7
					target.exec(`DELETE FROM sqlite_sequence WHERE name IN ('subtask', 'ticket_link')`)
					target.exec(`INSERT INTO sqlite_sequence (name, seq) VALUES ('subtask', 7), ('ticket_link', 7)`)
				}
				dir := source.export("GJ")
				lastSubtask, lastLink := change(source, dir)
				if _, err := target.load(dir); err != nil {
					t.Fatal(err)
				}
				next := must[ticket.Subtask](target)(target.tickets.AddSubtask(ctx, by(source.alice), "GJ-3", ticket.SubtaskText{Text: "Next"}, nil))
				nextLink := must[ticket.Link](target)(target.tickets.AddLink(ctx, by(source.alice), "GJ-3", link(2)))
				if next.ID != offset+lastSubtask+1 || nextLink.ID != offset+lastLink+1 {
					t.Errorf("the next subtask is %d and the next link %d, want %d and %d", next.ID, nextLink.ID, offset+lastSubtask+1, offset+lastLink+1)
				}
			})
		}
	}
}

func TestARunningInstanceMustBeInMaintenanceMode(t *testing.T) {
	source, target := newSource(t), newInstance(t, "target-uid", targetClock)
	dir := source.export("")
	opts := ImportOptions{NeedsMaintenance: true}
	before := target.dump()
	if _, err := Read(context.Background(), target.st, target.p, dir, opts); !errors.Is(err, ErrNotInMaintenance) || target.dump() != before {
		t.Errorf("Read = %v, want ErrNotInMaintenance and no change", err)
	}
	target.exec(`UPDATE instance SET maintenance = 1`)
	if _, err := Read(context.Background(), target.st, target.p, dir, opts); err != nil {
		t.Errorf("Read in maintenance mode = %v", err)
	}
}

func TestExportRefusals(t *testing.T) {
	source := newSource(t)
	ctx := context.Background()
	full := t.TempDir()
	writeFile(t, full, "mine.txt", "mine")
	if _, err := Write(ctx, source.st, full, Options{}); contract.CodeOf(err) != contract.InvalidInput {
		t.Errorf("a folder with files: %v", err)
	}
	if got := readFile(t, full, "mine.txt"); got != "mine" {
		t.Errorf("the file became %q", got)
	}
	missing := filepath.Join(t.TempDir(), "out")
	if _, err := Write(ctx, source.st, missing, Options{Board: "NONE"}); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("an unknown board: %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed export left its folder: %v", err)
	}
	empty := t.TempDir()
	source.exec(`UPDATE board SET name = CAST(x'ff' AS TEXT) WHERE key = 'ZOO'`)
	if _, err := Write(ctx, source.st, empty, Options{}); err == nil || !strings.Contains(err.Error(), "board.name") {
		t.Errorf("text that is not UTF-8: %v", err)
	}
	if entries, err := os.ReadDir(empty); err != nil || len(entries) != 0 {
		t.Errorf("a failed export left %d files, %v", len(entries), err)
	}
}

func TestTheManifestDescribesTheExport(t *testing.T) {
	source := newSource(t)
	var m Manifest
	if err := json.Unmarshal([]byte(readFile(t, source.export(""), ManifestFileName)), &m); err != nil {
		t.Fatal(err)
	}
	if m.Format != FormatName || m.FormatVersion != 1 || m.AppVersion != "test" || m.Scope != ScopeInstance || !slices.Equal(m.Boards, []string{"GJ", "ZOO"}) ||
		m.Instance != (ManifestInstance{UID: "source-uid", Name: "Home", ClockITime: sourceClock}) {
		t.Errorf("manifest = %+v", m)
	}
}

func TestAnExportWithAnIDAboveTheLimitIsRefused(t *testing.T) {
	lastID := func(table string, id int64) func(*instance) {
		return func(i *instance) { i.exec(`UPDATE sqlite_sequence SET seq = ? WHERE name = ?`, id, table) }
	}
	comment := func(id int64) func(*instance) {
		return func(i *instance) {
			i.exec(`INSERT INTO comment (id, ticket_id, account_id, body_blob, created_at) SELECT ?, ticket_id, account_id, body_blob, created_at FROM comment WHERE id = 1`, id)
		}
	}
	history := func(id int64) func(*instance) {
		return func(i *instance) {
			i.exec(`INSERT INTO activity (board_id, ticket_id, at, actor_id, interface, action, field, new_value) SELECT board_id, ticket_id, at, actor_id, interface, action, field, json_object('id', ?) FROM activity WHERE field = 'comment' AND redacted_at IS NULL LIMIT 1`, id)
		}
	}
	pullRequest := func(id int64) func(*instance) {
		return func(i *instance) {
			i.exec(`PRAGMA foreign_keys = OFF`)
			i.exec(`UPDATE ticket_link SET pull_request_id = ?`, id)
			i.exec(`UPDATE pull_request SET id = ?`, id)
		}
	}
	for name, c := range map[string]struct {
		change func(id int64) func(*instance)
		reason string
	}{
		"last ID of a subtask": {func(id int64) func(*instance) { return lastID("subtask", id) }, "the last ID of subtask is 281474976710657"},
		"last ID of a link":    {func(id int64) func(*instance) { return lastID("ticket_link", id) }, "the last ID of ticket_link is 281474976710657"},
		"row":                  {comment, "comment has the ID 281474976710657"},
		"reference":            {pullRequest, "names the ID 281474976710657 of pull_request"},
		"history value":        {history, "names an ID of comment that is not from 1 to 281474976710656"},
	} {
		for _, board := range []string{"", "GJ"} {
			t.Run(name+" "+board, func(t *testing.T) {
				source, target := newSource(t), newInstance(t, "target-uid", targetClock)
				c.change(maxID)(source)
				if _, err := target.load(source.export(board)); err != nil {
					t.Errorf("an ID at the limit: %v", err)
				}

				source = newSource(t)
				c.change(maxID + 1)(source)
				missing, empty := filepath.Join(t.TempDir(), "out"), t.TempDir()
				for _, dir := range []string{missing, empty} {
					_, err := Write(context.Background(), source.st, dir, Options{Board: board, AppVersion: "test", Now: source.now})
					if contract.CodeOf(err) != contract.InvalidInput || !strings.Contains(err.Error(), c.reason) {
						t.Errorf("Write = %v, want %q", err, c.reason)
					}
				}
				if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the refused export left its folder: %v", err)
				}
				if entries, err := os.ReadDir(empty); err != nil || len(entries) != 0 {
					t.Errorf("the refused export left %d files, %v", len(entries), err)
				}
			})
		}
	}
}
