package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	testSecret = "ghp_" + "abcdefghijklmnopqrstuvwxyzABCDEF0123"
	confirmed  = `<input type="hidden" name="confirm" value="1">`
)

func (f *fixture) as(p auth.Principal) ticket.Actor {
	return ticket.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceCLI}}
}

func (f *fixture) join(id int64, name string, kind auth.Kind) auth.Principal {
	f.t.Helper()
	f.exec(`INSERT OR IGNORE INTO account (id, name, name_skeleton, kind, created_at) VALUES (?, ?, ?, ?, 1)`, id, name, name, string(kind))
	f.exec(`INSERT OR IGNORE INTO board_member (board_id, account_id, added_at) VALUES (1, ?, 1)`, id)
	return auth.Principal{AccountID: id, Kind: kind, Name: name, Scope: auth.ScopeFull}
}

func (f *fixture) bob() auth.Principal {
	return f.join(2, "bob", auth.KindHuman)
}

func (f *fixture) robot() auth.Principal {
	return f.join(3, "robot", auth.KindAgent)
}

func (f *fixture) newTicket(title string, column ticket.Column) ticket.Ticket {
	f.t.Helper()
	return must(f, func(ctx context.Context) (ticket.Ticket, error) {
		return f.tickets.Create(ctx, f.as(f.alice()), "GJ", ticket.Fields{Title: title, Column: string(column)})
	})
}

