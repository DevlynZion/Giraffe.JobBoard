package catalogue

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type adminFixture struct {
	t       *testing.T
	st      *store.Store
	svc     *Service
	stepUps *stepup.Service
	ann     auth.Principal
	robot   auth.Principal
}

func newAdminFixture(t *testing.T) *adminFixture {
	t.Helper()
	st := openStore(t)
	f := &adminFixture{t: t, st: st, svc: newService(st, nil), stepUps: stepup.New(st)}
	f.stepUps.Now = func() time.Time { return start }
	f.svc.ConfirmWith(f.stepUps)
	merge(t, f.svc)
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (7, 'ann', 'ann', 'human', 0), (8, 'robot', 'robot', 'agent', 0)`)
	f.exec(`INSERT INTO api_token (id, account_id, token_hash, hint, created_at) VALUES (21, 7, x'01', 'abcd', 1)`)
	f.ann = auth.Principal{AccountID: 7, Kind: auth.KindHuman, Name: "ann", Scope: auth.ScopeFull, TokenID: 21, SessionID: f.session()}
	f.robot = auth.Principal{AccountID: 8, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	return f
}

func (f *adminFixture) exec(query string, args ...any) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(query, args...)
	if err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *adminFixture) session() int64 {
	return f.exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (7, randomblob(32), 1, ?, ?, ?)`,
		start.UnixMilli(), start.Add(time.Hour).UnixMilli(), start.UnixMilli())
}

func (f *adminFixture) stepUpCount() int {
	f.t.Helper()
	var n int
	if err := f.st.Task.Reader.QueryRow(`SELECT count(*) FROM step_up`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *adminFixture) actor(p auth.Principal, stepUpID string) stepup.Actor {
	return stepup.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID}
}

func (f *adminFixture) confirm(action, params string, call func(a stepup.Actor) error) stepup.StepUp {
	f.t.Helper()
	ctx := context.Background()
	err := call(f.actor(f.ann, ""))
	wantCode(f.t, err, errs.ErrStepUpRequired)
	d, _ := errs.DetailsOf(err)
	s, err := f.stepUps.Get(ctx, f.ann.AccountID, d.StepUpID)
	if err != nil {
		f.t.Fatal(err)
	}
	if s.Action != action || string(s.Params) != params {
		f.t.Errorf("step-up = %s %s, want %s %s", s.Action, s.Params, action, params)
	}
	if err := f.stepUps.Approve(ctx, d.StepUpID, f.session()); err != nil {
		f.t.Fatal(err)
	}
	if err := call(f.actor(f.ann, d.StepUpID)); err != nil {
		f.t.Fatalf("%s: %v", action, err)
	}
	return s
}

