package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const clearOutOfGJ = "/boards/GJ/settings/clear-out"

func closedAt(date string) int64 {
	at, err := time.Parse(time.DateOnly, date)
	if err != nil {
		panic(err)
	}
	return at.UnixMilli()
}

func (f *settingsFixture) preview(query string) answer {
	f.t.Helper()
	return f.get(clearOutOfGJ+"/preview?"+query, "HX-Request", "true")
}

func (f *settingsFixture) previewed(query string) url.Values {
	f.t.Helper()
	fields := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(f.preview(query).body, -1) {
		fields.Set(m[1], m[2])
	}
	return fields
}

func (f *settingsFixture) hidden() string {
	f.t.Helper()
	return f.text(`SELECT count(*) FROM ticket WHERE clearout_id IS NOT NULL`)
}

func TestClearOutPreviewsConfirmsAndIsUndone(t *testing.T) {
	f := newSettingsFixture(t)
	f.closed(50, "Oldest", closedAt("2026-01-05"))
	f.closed(51, "Newest", closedAt("2026-05-20"))
	f.closed(52, "Too young", closedAt("2026-06-01"))
	preview := f.preview("age=date&date=2026-06-01")
	wantText(t, "preview", preview, http.StatusOK, []string{
		"Clear out 2 closed tickets on board GJ, closed before 1 June 2026", "<dt>Tickets</dt><dd>2</dd>", "<dt>Epics</dt><dd>0</dd>", "2026-01-05 00:00 UTC", "2026-05-20 00:00 UTC",
		`<option value="date" selected>`, `value="2026-06-01"`, `name="closed_before" value="2026-06-01T00:00:00Z"`,
	}, []string{"<h1>", "<h2>"})
	if f.hidden() != "0" {
		t.Error("the preview removed tickets")
	}
	form := f.previewed("age=date&date=2026-06-01")
	got := f.confirm(clearOutOfGJ, form, "#clear-out", "Clear out 2 closed tickets on board GJ, closed before 1 June 2026", "clearout.run")
	wantText(t, "cleared", got, http.StatusOK, []string{"Cleared out 2 closed tickets.", "by alice", "2026-06-01 00:00 UTC", "Can be undone for 7 days more", clearOutOfGJ + "/1/undo"}, nil)
	if f.hidden() != "2" || f.text(`SELECT count(*) FROM backup WHERE kind = 'pre_clearout' AND error IS NULL`) != "1" {
		t.Errorf("%s hidden tickets", f.hidden())
	}

	f.itime += 6 * testDay
	wantText(t, "later", f.get("/boards/GJ/settings"), http.StatusOK, []string{"Can be undone for 24 hours more"}, nil)
	undone := f.confirm(clearOutOfGJ+"/1/undo", nil, "#clear-out", "Undo clear-out 1 on board GJ: bring back 2 closed tickets")
	wantText(t, "undone", undone, http.StatusOK, []string{"Brought back 2 closed tickets.", "Undone on ", "by alice"}, []string{"/undo", "Permanently deleted</td>"})
	if f.hidden() != "0" {
		t.Error("the tickets are not back")
	}
	wantText(t, "undone twice", f.submit(clearOutOfGJ+"/1/undo", nil), http.StatusConflict, []string{"The clear-out is already undone."}, nil)
	wantText(t, "no number", f.submit(clearOutOfGJ+"/x/undo", nil), http.StatusNotFound, []string{"No such entry."}, nil)
}

func TestAClearOutCannotBeUndoneAfterTheGracePeriod(t *testing.T) {
	f := newSettingsFixture(t)
	f.closed(50, "Old", closedAt("2026-01-05"))
	f.confirm(clearOutOfGJ, f.previewed("age=all"), "#clear-out", "whenever they were closed")
	f.itime += 7 * testDay
	wantText(t, "over", f.get("/boards/GJ/settings"), http.StatusOK, []string{"Permanently deleted</td>", "<td>Any time</td>"}, []string{"/undo"})
	wantText(t, "undo", f.submit(clearOutOfGJ+"/1/undo", nil), http.StatusConflict, []string{"The grace period is over"}, nil)
}

