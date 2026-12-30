package catalogue

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newService(st *store.Store, builtin []BuiltinProduct) *Service {
	now := start
	s := New(st, write.New(st, func() time.Time { now = now.Add(time.Second); return now }))
	if builtin != nil {
		s.builtin = func() ([]BuiltinProduct, error) { return builtin, nil }
	}
	return s
}

func merge(t *testing.T, s *Service) MergeResult {
	t.Helper()
	result, err := s.MergeBuiltin(context.Background())
	if err != nil {
		t.Fatalf("MergeBuiltin: %v", err)
	}
	return result
}

func list(t *testing.T, s *Service, includeRetired bool) []Product {
	t.Helper()
	products, err := s.List(context.Background(), includeRetired)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return products
}

func findProduct(t *testing.T, products []Product, key string) Product {
	t.Helper()
	for _, p := range products {
		if p.Key == key {
			return p
		}
	}
	t.Fatalf("product %q not listed", key)
	return Product{}
}

func findModel(t *testing.T, p Product, key string) Model {
	t.Helper()
	for _, m := range p.Models {
		if m.Key == key {
			return m
		}
	}
	t.Fatalf("model %s/%s not listed", p.Key, key)
	return Model{}
}

func keys(products []Product) []string {
	out := make([]string, len(products))
	for i, p := range products {
		out[i] = p.Key
	}
	return out
}

func modelKeys(p Product) []string {
	out := make([]string, len(p.Models))
	for i, m := range p.Models {
		out[i] = m.Key
	}
	return out
}

func wantCode(t *testing.T, err error, want *errs.Error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestShippedBuiltinListIsValid(t *testing.T) {
	products, err := Builtin()
	if err != nil {
		t.Fatalf("Builtin: %v", err)
	}
	if got, want := keys(fromBuiltin(products)), []string{"claude", "codex", "gemini", "copilot", "other"}; !slices.Equal(got, want) {
		t.Fatalf("products = %v, want %v", got, want)
	}
	claude := fromBuiltin(products)[0]
	if got, want := modelKeys(claude), []string{"claude-fable-5-2", "claude-opus-5-6", "claude-opus-5-5", "claude-sonnet-5-6", "claude-sonnet-5-5", "claude-haiku-5-5"}; !slices.Equal(got, want) {
		t.Fatalf("claude models = %v, want %v", got, want)
	}
	if products[1].Name != "ChatGPT/Codex" {
		t.Fatalf("codex name = %q", products[1].Name)
	}
}

func TestOutdatedShippedModelsAreRetiredNotRemoved(t *testing.T) {
	products, err := Builtin()
	if err != nil {
		t.Fatalf("Builtin: %v", err)
	}
	retired := map[string][]string{}
	for _, p := range products {
		for _, m := range p.Models {
			if m.Retired {
				retired[p.Key] = append(retired[p.Key], m.Key)
			}
		}
	}
	want := map[string][]string{
		"codex":   {"gpt-5-codex", "gpt-5"},
		"gemini":  {"gemini-2.5-pro", "gemini-2.5-flash"},
		"copilot": {"gpt-5", "claude-sonnet-5-5"},
	}
	if !maps.EqualFunc(retired, want, slices.Equal[[]string]) {
		t.Fatalf("retired models = %v, want %v", retired, want)
	}
}

func fromBuiltin(builtin []BuiltinProduct) []Product {
	out := make([]Product, len(builtin))
	for i, bp := range builtin {
		out[i] = Product{Key: bp.Key, DisplayName: bp.Name}
		for _, bm := range bp.Models {
			out[i].Models = append(out[i].Models, Model{Key: bm.Key})
		}
	}
	return out
}

func TestParseBuiltinRejectsBadLists(t *testing.T) {
	cases := map[string]string{
		"unknown field":     `{"products":[{"key":"a","name":"A","colour":"red"}]}`,
		"bad key":           `{"products":[{"key":"A B","name":"A"}]}`,
		"empty name":        `{"products":[{"key":"a","name":""}]}`,
		"duplicate product": `{"products":[{"key":"a","name":"A"},{"key":"a","name":"B"}]}`,
		"duplicate model":   `{"products":[{"key":"a","name":"A","models":[{"key":"m","name":"M"},{"key":"m","name":"N"}]}]}`,
		"not json":          `{`,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseBuiltin([]byte(data)); err == nil {
				t.Fatal("parseBuiltin accepted a bad list")
			}
		})
	}
}