func TestAdminAddsEditsAndRetiresWithStepUp(t *testing.T) {
	f := newAdminFixture(t)
	ctx := context.Background()
	var p Product
	var m Model
	var err error
	f.confirm("catalogue.product.add", `{"detect":{"env":["AIDER"]},"display_name":"Aider","key":"aider"}`, func(a stepup.Actor) error {
		p, err = f.svc.AdminAddProduct(ctx, a, NewProduct{Key: "aider", DisplayName: " Aider ", Detect: Signs{Env: []string{"AIDER"}}})
		return err
	})
	if p.Key != "aider" || p.DisplayName != "Aider" || p.Source != SourceCustom || p.State != StateCurrent || p.UpdatedBy != 7 {
		t.Errorf("added = %+v", p)
	}
	name := "Aider Chat"
	s := f.confirm("catalogue.product.edit", `{"detect":{},"display_name":"Aider Chat","product":"aider"}`, func(a stepup.Actor) error {
		p, err = f.svc.AdminEditProduct(ctx, a, "aider", ProductEdit{DisplayName: &name, Detect: &Signs{}})
		return err
	})
	if want := `Change AI product aider: display name from "Aider" to "Aider Chat", detection signs to nothing`; s.Description != want {
		t.Errorf("description = %q, want %q", s.Description, want)
	}
	if p.DisplayName != name || !p.Detect.Empty() {
		t.Errorf("edited = %+v", p)
	}
	f.confirm("catalogue.model.add", `{"display_name":"Aider 1","model":"aider-1","product":"aider"}`, func(a stepup.Actor) error {
		m, err = f.svc.AdminAddModel(ctx, a, "aider", "aider-1", "Aider 1")
		return err
	})
	if m.Key != "aider-1" || m.ProductID != p.ID || m.Source != SourceCustom {
		t.Errorf("added model = %+v", m)
	}
	f.confirm("catalogue.model.edit", `{"display_name":"Aider One","model":"aider-1","product":"aider"}`, func(a stepup.Actor) error {
		m, err = f.svc.AdminEditModel(ctx, a, "aider", "aider-1", "Aider One")
		return err
	})
	if m.DisplayName != "Aider One" {
		t.Errorf("edited model = %+v", m)
	}
	f.confirm("catalogue.model.retire", `{"model":"aider-1","product":"aider"}`, func(a stepup.Actor) error {
		m, err = f.svc.AdminRetireModel(ctx, a, "aider", "aider-1")
		return err
	})
	f.confirm("catalogue.product.retire", `{"product":"aider"}`, func(a stepup.Actor) error {
		p, err = f.svc.AdminRetireProduct(ctx, a, "aider")
		return err
	})
	if m.State != StateRetired || p.State != StateRetired {
		t.Errorf("retired = %+v, %+v", m, p)
	}

	want := []string{
		ActionMerge,
		ActionProductAdd,
		ActionProductEdit + ":display_name",
		ActionProductEdit + ":detect",
		ActionModelAdd,
		ActionModelEdit + ":display_name",
		ActionModelRetire + ":state",
		ActionProductRetire + ":state",
	}
	if got := actions(activity(t, f.st)); !slices.Equal(got, want) {
		t.Errorf("activity = %v, want %v", got, want)
	}
	var n int
	if err := f.st.Task.Reader.QueryRow(`SELECT count(*) FROM activity WHERE actor_id = 7 AND token_id = 21 AND session_id = ? AND interface = 'api'`, f.ann.SessionID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(want)-1 {
		t.Errorf("%d activity entries with the token and session, want %d", n, len(want)-1)
	}
}

func TestAdminRefusalsAskForNoStepUp(t *testing.T) {
	f := newAdminFixture(t)
	ctx := context.Background()
	var gemini, haiku int64
	if err := f.st.Task.Reader.QueryRow(`SELECT (SELECT id FROM ai_product WHERE product_key = 'gemini'), (SELECT id FROM ai_model WHERE model_key = 'claude-haiku-5-5')`).Scan(&gemini, &haiku); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RetireProduct(ctx, write.Meta{}, gemini); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RetireModel(ctx, write.Meta{}, haiku); err != nil {
		t.Fatal(err)
	}
	a := f.actor(f.ann, "")
	claude, long := "Claude", &Signs{Env: slices.Repeat([]string{strings.Repeat("A", 100)}, 30)}
	addProduct := func(in NewProduct) error { _, err := f.svc.AdminAddProduct(ctx, a, in); return err }
	editProduct := func(key string, e ProductEdit) error {
		_, err := f.svc.AdminEditProduct(ctx, a, key, e)
		return err
	}
	retireProduct := func(key string) error { _, err := f.svc.AdminRetireProduct(ctx, a, key); return err }
	addModel := func(product, key, name string) error {
		_, err := f.svc.AdminAddModel(ctx, a, product, key, name)
		return err
	}
	editModel := func(product, key, name string) error {
		_, err := f.svc.AdminEditModel(ctx, a, product, key, name)
		return err
	}
	retireModel := func(product, key string) error {
		_, err := f.svc.AdminRetireModel(ctx, a, product, key)
		return err
	}
	for _, c := range []struct {
		name string
		err  error
		want *errs.Error
	}{
		{"used product key", addProduct(NewProduct{Key: "gemini", DisplayName: "G"}), errs.ErrConflict},
		{"bad product key", addProduct(NewProduct{Key: "Bad Key", DisplayName: "G"}), errs.ErrInvalidInput},
		{"no product name", addProduct(NewProduct{Key: "x"}), errs.ErrInvalidInput},
		{"too many signs", addProduct(NewProduct{Key: "x", DisplayName: "X", Detect: *long}), errs.ErrTooLarge},
		{"edit unknown product", editProduct("nope", ProductEdit{DisplayName: &claude}), errs.ErrNotFound},
		{"edit without a change", editProduct("claude", ProductEdit{DisplayName: &claude}), errs.ErrInvalidInput},
		{"empty edit", editProduct("claude", ProductEdit{}), errs.ErrInvalidInput},
		{"retire unknown product", retireProduct("nope"), errs.ErrNotFound},
		{"retire product again", retireProduct("gemini"), errs.ErrConflict},
		{"model of unknown product", addModel("nope", "m", "M"), errs.ErrNotFound},
		{"model of retired product", addModel("gemini", "m", "M"), errs.ErrInvalidInput},
		{"used model key", addModel("claude", "claude-haiku-5-5", "H"), errs.ErrConflict},
		{"edit unknown model", editModel("codex", "claude-opus-5-5", "O"), errs.ErrNotFound},
		{"edit model without a change", editModel("claude", "claude-opus-5-5", "Claude Opus 5.5"), errs.ErrInvalidInput},
		{"edit model without a name", editModel("claude", "claude-opus-5-5", " "), errs.ErrInvalidInput},
		{"retire unknown model", retireModel("claude", "nope"), errs.ErrNotFound},
		{"retire model again", retireModel("claude", "claude-haiku-5-5"), errs.ErrConflict},
	} {
		t.Run(c.name, func(t *testing.T) { wantCode(t, c.err, c.want) })
	}
	if n := f.stepUpCount(); n != 0 {
		t.Errorf("%d step-ups were recorded for refused calls", n)
	}
}

func TestAdminIsForHumansWithAdministrativeScope(t *testing.T) {
	f := newAdminFixture(t)
	ctx := context.Background()
	limited := f.ann
	limited.Scope = auth.ScopeNoAdmin
	for _, p := range []auth.Principal{f.robot, limited} {
		a := f.actor(p, "")
		name := "New"
		_, addProduct := f.svc.AdminAddProduct(ctx, a, NewProduct{Key: "x", DisplayName: "X"})
		_, editProduct := f.svc.AdminEditProduct(ctx, a, "claude", ProductEdit{DisplayName: &name})
		_, retireProduct := f.svc.AdminRetireProduct(ctx, a, "claude")
		_, addModel := f.svc.AdminAddModel(ctx, a, "claude", "x", "X")
		_, editModel := f.svc.AdminEditModel(ctx, a, "claude", "claude-opus-5-5", name)
		_, retireModel := f.svc.AdminRetireModel(ctx, a, "claude", "claude-opus-5-5")
		for _, err := range []error{addProduct, editProduct, retireProduct, addModel, editModel, retireModel} {
			wantCode(t, err, errs.ErrForbidden)
		}
	}
}