func TestAClearOutOfOtherNumbersIsRefused(t *testing.T) {
	f := newSettingsFixture(t)
	f.closed(50, "Old", closedAt("2026-01-05"))
	form := f.previewed("age=all")
	f.closed(51, "Closed since", closedAt("2026-01-06"))
	wantText(t, "changed", f.submit(clearOutOfGJ, form), http.StatusConflict, []string{"The clear-out would now remove 2 closed tickets, not 1 closed ticket; preview it again."}, nil)
	for name, change := range map[string]url.Values{
		"no numbers": {"all": {"1"}}, "bad number": {"all": {"1"}, "tickets": {"x"}, "epics": {"0"}}, "negative": {"all": {"1"}, "tickets": {"-1"}, "epics": {"0"}},
		"no cutoff": {"tickets": {"2"}, "epics": {"0"}},
	} {
		if got := f.submit(clearOutOfGJ, change); got.status != http.StatusBadRequest {
			t.Errorf("%s: status %d %s", name, got.status, got.body)
		}
	}
	if f.hidden() != "0" || f.text(`SELECT count(*) FROM step_up`) != "0" {
		t.Error("a refused clear-out went on")
	}
	wantText(t, "another board", f.get("/boards/SEC/settings/clear-out/preview?age=all"), http.StatusNotFound, nil, nil)
}

func TestTheAgeOfAClearOut(t *testing.T) {
	f := newSettingsFixture(t)
	now := time.Now().UTC()
	f.closed(50, "Ten days", now.AddDate(0, 0, -10).UnixMilli())
	f.closed(51, "Forty days", now.AddDate(0, 0, -40).UnixMilli())
	f.closed(52, "Two years", now.AddDate(-2, 0, 0).UnixMilli())
	for query, want := range map[string]string{
		"age=7d": "3", "age=30d": "2", "age=90d": "1", "age=1y": "1", "age=all": "3",
		"age=custom&number=5&unit=w": "2", "age=custom&number=3&unit=y": "", "age=custom&number=1&unit=mo&date=junk": "2",
	} {
		got := f.preview(query)
		if want == "" {
			wantText(t, query, got, http.StatusOK, []string{"There is nothing to clear out."}, []string{"hx-post"})
			continue
		}
		wantText(t, query, got, http.StatusOK, []string{"<dt>Tickets</dt><dd>" + want + "</dd>"}, nil)
	}
	for query, want := range map[string]string{
		"": "Choose one of the ages.", "age=8d": "Choose one of the ages.",
		"age=custom&number=&unit=d": "Must be a whole number of 1 or more", "age=custom&number=0&unit=d": "Must be a whole number of 1 or more",
		"age=custom&number=1&unit=x": "Must be a whole number of 1 or more", "age=custom&number=900&unit=y": "Reaches back before 1970.",
		"age=date": "Choose a date.", "age=date&date=soon": "Must be a date",
	} {
		got := f.preview(query)
		wantText(t, query, got, http.StatusOK, []string{want, `class="field-problem"`}, []string{"hx-post"})
		if got.header.Get("Set-Cookie") != "" {
			t.Errorf("%s: a refused age is remembered", query)
		}
	}
}