func TestMergeInsertsShippedCatalogue(t *testing.T) {
	s := newService(openStore(t), nil)
	result := merge(t, s)
	if result.ProductsAdded != 5 || result.ModelsAdded == 0 || result.ProductsUpdated != 0 || result.ModelsUpdated != 0 {
		t.Fatalf("first merge = %+v", result)
	}
	products := list(t, s, false)
	claude := findProduct(t, products, "claude")
	if claude.Source != SourceBuiltin || claude.State != StateCurrent || claude.DisplayName != "Claude" {
		t.Fatalf("claude = %+v", claude)
	}
	if !slices.Equal(claude.Detect.Env, []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"}) {
		t.Fatalf("claude detect = %+v", claude.Detect)
	}
	opus := findModel(t, claude, "claude-opus-5-5")
	if opus.ProductID != claude.ID || opus.Source != SourceBuiltin {
		t.Fatalf("opus = %+v", opus)
	}
	if other := findProduct(t, products, "other"); !other.Detect.Empty() || len(other.Models) != 0 {
		t.Fatalf("other = %+v", other)
	}
}

func TestMergeIsIdempotent(t *testing.T) {
	s := newService(openStore(t), nil)
	merge(t, s)
	before := list(t, s, true)
	if again := merge(t, s); again != (MergeResult{}) {
		t.Fatalf("second merge = %+v, want no changes", again)
	}
	after := list(t, s, true)
	if len(before) != len(after) {
		t.Fatalf("product count changed: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if before[i].UpdatedAt != after[i].UpdatedAt || len(before[i].Models) != len(after[i].Models) {
			t.Fatalf("product %s changed on a no-op merge", before[i].Key)
		}
		for j := range before[i].Models {
			if before[i].Models[j] != after[i].Models[j] {
				t.Fatalf("model %s changed on a no-op merge", before[i].Models[j].Key)
			}
		}
	}
}

func TestMergeUpdatesBuiltinRows(t *testing.T) {
	st := openStore(t)
	v1 := []BuiltinProduct{{Key: "claude", Name: "Claude", Detect: Signs{Env: []string{"CLAUDECODE"}}, Models: []BuiltinModel{{Key: "claude-opus-5-5", Name: "Opus"}}}}
	merge(t, newService(st, v1))

	v2 := []BuiltinProduct{{Key: "claude", Name: "Claude Code", Detect: Signs{Env: []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"}}, Models: []BuiltinModel{
		{Key: "claude-opus-5-5", Name: "Claude Opus 5.5"},
		{Key: "claude-haiku-5-5", Name: "Claude Haiku 5.5"},
	}}}
	s := newService(st, v2)
	result := merge(t, s)
	if result != (MergeResult{ProductsUpdated: 1, ModelsAdded: 1, ModelsUpdated: 1}) {
		t.Fatalf("merge = %+v", result)
	}
	claude := findProduct(t, list(t, s, false), "claude")
	if claude.DisplayName != "Claude Code" || len(claude.Detect.Env) != 2 {
		t.Fatalf("claude = %+v", claude)
	}
	if got := findModel(t, claude, "claude-opus-5-5").DisplayName; got != "Claude Opus 5.5" {
		t.Fatalf("opus name = %q", got)
	}
	findModel(t, claude, "claude-haiku-5-5")
}