func must[T any](f *fixture, do func(ctx context.Context) (T, error)) T {
	f.t.Helper()
	out, err := do(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) show(ref string) ticket.Ticket {
	f.t.Helper()
	return must(f, func(ctx context.Context) (ticket.Ticket, error) { return f.tickets.Show(ctx, 1, ref) })
}

func (f *fixture) claimBy(p auth.Principal, ref string) {
	f.t.Helper()
	must(f, func(ctx context.Context) (claim.Claimed, error) {
		return f.claims.Claim(ctx, f.as(p), ref, claim.Options{})
	})
}

func (f *fixture) edit(p auth.Principal, ref string, patch ticket.Patch) {
	f.t.Helper()
	revision := f.show(ref).Revision
	must(f, func(ctx context.Context) (ticket.Ticket, error) {
		return f.tickets.Edit(ctx, f.as(p), ref, patch, revision)
	})
}

func (f *fixture) comment(p auth.Principal, ref, body string) ticket.Comment {
	f.t.Helper()
	return must(f, func(ctx context.Context) (ticket.Comment, error) {
		return f.tickets.AddComment(ctx, f.as(p), ref, ticket.CommentText{Body: body})
	})
}

func (f *fixture) submit(path string, form url.Values) answer {
	f.t.Helper()
	f.keys++
	return f.post(path, form, fmt.Sprintf("key-%d", f.keys))
}

func (f *fixture) fullTicket() ticket.Ticket {
	f.t.Helper()
	ctx, alice := context.Background(), f.as(f.alice())
	if _, err := f.models.MergeBuiltin(ctx); err != nil {
		f.t.Fatal(err)
	}
	blocker := f.newTicket("Blocker <script>x</script>", ticket.Backlog)
	waiting := f.newTicket("Waiting", ticket.Backlog)
	tk := f.newTicket("Full <script>x</script>", ticket.Ready)
	agent, model, assignee := "claude", "claude-opus-5-5", "alice"
	description := "# Plan\n\n| a |\n|:-:|\n| 1 |\n\n<script>alert(1)</script>\n\n[site](https://example.com) [bad](javascript:x)"
	f.edit(f.alice(), tk.Ref, ticket.Patch{Description: &description, AIAgent: &agent, AIModel: &model, Assignee: &assignee})
	for _, do := range []func() error{
		func() error {
			_, err := f.tickets.AddLabel(ctx, alice, tk.Ref, ticket.LabelName{Name: "<b>ui"})
			return err
		},
		func() error {
			_, err := f.tickets.AddSubtask(ctx, alice, tk.Ref, ticket.SubtaskText{Text: "First <i>"}, nil)
			return err
		},
		func() error {
			_, err := f.tickets.AddSubtask(ctx, alice, tk.Ref, ticket.SubtaskText{Text: "Second"}, nil)
			return err
		},
		func() error {
			_, err := f.tickets.AddLink(ctx, alice, tk.Ref, ticket.NewLink{Kind: "pr", Value: "https://github.com/acme/app/pull/7"})
			return err
		},
		func() error {
			_, err := f.tickets.AddLink(ctx, alice, tk.Ref, ticket.NewLink{Kind: "branch", Value: "feat/x"})
			return err
		},
		func() error { _, err := f.tickets.AddDependency(ctx, alice, tk.Ref, blocker.Ref); return err },
		func() error { _, err := f.tickets.AddDependency(ctx, alice, waiting.Ref, tk.Ref); return err },
	} {
		if err := do(); err != nil {
			f.t.Fatal(err)
		}
	}
	f.comment(f.alice(), tk.Ref, "Mine <script>y</script>")
	removed := f.comment(f.robot(), tk.Ref, "Oops")
	if _, err := f.tickets.RemoveComment(ctx, alice, removed.ID); err != nil {
		f.t.Fatal(err)
	}
	f.exec(`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, 1, 3, 'Login', 1, 1), (9, 1, 4, 'Search', 1, 1)`)
	f.exec(`UPDATE ticket SET epic_id = 8, attention = 1, attention_reason = 'Went stale' WHERE id = ?`, tk.ID)
	return f.show(tk.Ref)
}

func TestTicketPageShowsEverything(t *testing.T) {
	f := newFixture(t)
	tk := f.fullTicket()
	got := f.get("/tickets/" + strings.ToLower(tk.Ref))
	wantText(t, "page", got, http.StatusOK, []string{
		"<title>GJ-45 · Full &lt;script&gt;x&lt;/script&gt; · JobBoard</title>", "<h1>Full &lt;script&gt;x&lt;/script&gt;</h1>",
		`data-live-stream="/api/v1/boards/GJ/events"`, `<a href="/boards/GJ">Board GJ</a> / GJ-45`,
		"<h1>Plan</h1>", `<th align="center">a</th>`, `<a href="https://example.com" rel="noopener noreferrer nofollow">site</a>`, "&lt;script&gt;alert(1)&lt;/script&gt;",
		`<span class="mark mark-blocked">Blocked</span>`, "Needs attention", "<p>Went stale</p>", "Clear the attention flag",
		"GJ-E3 Login", "Asks for Claude", "<code>none yet</code> → <code>main</code>",
		"&lt;b&gt;ui", "0 of 2 done", "First &lt;i&gt;", `<a href="https://github.com/acme/app/pull/7" rel="noopener noreferrer">acme/app PR #7</a>`, "Branch <code>feat/x</code>",
		`<a href="/tickets/GJ-43">GJ-43</a> Blocker &lt;script&gt;x&lt;/script&gt;`, "<h3>Blocks</h3>", `<a href="/tickets/GJ-44">GJ-44</a> Waiting`,
		"Mine &lt;script&gt;y&lt;/script&gt;", "by robot, ", "removed by alice on ",
		"alice (human)</td><td>command line</td>", "robot (agent)</td>",
	}, []string{"Oops", "<script>", `href="javascript`, `id="ticket-claim"`})
	if strings.Count(got.body, "<html") != 1 {
		t.Error("not one whole page")
	}
}

func TestTicketPageOfOthers(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO ticket (id, board_id, number, title, rank, created_at, updated_at) VALUES (90, 2, 1, 'Hidden', 'a0', 1, 1)`)
	for path, status := range map[string]int{
		"/tickets/SEC-1":                 http.StatusNotFound,
		"/tickets/GJ-999":                http.StatusNotFound,
		"/tickets/nonsense":              http.StatusBadRequest,
		"/tickets/SEC-1/parts/title":     http.StatusNotFound,
		"/tickets/GJ-42/parts/x":         http.StatusNotFound,
		"/tickets/SEC-1/dialogs/close":   http.StatusNotFound,
		"/tickets/GJ-42/dialogs/x":       http.StatusNotFound,
		"/tickets/GJ-42/dialogs/comment": http.StatusNotFound,
		"/tickets/GJ-42/dialogs/subtask": http.StatusNotFound,
	} {
		wantText(t, path, f.get(path), status, nil, []string{"Hidden"})
	}
	wantText(t, "write", f.submit("/tickets/SEC-1/close", nil), http.StatusNotFound, nil, []string{"Hidden"})
	wantText(t, "bad item", f.submit("/tickets/GJ-42/links/x/remove", nil), http.StatusNotFound, nil, nil)
}

func TestTicketPartsAreFragments(t *testing.T) {
	f := newFixture(t)
	tk := f.fullTicket()
	for _, part := range ticketParts {
		got := f.get("/tickets/"+tk.Ref+"/parts/"+part, "HX-Request", "true")
		wantText(t, part, got, http.StatusOK, []string{`id="ticket-` + part + `"`, `data-live-src="/tickets/` + tk.Ref + `/parts/` + part, fmt.Sprintf(`data-live-ticket="%d"`, tk.ID)}, []string{"<html", "hx-swap-oob"})
	}
	for _, part := range []string{partTitle, partDescription, partDetails} {
		got := f.get("/tickets/"+tk.Ref+"/parts/"+part+"?edit=1", "HX-Request", "true")
		wantText(t, "edit "+part, got, http.StatusOK, []string{`<form id="ticket-` + part + `"`, "autofocus", "/parts/" + part + "?focus=1"}, []string{"data-live-src"})
		wantText(t, "cancel "+part, f.get("/tickets/"+tk.Ref+"/parts/"+part+"?focus=1"), http.StatusOK, []string{`edit" type="button"`, "autofocus"}, []string{"<form"})
	}
	wantText(t, "status", f.get("/tickets/"+tk.Ref+"/parts/status"), http.StatusOK, []string{`data-live-also="GJ-43 GJ-44"`}, nil)
	wantText(t, "dependencies", f.get("/tickets/"+tk.Ref+"/parts/dependencies"), http.StatusOK, []string{`data-live-also="GJ-45 GJ-43 GJ-44"`}, nil)
}

