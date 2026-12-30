package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/clearout"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
)

const testDay = int64(24 * time.Hour / time.Millisecond)

type settingsFixture struct {
	*fixture
	itime int64
}

func newSettingsFixture(t *testing.T) *settingsFixture {
	t.Helper()
	f := &settingsFixture{fixture: newFixture(t), itime: 1000}
	dataDir := filepath.Dir(f.text(`SELECT file FROM pragma_database_list WHERE name = 'main'`))
	d := &f.site.deps
	d.Settings = settings.New(f.store, f.pipeline)
	d.Settings.ConfirmWith(f.stepUps)
	f.models.ConfirmWith(f.stepUps)
	backups := backup.New(f.store, f.pipeline, f.stepUps, dataDir, filepath.Join(dataDir, "backups"))
	backups.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	d.Clearouts = clearout.New(f.store, f.pipeline, f.stepUps, backups, func() int64 { return f.itime })
	return f
}

func (f *settingsFixture) setting(board, key string) string {
	f.t.Helper()
	id := int64(0)
	if board != "" {
		id = int64(atoi(f.text(`SELECT id FROM board WHERE key = ?`, board)))
	}
	value, err := f.site.deps.Settings.Get(context.Background(), id, key)
	if err != nil {
		f.t.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(raw)
}

func wantTarget(t *testing.T, name string, got answer, target string) {
	t.Helper()
	if got.header.Get("HX-Retarget") != target {
		t.Errorf("%s: retarget %q, want %q", name, got.header.Get("HX-Retarget"), target)
	}
}

func partOf(t *testing.T, body, from, to string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, from)
	if !ok {
		t.Fatalf("no %q in\n%s", from, body)
	}
	part, _, _ := strings.Cut(rest, to)
	return part
}

func settingForm(t *testing.T, body, key string) string {
	t.Helper()
	return partOf(t, body, `<form id="setting-`+key+`"`, "</form>")
}

func TestEverySettingIsOnItsPages(t *testing.T) {
	f := newSettingsFixture(t)
	instance, own := f.get("/settings"), f.get("/boards/GJ/settings")
	wantPageHeaders(t, "settings", instance.header)
	shown := 0
	for _, def := range settings.Registry() {
		for _, page := range []struct {
			name  string
			body  string
			level settings.Level
		}{{"instance", instance.body, settings.LevelInstance}, {"board", own.body, settings.LevelBoard}} {
			want := 0
			if def.Levels&page.level != 0 {
				want = 1
				shown++
			}
			if got := strings.Count(page.body, `<form id="setting-`+def.Key+`"`); got != want {
				t.Errorf("%s is %d times on the %s page, want %d", def.Key, got, page.name, want)
			}
		}
		if settingName(def.Key) == def.Key {
			t.Errorf("%s has no name", def.Key)
		}
	}
	if got := strings.Count(instance.body+own.body, `<form id="setting-`); got != shown {
		t.Errorf("%d settings shown, want %d", got, shown)
	}
	wantText(t, "instance", instance, http.StatusOK, []string{`href="/boards/GJ/settings"`, "AI agents and models", `href="/settings"`}, []string{"/boards/SEC/", "/reset"})
	wantText(t, "board", own, http.StatusOK, []string{"Default branch", "Clear-out", `href="/settings"`}, []string{"/reset", "<script>alert"})
	wantText(t, "lower case", f.get("/boards/gj/settings"), http.StatusOK, []string{`hx-post="/boards/GJ/settings/details"`}, nil)
	wantText(t, "link", f.get("/boards/GJ"), http.StatusOK, []string{`href="/boards/GJ/settings"`}, nil)
	wantText(t, "another board", f.get("/boards/SEC/settings"), http.StatusNotFound, nil, []string{"Secret plans"})
}