func TestMergeNeverDeletes(t *testing.T) {
	st := openStore(t)
	merge(t, newService(st, []BuiltinProduct{{Key: "old", Name: "Old", Models: []BuiltinModel{{Key: "m1", Name: "M1"}}}}))
	s := newService(st, []BuiltinProduct{{Key: "new", Name: "New"}})
	merge(t, s)
	products := list(t, s, true)
	if got := keys(products); !slices.Equal(got, []string{"old", "new"}) {
		t.Fatalf("products = %v", got)
	}
	findModel(t, findProduct(t, products, "old"), "m1")
}

func TestMergeLeavesCustomRowsAlone(t *testing.T) {
	st := openStore(t)
	s := newService(st, []BuiltinProduct{{Key: "claude", Name: "Claude"}})
	merge(t, s)
	ctx := context.Background()
	custom, err := s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "aider", DisplayName: "My Aider", Detect: Signs{Env: []string{"AIDER"}}})
	if err != nil {
		t.Fatalf("AddCustomProduct: %v", err)
	}
	claude := findProduct(t, list(t, s, false), "claude")
	customModel, err := s.AddCustomModel(ctx, write.Meta{}, NewModel{ProductID: claude.ID, Key: "claude-next", DisplayName: "Mine"})
	if err != nil {
		t.Fatalf("AddCustomModel: %v", err)
	}

	release := newService(st, []BuiltinProduct{
		{Key: "claude", Name: "Claude", Models: []BuiltinModel{{Key: "claude-next", Name: "Claude Next"}}},
		{Key: "aider", Name: "Aider", Detect: Signs{Env: []string{"AIDER_MODEL"}}, Models: []BuiltinModel{{Key: "aider-1", Name: "Aider 1"}}},
	})
	result := merge(t, release)
	if result != (MergeResult{ModelsAdded: 1}) {
		t.Fatalf("merge = %+v, want only the new model under the custom product", result)
	}
	products := list(t, release, false)
	aider := findProduct(t, products, "aider")
	if aider.DisplayName != "My Aider" || aider.Source != SourceCustom || aider.UpdatedAt != custom.UpdatedAt || !slices.Equal(aider.Detect.Env, []string{"AIDER"}) {
		t.Fatalf("custom product changed: %+v", aider)
	}
	if got := findModel(t, aider, "aider-1").Source; got != SourceBuiltin {
		t.Fatalf("aider-1 source = %q", got)
	}
	next := findModel(t, findProduct(t, products, "claude"), "claude-next")
	if next != customModel {
		t.Fatalf("custom model changed: %+v, was %+v", next, customModel)
	}
}

func TestMergeRetiresWhatTheReleaseRetiresAndKeepsHumanRetirement(t *testing.T) {
	st := openStore(t)
	builtin := []BuiltinProduct{{Key: "claude", Name: "Claude", Models: []BuiltinModel{{Key: "a", Name: "A"}, {Key: "b", Name: "B"}}}}
	s := newService(st, builtin)
	merge(t, s)
	claude := findProduct(t, list(t, s, false), "claude")
	if err := s.RetireModel(context.Background(), write.Meta{}, findModel(t, claude, "a").ID); err != nil {
		t.Fatalf("RetireModel: %v", err)
	}
	if result := merge(t, s); result != (MergeResult{}) {
		t.Fatalf("merge after human retire = %+v, want no changes", result)
	}
	builtin[0].Models[1].Retired = true
	if result := merge(t, s); result != (MergeResult{ModelsUpdated: 1}) {
		t.Fatalf("merge with release retire = %+v", result)
	}
	if got := modelKeys(findProduct(t, list(t, s, false), "claude")); len(got) != 0 {
		t.Fatalf("current claude models = %v, want none", got)
	}
}