func TestTicketTextEdits(t *testing.T) {
	f := newFixture(t)
	revision := fmt.Sprint(f.show("GJ-42").Revision)
	saved := f.submit("/tickets/GJ-42/title", url.Values{"title": {"Better"}, "revision": {revision}})
	wantText(t, "title", saved, http.StatusOK, []string{"<h1>Better</h1>", "autofocus"}, []string{"<form"})
	revision = fmt.Sprint(f.show("GJ-42").Revision)
	wantText(t, "description", f.submit("/tickets/GJ-42/description", url.Values{"description": {"one\r\ntwo"}, "revision": {revision}}), http.StatusOK, []string{"<p>one\ntwo</p>"}, nil)
	if got := f.show("GJ-42"); got.Description != "one\ntwo" || got.Title != "Better" {
		t.Errorf("saved %q, %q", got.Title, got.Description)
	}
	empty := f.submit("/tickets/GJ-42/title", url.Values{"title": {" "}, "revision": {"3"}})
	if empty.status != http.StatusBadRequest || !strings.HasPrefix(empty.header.Get("Content-Type"), "text/plain") {
		t.Errorf("empty title: status %d type %q", empty.status, empty.header.Get("Content-Type"))
	}
	var via string
	if err := f.store.Task.Reader.QueryRow(`SELECT interface FROM activity WHERE ticket_id = 10 ORDER BY id DESC LIMIT 1`).Scan(&via); err != nil || via != "web" {
		t.Errorf("interface %q, %v", via, err)
	}
}

func wantDialog(t *testing.T, name string, got answer, wanted ...string) {
	t.Helper()
	wantText(t, name, got, http.StatusOK, append(wanted, "<dialog", "data-modal"), nil)
	if got.header.Get("HX-Retarget") != "#ticket-confirm" || got.header.Get("HX-Reswap") != "innerHTML" {
		t.Errorf("%s: retarget %q reswap %q", name, got.header.Get("HX-Retarget"), got.header.Get("HX-Reswap"))
	}
}

func TestTicketEditConflict(t *testing.T) {
	f := newFixture(t)
	old := "intro\nold\nend"
	f.edit(f.alice(), "GJ-42", ticket.Patch{Description: &old})
	stale := fmt.Sprint(f.show("GJ-42").Revision)
	theirs := "intro\ntheirs\nend"
	f.edit(f.bob(), "GJ-42", ticket.Patch{Description: &theirs})
	current := fmt.Sprint(f.show("GJ-42").Revision)

	form := url.Values{"description": {"intro\r\nmine\r\nend"}, "revision": {stale}}
	wantDialog(t, "conflict", f.submit("/tickets/GJ-42/description", form),
		"Changed by bob: reload or overwrite?", "<del>- theirs\n</del>", "<ins>+ mine\n</ins>", "<span>  intro\n</span>",
		`hx-post="/tickets/GJ-42/description" hx-target="#ticket-description"`, `hx-get="/tickets/GJ-42/parts/description?focus=1"`,
		`<input type="hidden" name="revision" value="`+current+`">`, "<input type=\"hidden\" name=\"description\" value=\"intro\nmine\nend\">")
	if got := f.show("GJ-42").Description; got != theirs {
		t.Fatalf("the refused edit saved %q", got)
	}
	form.Set("revision", current)
	wantText(t, "overwrite", f.submit("/tickets/GJ-42/description", form), http.StatusOK, []string{"mine"}, []string{"<dialog"})
	if got := f.show("GJ-42").Description; got != "intro\nmine\nend" {
		t.Errorf("overwritten with %q", got)
	}
	wantDialog(t, "title", f.submit("/tickets/GJ-42/title", url.Values{"title": {"Answer"}, "revision": {stale}}), "already the same as yours")
}