func TestAnInstanceSettingIsSavedAfterItsStepUp(t *testing.T) {
	f := newSettingsFixture(t)
	path := "/settings/values/stale_timeout_ms"
	got := f.confirm(path, url.Values{"value": {"1"}, "unit": {"h"}}, "#setting-stale_timeout_ms", "Set stale_timeout_ms for the whole instance to 3600000 ms = 1h0m0s")
	stale := settingForm(t, got.body, "stale_timeout_ms")
	for _, want := range []string{`value="1"`, `<option value="h" selected>hours`, "Set for the instance.", "Saved."} {
		if !strings.Contains(stale, want) {
			t.Errorf("no %q in\n%s", want, stale)
		}
	}
	grace := settingForm(t, got.body, "grace_period_ms")
	if !strings.Contains(grace, `hx-swap-oob="true"`) || !strings.Contains(grace, `<option value="h" selected>`) || !strings.Contains(grace, "the same as Stale claim timeout") {
		t.Errorf("the grace period does not follow:\n%s", grace)
	}
	if strings.Contains(stale, "hx-swap-oob") {
		t.Error("the saved setting is swapped twice")
	}
	if f.setting("", settings.StaleTimeout) != "3600000" {
		t.Error("not saved")
	}
	if iface := f.text(`SELECT interface FROM activity WHERE action = 'setting.set'`); iface != "web" {
		t.Errorf("recorded from %q", iface)
	}
	f.confirm("/settings/values/agent_idle_disable", url.Values{"value": {"false"}}, "#setting-agent_idle_disable")
	f.confirm("/settings/values/backup_schedule", url.Values{"value": {"weekly"}}, "#setting-backup_schedule")
	f.confirm("/settings/values/backup_keep", url.Values{"value": {" 7 "}}, "#setting-backup_keep")
	for key, want := range map[string]string{settings.AgentIdleDisable: "false", settings.BackupSchedule: `"weekly"`, settings.BackupKeep: "7"} {
		if got := f.setting("", key); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
}

func TestABoardSettingIsInheritedOverriddenAndReset(t *testing.T) {
	f := newSettingsFixture(t)
	path := "/boards/GJ/settings/values/auto_close_after_ms"
	row := func(body string) string { return settingForm(t, body, "auto_close_after_ms") }
	if got := row(f.get("/boards/GJ/settings").body); !strings.Contains(got, "Inherited: the built-in default.") || strings.Contains(got, "/reset") {
		t.Errorf("default:\n%s", got)
	}
	f.confirm("/settings/values/auto_close_after_ms", url.Values{"value": {"5"}, "unit": {"d"}}, "#setting-auto_close_after_ms")
	if got := row(f.get("/boards/GJ/settings").body); !strings.Contains(got, "Inherited from the instance.") || !strings.Contains(got, `value="5"`) {
		t.Errorf("inherited:\n%s", got)
	}
	saved := f.confirm(path, url.Values{"value": {"12"}, "unit": {"h"}}, "#setting-auto_close_after_ms", "on board GJ")
	if got := row(saved.body); !strings.Contains(got, "Set on this board.") || !strings.Contains(got, path+"/reset") {
		t.Errorf("own:\n%s", got)
	}
	reset := f.confirm(path+"/reset", nil, "#setting-auto_close_after_ms", "Remove the value of auto_close_after_ms on board GJ")
	if got := row(reset.body); !strings.Contains(got, "Inherited from the instance.") || !strings.Contains(got, "Reset.") || strings.Contains(got, "/reset") {
		t.Errorf("reset:\n%s", got)
	}
	wantText(t, "reset twice", f.submit(path+"/reset", nil), http.StatusConflict, []string{"The board has no value of its own for this setting."}, nil)
	if f.setting("GJ", settings.AutoCloseAfter) != "432000000" {
		t.Error("the board does not follow the instance")
	}
}

func TestBoardPoliciesAndReviewModel(t *testing.T) {
	f := newSettingsFixture(t)
	for key, value := range map[string]string{settings.ReviewModel: "mixed", settings.PolicyAgentsApproveReady: "true", settings.PolicyAgentsRaisePrio: "true", settings.DefaultPriority: "low"} {
		got := f.confirm("/boards/GJ/settings/values/"+key, url.Values{"value": {value}}, "#setting-"+key)
		wantText(t, key, got, http.StatusOK, []string{`<option value="` + value + `" selected>`}, nil)
		if saved := strings.Trim(f.setting("GJ", key), `"`); saved != value {
			t.Errorf("%s = %s, want %s", key, saved, value)
		}
	}
}

func TestARefusedSettingShowsItsProblemAtTheField(t *testing.T) {
	f := newSettingsFixture(t)
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (1, 'stale_timeout_ms', '1200000', 1)`)
	for name, tc := range map[string]struct {
		path  string
		value string
		unit  string
		want  string
	}{
		"heartbeat above a board's timeout": {"/settings/values/heartbeat_interval_ms", "6", "m", "Stale claim timeout (20 minutes) must be at least 4 × Heartbeat interval (6 minutes) on board GJ."},
		"timeout of the instance":           {"/settings/values/stale_timeout_ms", "1", "m", "Stale claim timeout (1 minute) must be at least 4 × Heartbeat interval (5 minutes) at instance level."},
		"timeout of the board":              {"/boards/GJ/settings/values/stale_timeout_ms", "19", "m", "Stale claim timeout (19 minutes) must be at least 4 × Heartbeat interval (5 minutes) on board GJ."},
		"duration below the minimum":        {"/settings/values/heartbeat_interval_ms", "9", "s", "Must be from 10 seconds to 36500 days."},
		"duration below but not zero":       {"/settings/values/pr_sync_interval_ms", "14", "m", "Must be 0, or from 15 minutes to 36500 days."},
		"duration too long to count":        {"/settings/values/heartbeat_interval_ms", "9223372036854775807", "d", "Must be a whole number."},
		"no number":                         {"/settings/values/heartbeat_interval_ms", "1.5", "h", "Must be a whole number."},
		"no unit":                           {"/settings/values/heartbeat_interval_ms", "5", "", "Must be a whole number."},
		"number above the maximum":          {"/settings/values/next_preview_size", "101", "", "Must be at most 100."},
		"empty number":                      {"/settings/values/next_preview_size", "", "", "Must be a whole number."},
		"unknown choice":                    {"/settings/values/backup_schedule", "yearly", "", "Must be one of"},
		"not on or off":                     {"/settings/values/agent_idle_disable", "maybe", "", "Must be true or false."},
	} {
		form := url.Values{"value": {tc.value}}
		if tc.unit != "" {
			form.Set("unit", tc.unit)
		}
		got := f.submit(tc.path, form)
		key := tc.path[strings.LastIndex(tc.path, "/")+1:]
		wantText(t, name, got, http.StatusOK, []string{tc.want, `role="alert"`, `aria-invalid="true"`, `aria-describedby="problem-` + key + ` hint-` + key + `"`}, []string{"<dialog", "Saved."})
		wantTarget(t, name, got, "#setting-"+key)
		if tc.unit != "" && !strings.Contains(got.body, `value="`+tc.value+`"`) {
			t.Errorf("%s: the typed value is lost", name)
		}
	}
	wantText(t, "unknown setting", f.submit("/settings/values/nope", url.Values{"value": {"1"}}), http.StatusBadRequest, []string{"Nope: unknown setting."}, nil)
	wantText(t, "board setting for the instance", f.submit("/settings/values/review_model", url.Values{"value": {"agent"}}), http.StatusBadRequest, []string{"can only be set per board"}, nil)
	wantText(t, "instance setting on a board", f.submit("/boards/GJ/settings/values/backup_keep", url.Values{"value": {"3"}}), http.StatusBadRequest, []string{"can only be set for the whole instance"}, nil)
	wantText(t, "another board", f.submit("/boards/SEC/settings/values/review_model", url.Values{"value": {"agent"}}), http.StatusNotFound, []string{"No such board."}, nil)
	if n := f.text(`SELECT count(*) FROM step_up`); n != "0" {
		t.Errorf("%s step-ups were requested", n)
	}
}

func TestDurationsAreShownInTheirLargestUnit(t *testing.T) {
	for ms, want := range map[int64]string{0: "0 days", 1: "1 millisecond", 1500: "1500 milliseconds", 90_000: "90 seconds", 60_000: "1 minute", 5_400_000: "90 minutes", 7_200_000: "2 hours", 14 * testDay: "14 days"} {
		if got := durationText(ms); got != want {
			t.Errorf("%d ms = %q, want %q", ms, got, want)
		}
		unit := unitOf(ms)
		if back, ok := millisecondsOf(strconv.FormatInt(ms/unit.ms, 10), unit.Key); !ok || back != ms {
			t.Errorf("%d ms reads back as %d", ms, back)
		}
	}
}

func TestBoardDetails(t *testing.T) {
	f := newSettingsFixture(t)
	path := "/boards/GJ/settings/details"
	page := partOf(t, f.get("/boards/GJ/settings").body, `<section id="board-details">`, "</section>")
	if strings.Contains(page, `name="key"`) || !strings.Contains(page, `value="main"`) || !strings.Contains(page, "Linked repository: none") {
		t.Errorf("details:\n%s", page)
	}
	f.exec(`UPDATE board SET repo_host = 'github.com', repo_owner = 'Zoo', repo_name = 'Giraffe', repo_github_id = 77 WHERE id = 1`)
	got := f.confirm(path, url.Values{"name": {"Giraffe"}, "default_branch": {"trunk"}}, "#board-details", "default branch to trunk")
	wantText(t, "saved", got, http.StatusOK, []string{`value="trunk"`, `value="Giraffe"`, "Linked repository: Zoo/Giraffe.", "Saved."}, nil)
	if f.text(`SELECT name || default_branch FROM board WHERE id = 1`) != "Giraffetrunk" {
		t.Error("not saved")
	}
	refused := f.submit(path, url.Values{"name": {"Kept"}, "default_branch": {"no spaces"}})
	wantText(t, "refused", refused, http.StatusOK, []string{`value="no spaces" required autocomplete="off" autocapitalize="none" spellcheck="false" aria-invalid="true"`, `class="field-problem"`, `value="Kept"`}, nil)
	wantTarget(t, "refused", refused, "#board-details")
	wantText(t, "no name", f.submit(path, url.Values{"name": {" "}, "default_branch": {"trunk"}}), http.StatusOK, []string{"Must not be empty."}, nil)
	wantText(t, "nothing", f.submit(path, url.Values{"name": {"Giraffe"}, "default_branch": {"trunk"}}), http.StatusBadRequest, []string{"Nothing to change."}, nil)
	wantText(t, "locked key", f.submit(path, url.Values{"name": {"Giraffe"}, "default_branch": {"trunk"}, "key": {"NEW"}}), http.StatusConflict, []string{"cannot change once the board has had a ticket"}, nil)
}

func TestTheKeyOfABoardWithoutTicketsCanChange(t *testing.T) {
	f := newSettingsFixture(t)
	f.exec(`UPDATE board SET next_ticket_number = 1 WHERE id = 1`)
	path := "/boards/GJ/settings/details"
	form := url.Values{"name": {"Giraffe"}, "default_branch": {"main"}, "key": {"SEC"}}
	wantText(t, "taken", f.submit(path, form), http.StatusOK, []string{`name="key" value="SEC"`, "keys are never reused."}, []string{"<dialog"})
	form.Set("key", "NEW")
	to, fields := f.ask(path, form, "key to NEW")
	if err := f.stepUps.Approve(context.Background(), fields.Get("step_up"), f.alice().SessionID); err != nil {
		t.Fatal(err)
	}
	if got := f.submit(to, fields); got.status != http.StatusNoContent || got.header.Get("HX-Redirect") != "/boards/NEW/settings" {
		t.Errorf("status %d, redirect %q", got.status, got.header.Get("HX-Redirect"))
	}
	wantText(t, "new address", f.get("/boards/NEW/settings"), http.StatusOK, []string{`value="NEW"`}, nil)
}

func TestTheCatalogueIsEditedInSettings(t *testing.T) {
	f := newSettingsFixture(t)
	if _, err := f.models.MergeBuiltin(context.Background()); err != nil {
		t.Fatal(err)
	}
	const products = "/settings/catalogue/products"
	wantText(t, "add dialog", f.get(products+"/new", "HX-Request", "true"), http.StatusOK, []string{"<dialog", `hx-post="` + products + `"`, `name="key"`, `name="env"`}, nil)
	added := f.confirm(products, url.Values{"key": {"acme"}, "display_name": {"Acme <b>"}, "env": {"ACME\r\n\r\n ACME_CLI \r\n"}, "env_prefixes": {""}, "processes": {"acme"}}, "#catalogue", "Add AI product acme")
	wantText(t, "added", added, http.StatusOK, []string{"Added Acme &lt;b&gt;.", products + "/acme/edit", products + "/acme/retire", products + "/acme/models/new", products + "/claude/retire"}, []string{products + "/claude/edit", "<b>"})
	if detect := f.text(`SELECT detect FROM ai_product WHERE product_key = 'acme'`); detect != `{"env":["ACME","ACME_CLI"],"processes":["acme"]}` {
		t.Errorf("signs %s", detect)
	}
	wantText(t, "edit dialog", f.get(products+"/acme/edit", "HX-Request", "true"), http.StatusOK, []string{"ACME\nACME_CLI</textarea>", `value="Acme &lt;b&gt;"`}, []string{`name="key"`})
	wantText(t, "edited", f.confirm(products+"/acme/edit", url.Values{"display_name": {"Acme"}, "env": {"ACME"}}, "#catalogue"), http.StatusOK, []string{"Saved Acme."}, nil)

	wantText(t, "model dialog", f.get(products+"/acme/models/new", "HX-Request", "true"), http.StatusOK, []string{"Add a model of Acme", `hx-post="` + products + `/acme/models"`}, []string{`name="env"`})
	model := products + "/acme/models/acme-1.5"
	wantText(t, "model", f.confirm(products+"/acme/models", url.Values{"key": {"acme-1.5"}, "display_name": {"Acme 1.5"}}, "#catalogue"), http.StatusOK, []string{model + "/edit", model + "/retire"}, nil)
	wantText(t, "model edit dialog", f.get(model+"/edit", "HX-Request", "true"), http.StatusOK, []string{`value="Acme 1.5"`}, []string{`name="key"`})
	wantText(t, "model edited", f.confirm(model+"/edit", url.Values{"display_name": {"Acme One"}}, "#catalogue"), http.StatusOK, []string{"Saved Acme One."}, nil)
	wantText(t, "model retired", f.confirm(model+"/retire", nil, "#catalogue"), http.StatusOK, []string{"Retired Acme One."}, []string{model + "/retire"})
	wantText(t, "retired", f.confirm(products+"/acme/retire", nil, "#catalogue"), http.StatusOK, []string{"Retired Acme."}, []string{products + "/acme/retire", products + "/acme/models/new"})
	wantText(t, "retired twice", f.submit(products+"/acme/retire", nil), http.StatusConflict, []string{"The AI product is already retired."}, nil)
}

func TestBuiltinCatalogueEntriesCannotBeEdited(t *testing.T) {
	const products = "/settings/catalogue/products"
	for name, tc := range map[string]struct {
		path string
		form url.Values
	}{
		"product":              {products + "/claude/edit", url.Values{"display_name": {"Mine"}, "env": {"MINE"}}},
		"product, bad name":    {products + "/claude/edit", url.Values{"display_name": {""}}},
		"model":                {products + "/claude/models/claude-opus-5-5/edit", url.Values{"display_name": {"Mine"}}},
		"model, bad name":      {products + "/claude/models/claude-opus-5-5/edit", url.Values{"display_name": {""}}},
		"model, same name too": {products + "/claude/models/claude-opus-5-5/edit", url.Values{"display_name": {"Claude Opus 5.5"}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSettingsFixture(t)
			if _, err := f.models.MergeBuiltin(context.Background()); err != nil {
				t.Fatal(err)
			}
			entries := func() string {
				return f.text(`SELECT (SELECT group_concat(id || display_name || detect || state || updated_at) FROM ai_product) || (SELECT group_concat(id || display_name || state || updated_at) FROM ai_model)`)
			}
			before := entries()
			wantText(t, "dialog", f.get(tc.path, "HX-Request", "true"), http.StatusConflict, []string{"built-in entries are updated by releases and can only be retired"}, []string{"<dialog"})
			wantText(t, "edit", f.submit(tc.path, tc.form), http.StatusConflict, []string{"Built-in entries are updated by releases and can only be retired."}, []string{"<dialog"})
			if n := f.text(`SELECT count(*) FROM step_up`); n != "0" {
				t.Errorf("%s step-ups were requested", n)
			}
			if entries() != before {
				t.Error("the catalogue changed")
			}
		})
	}
}

func TestAnEntryIsNotEditedWhenTheCatalogueCannotBeRead(t *testing.T) {
	f := newSettingsFixture(t)
	if _, err := f.models.MergeBuiltin(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.exec(`ALTER TABLE ai_model RENAME TO unreadable`)
	form := url.Values{"display_name": {"Mine"}}
	for _, path := range []string{"/settings/catalogue/products/claude/edit", "/settings/catalogue/products/claude/models/claude-opus-5-5/edit"} {
		wantText(t, path, f.submit(path, form), http.StatusInternalServerError, nil, []string{"<dialog"})
	}
	if n := f.text(`SELECT count(*) FROM step_up`); n != "0" {
		t.Errorf("%s step-ups were requested", n)
	}
}

func TestACustomModelOfABuiltinProductIsEdited(t *testing.T) {
	f := newSettingsFixture(t)
	if _, err := f.models.MergeBuiltin(context.Background()); err != nil {
		t.Fatal(err)
	}
	const models = "/settings/catalogue/products/claude/models"
	model := models + "/mine-1"
	wantText(t, "added", f.confirm(models, url.Values{"key": {"mine-1"}, "display_name": {"Mine"}}, "#catalogue"), http.StatusOK, []string{model + "/edit"}, nil)
	wantText(t, "dialog", f.get(model+"/edit", "HX-Request", "true"), http.StatusOK, []string{"<dialog", `value="Mine"`}, nil)
	wantText(t, "edited", f.confirm(model+"/edit", url.Values{"display_name": {"Mine One"}}, "#catalogue"), http.StatusOK, []string{"Saved Mine One."}, nil)
	wantText(t, "built-in model retired", f.confirm(models+"/claude-opus-5-5/retire", nil, "#catalogue"), http.StatusOK, []string{"Retired "}, nil)
}

func TestARefusedCatalogueEntryKeepsWhatWasTyped(t *testing.T) {
	f := newSettingsFixture(t)
	const products = "/settings/catalogue/products"
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, state, updated_at) VALUES (90, 'acme', 'Acme', 'custom', 'current', 1)`)
	for name, tc := range map[string]struct {
		path string
		form url.Values
		want []string
	}{
		"key":        {products, url.Values{"key": {"Bad key"}, "display_name": {"Typed"}, "env": {"SIGN"}}, []string{"Must be 1 to 64 lowercase letters", `value="Bad key"`, `value="Typed"`, "SIGN</textarea>"}},
		"taken":      {products, url.Values{"key": {"acme"}, "display_name": {"Typed"}}, []string{"A product with this key already exists."}},
		"signs":      {products, url.Values{"key": {"new"}, "display_name": {"New"}, "processes": {strings.Repeat("x", 101)}}, []string{"Each sign must be 1 to 100 bytes"}},
		"name":       {products + "/acme/edit", url.Values{"display_name": {""}, "env": {"SIGN"}}, []string{"Must not be empty.", "Edit AI agent product acme", "SIGN</textarea>"}},
		"model key":  {products + "/acme/models", url.Values{"key": {"?"}, "display_name": {"M"}}, []string{"Must be 1 to 64 lowercase letters", "Add a model of Acme"}},
		"model name": {products + "/acme/models", url.Values{"key": {"m"}, "display_name": {strings.Repeat("x", 101)}}, []string{"Must be at most 100 characters."}},
	} {
		got := f.submit(tc.path, tc.form)
		wantText(t, name, got, http.StatusOK, append(tc.want, `class="field-problem"`, `hx-post="`+tc.path+`"`), []string{"passkey"})
		wantTarget(t, name, got, settingsDialogHost)
	}
	wantText(t, "nothing", f.submit(products+"/acme/edit", url.Values{"display_name": {"Acme"}}), http.StatusBadRequest, []string{"Nothing to change."}, nil)
	for _, path := range []string{products + "/nope/edit", products + "/nope/models/new", products + "/acme/models/nope/edit"} {
		if got := f.get(path); got.status != http.StatusNotFound {
			t.Errorf("%s: status %d", path, got.status)
		}
	}
}