func TestRetiredHiddenByDefaultButResolvableByID(t *testing.T) {
	s := newService(openStore(t), nil)
	merge(t, s)
	ctx := context.Background()
	products := list(t, s, false)
	gemini := findProduct(t, products, "gemini")
	claude := findProduct(t, products, "claude")
	haiku := findModel(t, claude, "claude-haiku-5-5")

	if err := s.RetireProduct(ctx, write.Meta{}, gemini.ID); err != nil {
		t.Fatalf("RetireProduct: %v", err)
	}
	if err := s.RetireModel(ctx, write.Meta{}, haiku.ID); err != nil {
		t.Fatalf("RetireModel: %v", err)
	}
	if err := s.RetireModel(ctx, write.Meta{}, haiku.ID); err != nil {
		t.Fatalf("RetireModel again: %v", err)
	}

	current := list(t, s, false)
	if slices.Contains(keys(current), "gemini") {
		t.Fatal("retired product listed by default")
	}
	if slices.Contains(modelKeys(findProduct(t, current, "claude")), "claude-haiku-5-5") {
		t.Fatal("retired model listed by default")
	}
	all := list(t, s, true)
	if findProduct(t, all, "gemini").State != StateRetired || findModel(t, findProduct(t, all, "claude"), "claude-haiku-5-5").State != StateRetired {
		t.Fatal("retired entries missing from the full list")
	}

	gotProduct, err := s.Product(ctx, gemini.ID)
	if err != nil || gotProduct.Key != "gemini" || gotProduct.State != StateRetired {
		t.Fatalf("Product(%d) = %+v, %v", gemini.ID, gotProduct, err)
	}
	gotModel, err := s.Model(ctx, haiku.ID)
	if err != nil || gotModel.Key != "claude-haiku-5-5" || gotModel.State != StateRetired {
		t.Fatalf("Model(%d) = %+v, %v", haiku.ID, gotModel, err)
	}
}

func TestAddCustomValidatesAndRejectsDuplicates(t *testing.T) {
	s := newService(openStore(t), nil)
	merge(t, s)
	ctx := context.Background()

	_, err := s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "claude", DisplayName: "Again"})
	wantCode(t, err, errs.ErrConflict)
	_, err = s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "Bad Key", DisplayName: "X"})
	wantCode(t, err, errs.ErrInvalidInput)
	_, err = s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "x", DisplayName: "   "})
	wantCode(t, err, errs.ErrInvalidInput)
	_, err = s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "x", DisplayName: "X\x1b[31m"})
	wantCode(t, err, errs.ErrInvalidInput)
	_, err = s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "x", DisplayName: strings.Repeat("a", MaxNameRunes+1)})
	wantCode(t, err, errs.ErrTooLarge)
	_, err = s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "x", DisplayName: "X", Detect: Signs{Env: []string{""}}})
	wantCode(t, err, errs.ErrInvalidInput)

	added, err := s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "aider", DisplayName: " Aider "})
	if err != nil {
		t.Fatalf("AddCustomProduct: %v", err)
	}
	if added.DisplayName != "Aider" || added.Source != SourceCustom || added.State != StateCurrent || added.UpdatedBy != 0 {
		t.Fatalf("added = %+v", added)
	}

	claude := findProduct(t, list(t, s, false), "claude")
	_, err = s.AddCustomModel(ctx, write.Meta{}, NewModel{ProductID: claude.ID, Key: "claude-opus-5-5", DisplayName: "Dup"})
	wantCode(t, err, errs.ErrConflict)
	_, err = s.AddCustomModel(ctx, write.Meta{}, NewModel{ProductID: 9999, Key: "m", DisplayName: "M"})
	wantCode(t, err, errs.ErrNotFound)
	model, err := s.AddCustomModel(ctx, write.Meta{}, NewModel{ProductID: added.ID, Key: "claude-opus-5-5", DisplayName: "Same key, other product"})
	if err != nil {
		t.Fatalf("AddCustomModel: %v", err)
	}
	if model.ProductID != added.ID || model.Source != SourceCustom {
		t.Fatalf("model = %+v", model)
	}

	if err := s.RetireProduct(ctx, write.Meta{}, added.ID); err != nil {
		t.Fatalf("RetireProduct: %v", err)
	}
	_, err = s.AddCustomModel(ctx, write.Meta{}, NewModel{ProductID: added.ID, Key: "m2", DisplayName: "M2"})
	wantCode(t, err, errs.ErrInvalidInput)
}