func TestTicketConflictNamesWhoChangedTheText(t *testing.T) {
	f := newFixture(t)
	mine, theirs := "mine", "theirs"
	f.edit(f.alice(), "GJ-42", ticket.Patch{Description: &mine})
	was := regexp.MustCompile(`name="was_description" value="([0-9a-f]{64})"`).FindStringSubmatch(f.get("/tickets/GJ-42/parts/description?edit=1").body)
	if was == nil {
		t.Fatal("the form does not carry the mark of its text")
	}
	form := url.Values{"description": {"new"}, "revision": {fmt.Sprint(f.show("GJ-42").Revision)}, "was_description": {was[1]}}

	f.submit("/tickets/GJ-42/labels", url.Values{"label": {"one"}})
	got := f.submit("/tickets/GJ-42/description", form)
	wantDialog(t, "other change", got, "GJ-42 changed, but not its description: reload or overwrite?", "Nobody changed the description.")
	wantText(t, "other change", got, http.StatusOK, nil, []string{"Changed by"})

	f.edit(f.bob(), "GJ-42", ticket.Patch{Description: &theirs})
	f.submit("/tickets/GJ-42/labels", url.Values{"label": {"two"}})
	wantDialog(t, "text change", f.submit("/tickets/GJ-42/description", form), "Changed by bob: reload or overwrite?", "The description of GJ-42 changed on", "<del>- theirs", `name="was_description" value="`+textMark(theirs)+`"`)
}

func TestTicketConflictIgnoresLineEnds(t *testing.T) {
	f := newFixture(t)
	windows := "one\r\ntwo\r\nthree"
	f.edit(f.bob(), "GJ-42", ticket.Patch{Description: &windows})
	got := f.submit("/tickets/GJ-42/description", url.Values{"description": {"one\r\n2\r\nthree"}, "revision": {"1"}})
	wantDialog(t, "conflict", got, "<span>  one\n</span><del>- two\n</del><ins>+ 2\n</ins><span>  three\n</span>")
}

func TestRefusedEpicTellsThatTheOtherDetailsAreSaved(t *testing.T) {
	f := newFixture(t)
	form := url.Values{"was_priority": {"medium"}, "priority": {"low"}, "was_epic": {""}, "epic": {"GJ-E99"}}
	wantText(t, "both", f.submit("/tickets/GJ-42/details", form), http.StatusBadRequest, []string{"The other details are saved, but not the epic: ", "board GJ has no epic GJ-E99"}, nil)
	if got := f.show("GJ-42").Priority; got != ticket.Low {
		t.Errorf("priority %s, want low", got)
	}
	form.Del("priority")
	wantText(t, "only the epic", f.submit("/tickets/GJ-42/details", form), http.StatusBadRequest, []string{"board GJ has no epic GJ-E99"}, []string{"are saved"})
}

func TestTicketPossibleSecretNeedsConfirmation(t *testing.T) {
	f := newFixture(t)
	f.newTicket("Other", ticket.Backlog)
	own := f.comment(f.alice(), "GJ-42", "fine")
	item := must(f, func(ctx context.Context) (ticket.Subtask, error) {
		return f.tickets.AddSubtask(ctx, f.as(f.alice()), "GJ-42", ticket.SubtaskText{Text: "fine"}, nil)
	})
	for _, c := range []struct {
		path, target string
		form         url.Values
	}{
		{"title", "#ticket-title", url.Values{"title": {testSecret}}},
		{"description", "#ticket-description", url.Values{"description": {"a\n" + testSecret}}},
		{"comments", "#ticket-comments", url.Values{"comment": {testSecret}}},
		{fmt.Sprintf("comments/%d/text", own.ID), "#ticket-comments", url.Values{"comment": {testSecret}, "revision": {"1"}}},
		{"subtasks", "#ticket-subtasks", url.Values{"subtask": {testSecret}}},
		{fmt.Sprintf("subtasks/%d/text", item.ID), "#ticket-subtasks", url.Values{"subtask": {testSecret}}},
		{"labels", "#ticket-labels", url.Values{"label": {testSecret}}},
		{"links", "#ticket-links", url.Values{"kind": {"url"}, "link": {"https://example.com/" + testSecret}}},
		{"close", "#ticket-status", url.Values{"reason": {testSecret}}},
	} {
		if !c.form.Has("revision") {
			c.form.Set("revision", fmt.Sprint(f.show("GJ-42").Revision))
		}
		path := "/tickets/GJ-42/" + c.path
		wantDialog(t, c.path, f.submit(path, c.form), "Possible secret", "Save it anyway", confirmed, `hx-post="`+path+`" hx-target="`+c.target+`"`, testSecret)
		c.form.Set("confirm", "1")
		wantText(t, c.path+" confirmed", f.submit(path, c.form), http.StatusOK, []string{`id="` + c.target[1:] + `"`, testSecret}, []string{"<dialog"})
	}
}