func TestTheLastAgeIsRemembered(t *testing.T) {
	f := newSettingsFixture(t)
	selected := func(cookie string) string {
		t.Helper()
		page := f.call(http.MethodGet, "/boards/GJ/settings", f.cookie+"; "+cookie, nil)
		wantText(t, cookie, page, http.StatusOK, nil, nil)
		return partOf(t, page.body, `<div id="clear-out-form">`, "</form>")
	}
	for query, want := range map[string][]string{
		"age=90d":                    {`<option value="90d" selected>`},
		"age=all":                    {`<option value="all" selected>`},
		"age=custom&number=6&unit=w": {`<option value="custom" selected>`, `value="6"`, `<option value="w" selected>`},
		"age=date&date=2026-06-01":   {`<option value="date" selected>`, `value="2026-06-01"`},
	} {
		set := f.preview(query).header.Get("Set-Cookie")
		for _, attribute := range []string{"HttpOnly", "SameSite=Strict", "Path=/boards;", "Expires="} {
			if !strings.Contains(set, attribute) {
				t.Errorf("%s: cookie %q without %s", query, set, attribute)
			}
		}
		cookie, _, _ := strings.Cut(set, ";")
		form := selected(cookie)
		for _, part := range want {
			if !strings.Contains(form, part) {
				t.Errorf("%s: no %s after %s in\n%s", query, part, cookie, form)
			}
		}
	}
	for _, cookie := range []string{"other=1", ageCookie + "=", ageCookie + "=junk", ageCookie + "=0d", ageCookie + "=custom", ageCookie + "=99999y"} {
		if form := selected(cookie); !strings.Contains(form, `<option value="30d" selected>`) {
			t.Errorf("%s: not the default age", cookie)
		}
	}
}

func TestTimeLeftIsRoundedDown(t *testing.T) {
	for left, want := range map[time.Duration]string{
		7 * 24 * time.Hour: "7 days", 48*time.Hour - 1: "47 hours", 2*time.Hour - 1: "119 minutes", 90 * time.Second: "a minute", 1: "a minute",
	} {
		if got := roughly(left); got != want {
			t.Errorf("%s = %q, want %q", left, got, want)
		}
	}
}

func TestTheClearOutSectionListsOnlyItsBoard(t *testing.T) {
	f := newSettingsFixture(t)
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (8, 3, 5, 1, 1, 9999999)`)
	wantText(t, "GJ", f.get("/boards/GJ/settings"), http.StatusOK, []string{"No clear-outs."}, nil)
	wantText(t, "OLD", f.get("/boards/OLD/settings"), http.StatusOK, []string{"5 closed tickets and 1 closed epic", "/boards/OLD/settings/clear-out/8/undo"}, nil)
}

func TestAClearOutIsNotUndoneThroughAnotherBoard(t *testing.T) {
	f := newSettingsFixture(t)
	f.closed(50, "Old", closedAt("2026-01-05"))
	f.confirm(clearOutOfGJ, f.previewed("age=all"), "#clear-out", "whenever they were closed")
	stepUps := f.text(`SELECT count(*) FROM step_up`)
	for name, path := range map[string]string{
		"another board of the user": "/boards/OLD/settings/clear-out/1/undo",
		"a board of others":         "/boards/SEC/settings/clear-out/1/undo",
		"no such clear-out":         clearOutOfGJ + "/99/undo",
	} {
		wantText(t, name, f.submit(path, nil), http.StatusNotFound, []string{"No such clear-out."}, []string{"<dialog"})
	}
	if got := f.text(`SELECT count(*) FROM step_up`); got != stepUps {
		t.Errorf("%s step-ups, want %s", got, stepUps)
	}
	if f.hidden() != "1" {
		t.Error("the clear-out was undone")
	}

	_, fields := f.ask(clearOutOfGJ+"/1/undo", nil)
	if err := f.stepUps.Approve(context.Background(), fields.Get("step_up"), f.alice().SessionID); err != nil {
		t.Fatal(err)
	}
	wantText(t, "with an approved step-up", f.submit("/boards/OLD/settings/clear-out/1/undo", fields), http.StatusNotFound, []string{"No such clear-out."}, nil)
	if f.hidden() != "1" {
		t.Error("the clear-out was undone with a step-up of its own board")
	}
	wantText(t, "its own board", f.submit(clearOutOfGJ+"/1/undo", fields), http.StatusOK, []string{"Brought back 1 closed ticket."}, nil)

	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (8, 3, 5, 1, 1, 1)`)
	wantText(t, "over, on another board", f.submit(clearOutOfGJ+"/8/undo", nil), http.StatusNotFound, []string{"No such clear-out."}, nil)
}