func TestEditChangesNamesAndSigns(t *testing.T) {
	s := newService(openStore(t), nil)
	merge(t, s)
	ctx := context.Background()
	added, err := s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "aider", DisplayName: "Aider", Detect: Signs{Env: []string{"AIDER"}}})
	if err != nil {
		t.Fatalf("AddCustomProduct: %v", err)
	}
	name := "Aider Chat"
	edited, err := s.EditProduct(ctx, write.Meta{}, added.ID, ProductEdit{DisplayName: &name})
	if err != nil {
		t.Fatalf("EditProduct: %v", err)
	}
	if edited.DisplayName != "Aider Chat" || !slices.Equal(edited.Detect.Env, []string{"AIDER"}) || edited.UpdatedAt <= added.UpdatedAt {
		t.Fatalf("edited = %+v", edited)
	}
	edited, err = s.EditProduct(ctx, write.Meta{}, added.ID, ProductEdit{Detect: &Signs{}})
	if err != nil {
		t.Fatalf("EditProduct detect: %v", err)
	}
	if edited.DisplayName != "Aider Chat" || !edited.Detect.Empty() {
		t.Fatalf("edited = %+v", edited)
	}
	empty := ""
	_, err = s.EditProduct(ctx, write.Meta{}, added.ID, ProductEdit{DisplayName: &empty})
	wantCode(t, err, errs.ErrInvalidInput)
	_, err = s.EditProduct(ctx, write.Meta{}, 9999, ProductEdit{DisplayName: &name})
	wantCode(t, err, errs.ErrNotFound)

	opus := findModel(t, findProduct(t, list(t, s, false), "claude"), "claude-opus-5-5")
	model, err := s.EditModel(ctx, write.Meta{}, opus.ID, "Opus")
	if err != nil || model.DisplayName != "Opus" {
		t.Fatalf("EditModel = %+v, %v", model, err)
	}
	_, err = s.EditModel(ctx, write.Meta{}, 9999, "X")
	wantCode(t, err, errs.ErrNotFound)
}

func TestSignLimits(t *testing.T) {
	s := newService(openStore(t), nil)
	ctx := context.Background()
	target, err := s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: "target", DisplayName: "Target"})
	if err != nil {
		t.Fatalf("AddCustomProduct: %v", err)
	}
	full := slices.Repeat([]string{"S"}, MaxListSigns)
	over := slices.Repeat([]string{"S"}, MaxListSigns+1)
	longest := []string{strings.Repeat("S", MaxSignBytes)}
	tooLong := []string{strings.Repeat("S", MaxSignBytes+1)}
	const tooLongReason = "each sign must be 1 to 100 bytes with no control characters"
	cases := []struct {
		key    string
		signs  Signs
		reason string
	}{
		{"full-lists", Signs{Env: full, EnvPrefixes: full, Processes: full}, ""},
		{"longest-signs", Signs{Env: longest, EnvPrefixes: longest, Processes: longest}, ""},
		{"env-over", Signs{Env: over}, "env must hold at most 32 signs"},
		{"env-prefixes-over", Signs{EnvPrefixes: over}, "env_prefixes must hold at most 32 signs"},
		{"processes-over", Signs{Processes: over}, "processes must hold at most 32 signs"},
		{"env-too-long", Signs{Env: tooLong}, tooLongReason},
		{"env-prefix-too-long", Signs{EnvPrefixes: tooLong}, tooLongReason},
		{"process-too-long", Signs{Processes: tooLong}, tooLongReason},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			_, addErr := s.AddCustomProduct(ctx, write.Meta{}, NewProduct{Key: tc.key, DisplayName: "X", Detect: tc.signs})
			_, editErr := s.EditProduct(ctx, write.Meta{}, target.ID, ProductEdit{Detect: &tc.signs})
			for name, err := range map[string]error{"AddCustomProduct": addErr, "EditProduct": editErr} {
				if tc.reason == "" {
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					continue
				}
				wantCode(t, err, errs.ErrInvalidInput)
				if d, ok := errs.DetailsOf(err); !ok || d.Field != "detect" || d.Reason != tc.reason {
					t.Fatalf("%s details = %+v, want field detect and reason %q", name, d, tc.reason)
				}
			}
		})
	}
}