func TestTicketDetailsSaveOnlyWhatChanged(t *testing.T) {
	f := newFixture(t)
	tk := f.fullTicket()
	path := "/tickets/" + tk.Ref
	wantText(t, "form", f.get(path+"/parts/details?edit=1"), http.StatusOK, []string{
		`<option value="medium" selected>Medium</option>`, `<option value="claude/claude-opus-5-5" selected>`, `<option value="GJ-E4">Search</option>`, `name="was_epic" value="GJ-E3"`,
	}, nil)
	high := "high"
	f.edit(f.bob(), tk.Ref, ticket.Patch{Priority: &high})
	form := url.Values{
		"was_priority": {"medium"}, "priority": {"medium"},
		"was_assignee": {"alice"}, "assignee": {"bob"},
		"was_epic": {"GJ-E3"}, "epic": {"GJ-E4"},
		"was_ai": {"claude/claude-opus-5-5"}, "ai": {"claude"},
		"was_branch": {""}, "branch": {"feat/y"},
		"was_base_branch": {"main"}, "base_branch": {"main"},
	}
	wantText(t, "saved", f.submit(path+"/details", form), http.StatusOK, []string{"bob", "GJ-E4 Search", "feat/y"}, []string{"<form"})
	got := f.show(tk.Ref)
	if got.Priority != ticket.High || got.Assignee != "bob" || got.Epic.Number != 4 || got.AIAgent.Key != "claude" || got.AIModel != nil || got.Branch != "feat/y" {
		t.Errorf("saved %+v", got)
	}
	revision := got.Revision
	wantText(t, "nothing changed", f.submit(path+"/details", url.Values{"was_priority": {"high"}, "priority": {"high"}}), http.StatusOK, nil, nil)
	if got := f.show(tk.Ref).Revision; got != revision {
		t.Errorf("an unchanged form made revision %d of %d", got, revision)
	}
	form = url.Values{"was_epic": {"GJ-E4"}, "epic": {""}, "was_ai": {"claude"}, "ai": {""}, "was_assignee": {"bob"}, "assignee": {""}}
	wantText(t, "cleared", f.submit(path+"/details", form), http.StatusOK, []string{"Nobody", "No request"}, nil)
	wantText(t, "unknown assignee", f.submit(path+"/details", url.Values{"was_assignee": {""}, "assignee": {"nemo"}}), http.StatusBadRequest, []string{"nemo"}, nil)
}