func TestSettingsAreForHumansInAWebSession(t *testing.T) {
	f := newSettingsFixture(t)
	if _, err := f.models.MergeBuiltin(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.robot()
	issued, err := f.tokens.Issue(context.Background(), 3, "robot", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	bearer := []string{"Authorization", "Bearer " + issued.Token, "Idempotency-Key", "k"}
	for _, path := range []string{"/settings", "/boards/GJ/settings", "/boards/GJ/settings/clear-out/preview?age=all", "/settings/catalogue/products/new"} {
		if got := f.call(http.MethodGet, path, "", nil, bearer...); got.status != http.StatusSeeOther {
			t.Errorf("GET %s with an agent token: status %d", path, got.status)
		}
	}
	robot := f.robot()
	robot.SessionID = f.alice().SessionID
	fill := strings.NewReplacer("{key}", "GJ", "{setting}", "review_model", "{product}", "claude", "{model}", "claude-opus-5-5", "{id}", "1")
	for _, writes := range [][]adminWrite{settingWrites, catalogueWrites, clearOutWrites} {
		for _, aw := range writes {
			path := fill.Replace(aw.path)
			if got := f.call(http.MethodPost, path, "", url.Values{}, bearer...); got.status != http.StatusSeeOther {
				t.Errorf("POST %s with an agent token: status %d", path, got.status)
			}
			if got := f.call(http.MethodPost, path, f.cookie, url.Values{}, "Idempotency-Key", "k"); got.status != http.StatusForbidden {
				t.Errorf("POST %s without the CSRF token: status %d", path, got.status)
			}
			post := httptest.NewRequest(http.MethodPost, path, strings.NewReader("value=1&all=1&tickets=1&epics=0"))
			post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for name, value := range map[string]string{"key": "GJ", "setting": "review_model", "product": "claude", "model": "claude-opus-5-5", "id": "1"} {
				if strings.Contains(aw.path, "{"+name+"}") {
					post.SetPathValue(name, value)
				}
			}
			if err := f.site.withSettings(f.site.administer("settings", settingsDialogHost, aw))(httptest.NewRecorder(), post, robot); contract.CodeOf(err) != contract.Forbidden {
				t.Errorf("POST %s by an agent: %v", path, err)
			}
		}
	}
	if n := f.text(`SELECT count(*) FROM step_up`); n != "0" {
		t.Errorf("%s step-ups were requested", n)
	}
}

func TestNoInlineScriptsOnTheSettingsPages(t *testing.T) {
	f := newSettingsFixture(t)
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, state, updated_at) VALUES (90, 'acme', '<script>x</script>', 'custom', 'current', 1)`)
	f.closed(50, "Old", 1)
	script := `"><script>x</script>`
	for name, body := range map[string]string{
		"instance": f.get("/settings").body, "board": f.get("/boards/GJ/settings").body,
		"setting": f.submit("/settings/values/backup_keep", url.Values{"value": {script}}).body,
		"details": f.submit("/boards/GJ/settings/details", url.Values{"name": {script}, "default_branch": {script}}).body,
		"entry":   f.submit("/settings/catalogue/products", url.Values{"key": {script}, "display_name": {script}, "env": {"</textarea>" + script}}).body,
		"edit":    f.get("/settings/catalogue/products/acme/edit").body,
		"preview": f.get("/boards/GJ/settings/clear-out/preview?age=all").body,
		"custom":  f.get("/boards/GJ/settings/clear-out/preview?age=custom&number=" + url.QueryEscape(script)).body,
	} {
		if problems := inlineProblems(body); body == "" || len(problems) != 0 {
			t.Errorf("%s: %v", name, problems)
		}
	}
}