func TestRetireUnknownIsNotFound(t *testing.T) {
	s := newService(openStore(t), nil)
	merge(t, s)
	wantCode(t, s.RetireProduct(context.Background(), write.Meta{}, 9999), errs.ErrNotFound)
	wantCode(t, s.RetireModel(context.Background(), write.Meta{}, 9999), errs.ErrNotFound)
	_, err := s.Product(context.Background(), 9999)
	wantCode(t, err, errs.ErrNotFound)
	_, err = s.Model(context.Background(), 9999)
	wantCode(t, err, errs.ErrNotFound)
}

func TestEditRecordsTheAccount(t *testing.T) {
	st := openStore(t)
	s := newService(st, nil)
	merge(t, s)
	_, err := st.Task.Writer.Exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (7, 'ann', 'ann', 'human', 0)`)
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}
	ctx := context.Background()
	added, err := s.AddCustomProduct(ctx, human7, NewProduct{Key: "aider", DisplayName: "Aider"})
	if err != nil || added.UpdatedBy != 7 {
		t.Fatalf("AddCustomProduct = %+v, %v", added, err)
	}
	if err := s.RetireProduct(ctx, human7, added.ID); err != nil {
		t.Fatalf("RetireProduct: %v", err)
	}
	got, err := s.Product(ctx, added.ID)
	if err != nil || got.UpdatedBy != 7 || got.State != StateRetired {
		t.Fatalf("Product = %+v, %v", got, err)
	}
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"claude from CLAUDECODE", map[string]string{"CLAUDECODE": "1"}, "claude"},
		{"claude from entrypoint", map[string]string{"CLAUDE_CODE_ENTRYPOINT": "cli"}, "claude"},
		{"codex prefix", map[string]string{"CODEX_HOME": "/home/a/.codex"}, "codex"},
		{"gemini", map[string]string{"GEMINI_CLI": "1"}, "gemini"},
		{"copilot from COPILOT_CLI", map[string]string{"COPILOT_CLI": "1"}, "copilot"},
		{"copilot from session ID", map[string]string{"COPILOT_AGENT_SESSION_ID": "x"}, "copilot"},
		{"copilot setting is not a sign", map[string]string{"COPILOT_HOME": "/home/a/.copilot"}, ""},
		{"copilot prefix", map[string]string{"GITHUB_COPILOT_TOKEN": "x"}, "copilot"},
		{"first match wins", map[string]string{"GITHUB_COPILOT_TOKEN": "x", "CLAUDECODE": "1"}, "claude"},
		{"empty value is not a sign", map[string]string{"CLAUDECODE": ""}, ""},
		{"nothing matches", map[string]string{"PATH": "/usr/bin"}, ""},
		{"nil env", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Detect(tc.env); got != tc.want {
				t.Fatalf("Detect(%v) = %q, want %q", tc.env, got, tc.want)
			}
		})
	}
}

var human7 = write.Meta{ActorID: 7, Interface: write.InterfaceWeb}

type activityRow struct {
	action   string
	field    string
	actor    int64
	board    bool
	newValue string
}

func activity(t *testing.T, st *store.Store) []activityRow {
	t.Helper()
	rows, err := st.Task.Reader.Query(`SELECT action, coalesce(field, ''), coalesce(actor_id, 0), board_id IS NOT NULL, coalesce(new_value, '') FROM activity ORDER BY id`)
	if err != nil {
		t.Fatalf("query activity: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []activityRow
	for rows.Next() {
		var r activityRow
		if err := rows.Scan(&r.action, &r.field, &r.actor, &r.board, &r.newValue); err != nil {
			t.Fatalf("scan activity: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("activity rows: %v", err)
	}
	return out
}

func actions(rows []activityRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.action
		if r.field != "" {
			out[i] += ":" + r.field
		}
	}
	return out
}

func TestWritesRecordInstanceLevelActivity(t *testing.T) {
	st := openStore(t)
	s := newService(st, nil)
	merge(t, s)
	merge(t, s)
	if _, err := st.Task.Writer.Exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (7, 'ann', 'ann', 'human', 0)`); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	ctx := context.Background()
	p, err := s.AddCustomProduct(ctx, human7, NewProduct{Key: "aider", DisplayName: "Aider"})
	if err != nil {
		t.Fatalf("AddCustomProduct: %v", err)
	}
	m, err := s.AddCustomModel(ctx, human7, NewModel{ProductID: p.ID, Key: "aider-1", DisplayName: "Aider 1"})
	if err != nil {
		t.Fatalf("AddCustomModel: %v", err)
	}
	name := "Aider Chat"
	if _, err := s.EditProduct(ctx, human7, p.ID, ProductEdit{DisplayName: &name, Detect: &Signs{Env: []string{"AIDER"}}}); err != nil {
		t.Fatalf("EditProduct: %v", err)
	}
	if _, err := s.EditProduct(ctx, human7, p.ID, ProductEdit{DisplayName: &name}); err != nil {
		t.Fatalf("EditProduct no-op: %v", err)
	}
	if _, err := s.EditModel(ctx, human7, m.ID, "Aider One"); err != nil {
		t.Fatalf("EditModel: %v", err)
	}
	for range 2 {
		if err := s.RetireModel(ctx, human7, m.ID); err != nil {
			t.Fatalf("RetireModel: %v", err)
		}
		if err := s.RetireProduct(ctx, human7, p.ID); err != nil {
			t.Fatalf("RetireProduct: %v", err)
		}
	}

	rows := activity(t, st)
	want := []string{
		ActionMerge,
		ActionProductAdd,
		ActionModelAdd,
		ActionProductEdit + ":display_name",
		ActionProductEdit + ":detect",
		ActionModelEdit + ":display_name",
		ActionModelRetire + ":state",
		ActionProductRetire + ":state",
	}
	if got := actions(rows); !slices.Equal(got, want) {
		t.Fatalf("activity = %v, want %v", got, want)
	}
	if rows[0].actor != 0 || !strings.Contains(rows[0].newValue, `"products_added":5`) {
		t.Fatalf("merge entry = %+v", rows[0])
	}
	for _, r := range rows {
		if r.board {
			t.Fatalf("%s has a board, want an instance-level entry", r.action)
		}
		if r.action != ActionMerge && r.actor != 7 {
			t.Fatalf("%s actor = %d, want 7", r.action, r.actor)
		}
	}
}

func TestAddCustomReplaysARequestKey(t *testing.T) {
	st := openStore(t)
	s := newService(st, nil)
	merge(t, s)
	if _, err := st.Task.Writer.Exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (7, 'ann', 'ann', 'human', 0)`); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	meta := human7
	meta.RequestKey = "add-aider"
	meta.RequestHash = write.RequestHash("POST", "/api/v1/catalogue/products", []byte(`{"key":"aider"}`))
	ctx := context.Background()
	first, err := s.AddCustomProduct(ctx, meta, NewProduct{Key: "aider", DisplayName: "Aider"})
	if err != nil {
		t.Fatalf("AddCustomProduct: %v", err)
	}
	again, err := s.AddCustomProduct(ctx, meta, NewProduct{Key: "aider", DisplayName: "Aider"})
	if err != nil {
		t.Fatalf("AddCustomProduct replay: %v", err)
	}
	if first.ID != again.ID || first.Key != again.Key || first.UpdatedAt != again.UpdatedAt {
		t.Fatalf("replay = %+v, want %+v", again, first)
	}
	if got := actions(activity(t, st)); !slices.Equal(got, []string{ActionMerge, ActionProductAdd}) {
		t.Fatalf("activity = %v", got)
	}
}