func TestTicketLists(t *testing.T) {
	f := newFixture(t)
	other := f.newTicket("Other", ticket.Backlog)
	fresh := `hx-swap-oob="true"`
	wantText(t, "add label", f.submit("/tickets/GJ-42/labels", url.Values{"label": {"ui"}}), http.StatusOK, []string{"<li>ui", fresh}, nil)
	wantText(t, "remove label", f.submit("/tickets/GJ-42/labels/remove", url.Values{"label": {"ui"}}), http.StatusOK, []string{"No labels."}, []string{"<li>"})

	f.submit("/tickets/GJ-42/subtasks", url.Values{"subtask": {"one"}})
	wantText(t, "add subtasks", f.submit("/tickets/GJ-42/subtasks", url.Values{"subtask": {"two"}}), http.StatusOK, []string{"0 of 2 done", `maxlength="500"`, fresh}, nil)
	items := f.show("GJ-42").Subtasks.Items
	first, second := fmt.Sprintf("/tickets/GJ-42/subtasks/%d/", items[0].ID), fmt.Sprintf("/tickets/GJ-42/subtasks/%d/", items[1].ID)
	wantText(t, "check", f.submit(first+"done", url.Values{"done": {"1"}}), http.StatusOK, []string{"1 of 2 done", `aria-checked="true"`, "<s>one</s>"}, nil)
	wantText(t, "uncheck", f.submit(first+"done", url.Values{"done": {"0"}}), http.StatusOK, []string{"0 of 2 done"}, []string{`aria-checked="true"`})
	wantText(t, "dialog", f.get(fmt.Sprintf("/tickets/GJ-42/dialogs/subtask?item=%d", items[0].ID)), http.StatusOK, []string{`value="one"`, `maxlength="500"`, "data-modal"}, nil)
	wantText(t, "reword", f.submit(first+"text", url.Values{"subtask": {"uno"}}), http.StatusOK, []string{"uno"}, []string{">one<"})
	wantText(t, "place", f.submit(second+"place", url.Values{"before": {fmt.Sprint(items[0].ID)}}), http.StatusOK, nil, nil)
	if got := f.show("GJ-42").Subtasks.Items; got[0].Text != "two" || got[1].Text != "uno" {
		t.Errorf("order %+v", got)
	}
	wantText(t, "place nowhere", f.submit(second+"place", nil), http.StatusBadRequest, nil, nil)
	wantText(t, "remove subtask", f.submit(first+"remove", nil), http.StatusOK, []string{"two"}, []string{"uno"})

	wantText(t, "bad link", f.submit("/tickets/GJ-42/links", url.Values{"kind": {"url"}, "link": {"javascript:alert(1)"}}), http.StatusBadRequest, nil, nil)
	wantText(t, "add link", f.submit("/tickets/GJ-42/links", url.Values{"kind": {"url"}, "link": {"https://example.com/a"}}), http.StatusOK, []string{`<a href="https://example.com/a" rel="noopener noreferrer">`, fresh}, nil)
	wantText(t, "remove link", f.submit(fmt.Sprintf("/tickets/GJ-42/links/%d/remove", f.show("GJ-42").Links[0].ID), nil), http.StatusOK, []string{"No links."}, nil)

	wantText(t, "add blocker", f.submit("/tickets/GJ-42/blockers", url.Values{"blocker": {other.Ref}}), http.StatusOK, []string{`href="/tickets/GJ-43"`, "mark-blocked", fresh}, nil)
	wantText(t, "cycle", f.submit("/tickets/GJ-43/blockers", url.Values{"blocker": {"GJ-42"}}), http.StatusConflict, []string{"cycle"}, nil)
	wantText(t, "remove blocker", f.submit("/tickets/GJ-42/blockers/GJ-43/remove", nil), http.StatusOK, []string{"Blocked by nothing."}, nil)
}

func TestTicketComments(t *testing.T) {
	f := newFixture(t)
	theirs := f.comment(f.bob(), "GJ-42", "From bob")
	wantText(t, "add", f.submit("/tickets/GJ-42/comments", url.Values{"comment": {"**Hello**"}}), http.StatusOK, []string{"<strong>Hello</strong>", "From bob", `<form id="ticket-comment-form"`, `hx-swap-oob="true"`}, nil)
	talk := must(f, func(ctx context.Context) (ticket.CommentPage, error) {
		return f.tickets.ListComments(ctx, 1, "GJ-42", ticket.Page{})
	})
	mine := talk.Comments[1]
	list := f.get("/tickets/GJ-42/parts/comments")
	wantText(t, "tools", list, http.StatusOK, []string{fmt.Sprintf(`id="comment-%d-edit"`, mine.ID), fmt.Sprintf("/comments/%d/remove", theirs.ID)}, []string{fmt.Sprintf(`id="comment-%d-edit"`, theirs.ID)})
	wantText(t, "dialog", f.get(fmt.Sprintf("/tickets/GJ-42/dialogs/comment?item=%d", mine.ID)), http.StatusOK, []string{"**Hello**</textarea>", `name="revision" value="1"`}, nil)
	path := fmt.Sprintf("/tickets/GJ-42/comments/%d/", mine.ID)
	wantText(t, "edit", f.submit(path+"text", url.Values{"comment": {"Second"}, "revision": {"1"}}), http.StatusOK, []string{"Second", "edited"}, []string{"Hello"})
	wantDialog(t, "conflict", f.submit(path+"text", url.Values{"comment": {"Third"}, "revision": {"1"}}), "Changed by alice", "<del>- Second", "<ins>+ Third", `name="revision" value="2"`, fmt.Sprintf(`hx-get="/tickets/GJ-42/parts/comments?focus=1&amp;through=%d"`, mine.ID))
	wantText(t, "not mine", f.submit(fmt.Sprintf("/tickets/GJ-42/comments/%d/text", theirs.ID), url.Values{"comment": {"x"}, "revision": {"1"}}), http.StatusForbidden, nil, nil)
	wantText(t, "remove", f.submit(fmt.Sprintf("/tickets/GJ-42/comments/%d/remove", theirs.ID), nil), http.StatusOK, []string{"by bob", "removed by alice"}, []string{"From bob"})
}

func TestRedactedCommentShowsItsTombstone(t *testing.T) {
	f := newFixture(t)
	c := f.comment(f.alice(), "GJ-42", "token")
	f.exec(`UPDATE comment SET redacted_at = 5, redacted_by = 1, redaction_reason = 'leaked' WHERE id = ?`, c.ID)
	wantText(t, "redacted", f.get("/tickets/GJ-42/parts/comments"), http.StatusOK, []string{"redacted by alice, reason: leaked"}, []string{"-edit", "/remove"})
}

func TestTicketCommentsAndHistoryInSteps(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO text_blob (hash, content, created_at) VALUES (zeroblob(32), 'many', 1)`)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 250) INSERT INTO comment (id, ticket_id, account_id, body_blob, created_at) SELECT i, 10, 1, zeroblob(32), i FROM n`)
	wantText(t, "first", f.get("/tickets/GJ-42/parts/comments"), http.StatusOK, []string{`id="comment-200"`, "parts/comments?show=400"}, []string{`id="comment-201"`})
	wantText(t, "more", f.get("/tickets/GJ-42/parts/comments?show=400"), http.StatusOK, []string{`id="comment-250"`}, []string{"Show later"})
	wantText(t, "through", f.get("/tickets/GJ-42/parts/comments?through=201"), http.StatusOK, []string{`id="comment-201"`}, nil)
	wantText(t, "added", f.submit("/tickets/GJ-42/comments", url.Values{"comment": {"the newest"}}), http.StatusOK, []string{"the newest"}, []string{"Show later"})
	for i := range 60 {
		f.submit("/tickets/GJ-42/labels", url.Values{"label": {fmt.Sprintf("label%d", i)}})
	}
	wantText(t, "history", f.get("/tickets/GJ-42/parts/history"), http.StatusOK, []string{"label59", "web UI", "parts/history?show=100"}, []string{"the newest", "label3&"})
	wantText(t, "older", f.get("/tickets/GJ-42/parts/history?show=100"), http.StatusOK, []string{"Added comment"}, []string{"Show older"})
}

func TestTicketClaimActions(t *testing.T) {
	f := newFixture(t)
	wantText(t, "open", f.get("/tickets/GJ-42/parts/status"), http.StatusOK, []string{`id="ticket-claim"`, `id="ticket-close"`}, []string{"ticket-release", "ticket-takeover", "ticket-handover", "ticket-approve", "ticket-reopen"})
	wantText(t, "claim", f.submit("/tickets/GJ-42/claim", nil), http.StatusOK, []string{"In Progress", "Claimed by <strong>alice</strong> (human)", "ticket-release", "ticket-handover"}, []string{`id="ticket-claim"`, "ticket-takeover"})
	wantText(t, "claim twice", f.submit("/tickets/GJ-42/claim", nil), http.StatusConflict, []string{"Claimed by alice just now."}, nil)
	wantText(t, "release dialog", f.get("/tickets/GJ-42/dialogs/release"), http.StatusOK, []string{"ends the claim of alice", "data-modal"}, nil)
	wantText(t, "release", f.submit("/tickets/GJ-42/release", url.Values{"to": {"backlog"}}), http.StatusOK, []string{"Backlog", `id="ticket-claim"`}, []string{"Claimed by"})
	wantText(t, "nothing to release", f.submit("/tickets/GJ-42/release", nil), http.StatusConflict, []string{"no claim to release"}, nil)
}

func TestTicketTakeOverWarnsFirst(t *testing.T) {
	f := newFixture(t)
	tk := f.newTicket("Work", ticket.Ready)
	f.claimBy(f.robot(), tk.Ref)
	path := "/tickets/" + tk.Ref
	wantText(t, "status", f.get(path+"/parts/status"), http.StatusOK, []string{"<strong>robot</strong> (agent)", `id="ticket-takeover"`}, nil)
	wantDialog(t, "warning", f.submit(path+"/takeover", nil), "robot is actively working on this, last heartbeat 0 min ago. Take over anyway?", confirmed, `hx-post="`+path+`/takeover" hx-target="#ticket-status"`)
	if got := f.show(tk.Ref); got.Claim.Holder != "robot" {
		t.Fatalf("taken over without confirmation: %+v", got.Claim)
	}
	wantText(t, "confirmed", f.submit(path+"/takeover", url.Values{"confirm": {"1"}}), http.StatusOK, []string{"Claimed by <strong>alice</strong>"}, []string{"<dialog", "ticket-takeover"})
	wantText(t, "history", f.get(path+"/parts/history"), http.StatusOK, []string{"Taken over from robot"}, nil)
}

func TestTicketReviewActions(t *testing.T) {
	f := newFixture(t)
	f.submit("/tickets/GJ-42/claim", nil)
	wantText(t, "hand over", f.submit("/tickets/GJ-42/handover", nil), http.StatusOK, []string{"Review", "Held for review by its author <strong>alice</strong>"}, []string{"ticket-approve", "ticket-request-changes", "ticket-handover"})
	wantText(t, "own ticket", f.submit("/tickets/GJ-42/approve", nil), http.StatusForbidden, []string{"never reviews their own"}, nil)

	tk := f.newTicket("Work", ticket.Ready)
	path := "/tickets/" + tk.Ref
	f.claimBy(f.bob(), tk.Ref)
	f.submit(path+"/handover", nil)
	wantText(t, "reviewer", f.get(path+"/parts/status"), http.StatusOK, []string{"ticket-approve", "ticket-request-changes"}, nil)
	wantText(t, "dialog", f.get(path+"/dialogs/request-changes"), http.StatusOK, []string{"What should change?"}, nil)
	wantText(t, "no comment", f.submit(path+"/request-changes", url.Values{"comment": {""}}), http.StatusBadRequest, nil, nil)
	wantText(t, "request changes", f.submit(path+"/request-changes", url.Values{"comment": {"Add tests"}}), http.StatusOK, []string{"In Progress", "Claimed by <strong>bob</strong>"}, nil)
	wantText(t, "comment", f.get(path+"/parts/comments"), http.StatusOK, []string{"Add tests"}, nil)
	f.submit(path+"/handover", nil)
	wantText(t, "approve", f.submit(path+"/approve", nil), http.StatusOK, []string{"Done"}, []string{"ticket-approve"})
}

func TestTicketCloseAndReopen(t *testing.T) {
	f := newFixture(t)
	wantText(t, "dialog", f.get("/tickets/GJ-42/dialogs/close"), http.StatusOK, []string{`name="reason"`}, nil)
	wantText(t, "close", f.submit("/tickets/GJ-42/close", url.Values{"reason": {"duplicate"}}), http.StatusOK, []string{"Closed by <strong>alice</strong>", ": duplicate", "ticket-reopen"}, []string{`id="ticket-close"`, `id="ticket-claim"`})
	wantText(t, "reopen dialog", f.get("/tickets/GJ-42/dialogs/reopen"), http.StatusOK, []string{`value="ready"`}, nil)
	wantText(t, "reopen", f.submit("/tickets/GJ-42/reopen", url.Values{"to": {"ready"}}), http.StatusOK, []string{"Ready", `id="ticket-close"`}, []string{"duplicate"})
}

func TestTicketAttentionIsCleared(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE ticket SET attention = 1, attention_reason = 'Went stale' WHERE id = 10`)
	wantText(t, "flagged", f.get("/tickets/GJ-42/parts/status"), http.StatusOK, []string{"Went stale", "Clear the attention flag"}, nil)
	wantText(t, "cleared", f.submit("/tickets/GJ-42/attention/clear", nil), http.StatusOK, nil, []string{"Went stale", "attention flag"})
}

func TestHistoryValue(t *testing.T) {
	for raw, want := range map[string]string{
		"":                             "",
		"null":                         "",
		`"high"`:                       "high",
		`true`:                         "true",
		`{"id":1,"body":{"blob":"x"}}`: "",
		`{"id":1,"text":"One","done":true,"position":"a0"}`: "done: true, One",
		`{"id":2,"kind":"branch","value":"feat/x"}`:         "kind: branch, feat/x",
	} {
		if got := historyValue(json.RawMessage(raw)); got != want {
			t.Errorf("%s = %q, want %q", raw, got, want)
		}
	}
}

func TestBoardCardsLinkToTheTicketPage(t *testing.T) {
	f := newFixture(t)
	wantText(t, "board", f.get("/boards/GJ"), http.StatusOK, []string{`<h3><a href="/tickets/GJ-42" draggable="false">Answer</a></h3>`}, nil)
}
