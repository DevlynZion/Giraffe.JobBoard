package export

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionImport = "instance.import"
	EventImport  = "import"
)

var ErrNotInMaintenance = errs.With(errs.ErrConflict, errs.Details{Reason: "the instance is running: turn maintenance mode on with jobboard server maintenance on, or stop the instance"})

type ImportOptions struct {
	NeedsMaintenance bool
}

type Imported struct {
	InstanceUID     string
	InstanceName    string
	Boards          []string
	Rows            map[string]int64
	AccountsAdded   []string
	AccountsMatched []string
	HumansAdded     bool
	Settings        []string
}

type summary struct {
	Instance        string   `json:"instance_uid"`
	Boards          []string `json:"boards"`
	AccountsAdded   []string `json:"accounts_added"`
	AccountsMatched []string `json:"accounts_matched"`
	Settings        []string `json:"instance_settings"`
}

type modelKey struct {
	product int64
	key     string
}

type importer struct {
	w       *write.W
	ctx     context.Context
	q       *store.Queries
	st      *store.Store
	src     *source
	target  db.Instance
	out     Imported
	offsets map[string]int64
	lastID  map[string]int64
	mapped  map[string]map[int64]int64

	inserters map[string]*store.RowInserter
	products  map[string]int64
	models    map[modelKey]int64
	settings  map[string]bool
	boardKeys map[int64]string
	kinds     map[int64]string
	matched   map[int64]bool
	names     map[string]bool
	added     []store.Row
	blockers  map[int64][]int64
}

func Read(ctx context.Context, st *store.Store, p *write.Pipeline, dir string, opts ImportOptions) (out Imported, err error) {
	src, err := openSource(ctx, dir)
	if err != nil {
		return Imported{}, err
	}
	defer func() { err = errors.Join(err, src.root.Close()) }()
	_, err = p.Do(ctx, write.Meta{Interface: write.InterfaceCLI}, func(w *write.W) (write.Result, error) {
		i := &importer{
			w: w, ctx: ctx, q: w.Queries(), st: st, src: src,
			out:     Imported{InstanceUID: src.manifest.Instance.UID, InstanceName: src.manifest.Instance.Name, Boards: []string{}, Rows: map[string]int64{}, AccountsAdded: []string{}, AccountsMatched: []string{}, Settings: []string{}},
			offsets: map[string]int64{}, lastID: map[string]int64{}, inserters: map[string]*store.RowInserter{},
			mapped:   map[string]map[int64]int64{"account": {}, "ai_product": {}, "ai_model": {}, "pull_request": {}},
			products: map[string]int64{}, models: map[modelKey]int64{}, settings: map[string]bool{}, boardKeys: map[int64]string{},
			kinds: map[int64]string{}, matched: map[int64]bool{}, names: map[string]bool{}, blockers: map[int64][]int64{},
		}
		err := i.run(opts)
		for _, inserter := range i.inserters {
			err = errors.Join(err, inserter.Close())
		}
		out = i.out
		return write.Result{}, err
	})
	if err != nil {
		return Imported{}, err
	}
	return out, nil
}

func (i *importer) run(opts ImportOptions) error {
	if err := i.prepare(opts); err != nil {
		return err
	}
	for _, g := range groups {
		if err := i.src.eachRow(i.ctx, g, i.row); err != nil {
			return err
		}
		if g.name == "accounts.jsonl" {
			if err := i.insertAccounts(); err != nil {
				return err
			}
		}
	}
	return i.finish()
}

func (i *importer) prepare(opts ImportOptions) error {
	var err error
	if i.target, err = i.q.GetInstance(i.ctx); err != nil {
		return fmt.Errorf("export: read the instance: %w", err)
	}
	if opts.NeedsMaintenance && i.target.Maintenance == 0 {
		return ErrNotInMaintenance
	}
	if err := store.DeferReferences(i.ctx, i.q); err != nil {
		return err
	}
	for name, t := range i.src.tables {
		if i.offsets[name], err = t.HighestID(i.ctx, i.q); err != nil {
			return err
		}
		if i.inserters[name], err = t.Inserter(i.ctx, i.q, filledColumns[name]...); err != nil {
			return err
		}
	}
	products, err := i.q.ListAiProducts(i.ctx)
	if err != nil {
		return fmt.Errorf("export: read the catalogue: %w", err)
	}
	for _, p := range products {
		i.products[p.ProductKey] = p.ID
	}
	models, err := i.q.ListAiModels(i.ctx)
	if err != nil {
		return fmt.Errorf("export: read the catalogue: %w", err)
	}
	for _, m := range models {
		i.models[modelKey{m.ProductID, m.ModelKey}] = m.ID
	}
	own, err := i.q.ListInstanceSettings(i.ctx)
	if err != nil {
		return fmt.Errorf("export: read the settings: %w", err)
	}
	for _, s := range own {
		i.settings[s.Key] = true
	}
	return nil
}

var filledColumns = map[string][]string{
	"account":      {"name_skeleton", "last_active_itime"},
	"claim":        {"epoch"},
	"review_claim": {"epoch"},
}

func (i *importer) row(t store.PortableTable, row store.Row) error {
	if check := checks[t.Name]; check != nil {
		if err := check(row); err != nil {
			return err
		}
	}
	if err := i.takeID(t, row); err != nil {
		return err
	}
	if t.Name == "account" {
		return i.mapAccount(row)
	}
	if err := i.translate(t, row); err != nil {
		return err
	}
	skip, err := i.special(t.Name, row)
	if err != nil || skip {
		return err
	}
	return i.insert(t.Name, row)
}

func (i *importer) insert(table string, row store.Row) error {
	if err := i.inserters[table].Insert(i.ctx, row); err != nil {
		return err
	}
	i.out.Rows[table]++
	return nil
}

func (i *importer) takeID(t store.PortableTable, row store.Row) error {
	if len(t.Columns) == 0 || t.Columns[0].Kind != store.ColumnID {
		return nil
	}
	id := number(row, "id")
	if id <= i.lastID[t.Name] {
		return refused("the IDs of a table must be given and rise")
	}
	i.lastID[t.Name] = id
	if i.offsets[t.Name]+id > maxNumber {
		return refused("the ID %d is too high to import", id)
	}
	return nil
}

func (i *importer) translate(t store.PortableTable, row store.Row) error {
	for _, c := range t.Columns {
		n, ok := row[c.Name].(int64)
		if !ok {
			continue
		}
		switch c.Kind {
		case store.ColumnID:
			if i.mapped[t.Name] == nil {
				row[c.Name] = n + i.offsets[t.Name]
			}
		case store.ColumnReference:
			if ids := i.mapped[c.Target]; ids == nil {
				row[c.Name] = n + i.offsets[c.Target]
			} else if to, ok := ids[n]; ok {
				row[c.Name] = to
			} else {
				return refused("%s names a row of %s that is not in the export", c.Name, c.Target)
			}
		case store.ColumnInstanceTime:
			row[c.Name] = n - i.src.manifest.Instance.ClockITime + i.target.ClockItime
		}
	}
	return nil
}

func (i *importer) match(table string, row store.Row, existing int64, found bool) (skip bool) {
	id := number(row, "id")
	if !found {
		existing = id + i.offsets[table]
	}
	i.mapped[table][id] = existing
	row["id"] = existing
	return found
}

func (i *importer) special(table string, row store.Row) (skip bool, err error) {
	switch table {
	case "ai_product":
		key := str(row, "product_key")
		existing, found := i.products[key]
		skip = i.match(table, row, existing, found)
		i.products[key] = number(row, "id")
	case "ai_model":
		key := modelKey{number(row, "product_id"), str(row, "model_key")}
		existing, found := i.models[key]
		skip = i.match(table, row, existing, found)
		i.models[key] = number(row, "id")
	case "pull_request":
		existing, err := i.q.FindPullRequest(i.ctx, db.FindPullRequestParams{RepoGithubID: number(row, "repo_github_id"), Number: number(row, "number")})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("export: look up a pull request: %w", err)
		}
		return i.match(table, row, existing, err == nil), nil
	case "text_blob":
		return true, i.putText(row)
	case "board":
		return false, i.takeBoard(row)
	case "board_key_reservation":
		return i.takeKey(row)
	case "board_member":
		if account := number(row, "account_id"); i.matched[account] {
			row["triage"] = int64(0)
		}
	case "instance_setting":
		if i.src.manifest.Scope != ScopeInstance {
			return false, refused("the export of a board holds no instance settings")
		}
		key := str(row, "key")
		if !i.settings[key] {
			i.out.Settings = append(i.out.Settings, key)
		}
		return i.settings[key], nil
	case "dependency":
		ticket := number(row, "ticket_id")
		i.blockers[ticket] = append(i.blockers[ticket], number(row, "blocker_id"))
	case "claim", "review_claim":
		row["epoch"] = i.target.Epoch
		held := table == "review_claim" || str(row, "kind") == "claim" && i.kinds[number(row, "account_id")] == string(auth.KindAgent)
		if _, seen := row["last_seen_itime"]; held && !seen {
			row["last_seen_itime"] = i.target.ClockItime
		}
	case "activity":
		if _, onBoard := row["board_id"]; !onBoard && i.src.manifest.Scope != ScopeInstance {
			return false, refused("the export of a board holds no history of the instance")
		}
		return false, i.moveItemIDs(row)
	}
	return skip, nil
}

func (i *importer) putText(row store.Row) error {
	hash, _ := row["hash"].([]byte)
	content := str(row, "content")
	if len(content) > write.MaxTextBytes {
		return refused("the text is longer than %d bytes", write.MaxTextBytes)
	}
	if !bytes.Equal(hash, write.TextHash(content)) {
		return refused("the text does not match its hash")
	}
	if err := i.q.InsertTextBlob(i.ctx, db.InsertTextBlobParams{Hash: hash, Content: content, CreatedAt: number(row, "created_at")}); err != nil {
		return fmt.Errorf("export: store a text: %w", err)
	}
	i.out.Rows["text_blob"]++
	return nil
}

func (i *importer) takeBoard(row store.Row) error {
	key := str(row, "key")
	if err := board.CheckKeyNeverUsed(i.ctx, i.st, i.q, key); err != nil {
		return err
	}
	i.boardKeys[number(row, "id")] = key
	i.out.Boards = append(i.out.Boards, key)
	return nil
}

func (i *importer) takeKey(row store.Row) (skip bool, err error) {
	key := str(row, "key")
	if key == i.boardKeys[number(row, "board_id")] {
		return true, nil
	}
	if !board.ValidKey(key) {
		return false, refused("%q is not a board key", key)
	}
	return false, board.CheckKeyNeverUsed(i.ctx, i.st, i.q, key)
}

func (i *importer) mapAccount(row store.Row) error {
	name, id := str(row, "name"), number(row, "id")
	if i.names[name] {
		return refused("the account %s is there twice", name)
	}
	i.names[name] = true
	existing, err := i.q.GetAccountByName(i.ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		i.mapped["account"][id] = id + i.offsets["account"]
		i.kinds[id+i.offsets["account"]] = str(row, "kind")
		i.added = append(i.added, row)
		return nil
	}
	if err != nil {
		return fmt.Errorf("export: look up an account: %w", err)
	}
	if existing.Kind != str(row, "kind") {
		return errs.With(errs.ErrConflict, errs.Details{Field: "name", Reason: fmt.Sprintf("%s is the name of an account of another kind on this instance", name)})
	}
	i.mapped["account"][id] = existing.ID
	i.kinds[existing.ID] = existing.Kind
	i.matched[existing.ID] = true
	i.out.AccountsMatched = append(i.out.AccountsMatched, name)
	return nil
}

func (i *importer) insertAccounts() error {
	for _, row := range i.added {
		name := str(row, "name")
		skeleton := names.Skeleton(name)
		clashes, err := i.q.FindAccountNameClashes(i.ctx, db.FindAccountNameClashesParams{Name: name, NameSkeleton: skeleton})
		if err != nil {
			return fmt.Errorf("export: check an account name: %w", err)
		}
		if len(clashes) > 0 {
			return errs.With(errs.ErrConflict, errs.Details{Field: "name", Reason: fmt.Sprintf("the account %s of the export looks like the account %s", name, clashes[0])})
		}
		if err := i.translate(i.src.tables["account"], row); err != nil {
			return fmt.Errorf("the account %s: %w", name, err)
		}
		row["id"] = i.mapped["account"][number(row, "id")]
		row["name_skeleton"], row["last_active_itime"] = skeleton, i.target.ClockItime
		if err := i.insert("account", row); errors.Is(err, store.ErrRowRefused) {
			return refused("the account %s: %s", name, err)
		} else if err != nil {
			return err
		}
		i.out.AccountsAdded = append(i.out.AccountsAdded, name)
	}
	return nil
}

var itemIDs = map[string]struct{ key, table string }{
	"comment":  {"id", "comment"},
	"subtasks": {"id", "subtask"},
	"links":    {"id", "ticket_link"},
	"activity": {"activity", "activity"},
}

type itemID struct {
	column string
	key    string
	table  string
	value  map[string]json.RawMessage
}

func (item itemID) number() (id int64, ok bool) {
	err := json.Unmarshal(item.value[item.key], &id)
	return id, err == nil && id >= 1 && id <= maxID
}

func itemIDsOf(row store.Row) []itemID {
	item, ok := itemIDs[str(row, "field")]
	if strings.HasPrefix(str(row, "action"), "clearout.") {
		item, ok = struct{ key, table string }{"clearout", "clearout"}, true
	}
	if _, redacted := row["redacted_at"]; !ok || redacted {
		return nil
	}
	var found []itemID
	for _, column := range []string{"old_value", "new_value"} {
		var value map[string]json.RawMessage
		if json.Unmarshal([]byte(str(row, column)), &value) != nil || value[item.key] == nil {
			continue
		}
		found = append(found, itemID{column: column, key: item.key, table: item.table, value: value})
	}
	return found
}

func (i *importer) moveItemIDs(row store.Row) error {
	for _, item := range itemIDsOf(row) {
		id, ok := item.number()
		if !ok {
			return refused("%s holds an ID that is not one", item.column)
		}
		if i.src.tables[item.table].KeepsIDs {
			i.lastID[item.table] = max(i.lastID[item.table], id)
		}
		if i.offsets[item.table] == 0 {
			continue
		}
		item.value[item.key] = json.RawMessage(fmt.Sprint(id + i.offsets[item.table]))
		moved, err := json.Marshal(item.value)
		if err != nil {
			return fmt.Errorf("export: encode %s: %w", item.column, err)
		}
		row[item.column] = string(moved)
	}
	return nil
}

func (i *importer) finish() error {
	if !slices.Equal(i.out.Boards, i.src.manifest.Boards) {
		return refused("%s names other boards than the export holds", ManifestFileName)
	}
	if err := store.CheckReferences(i.ctx, i.q); err != nil {
		if errors.Is(err, store.ErrRowRefused) {
			return refused("%s", err)
		}
		return err
	}
	after := i.offsets["board"]
	problems, err := i.q.ListImportedBoardMismatches(i.ctx, after)
	if err != nil {
		return fmt.Errorf("export: check the boards: %w", err)
	}
	if len(problems) > 0 {
		return refused("%s", problems[0])
	}
	if hasCycle(i.blockers) {
		return refused("the dependencies of the tickets form a circle")
	}
	if err := i.q.RecountImportedBlockers(i.ctx, after); err != nil {
		return fmt.Errorf("export: count the open dependencies: %w", err)
	}
	if err := settings.CheckRules(i.ctx, i.q); err != nil {
		return fmt.Errorf("the settings of the export do not fit this instance: %w", err)
	}
	if err := i.keepRemovedIDs(); err != nil {
		return err
	}
	if err := i.addMembers(); err != nil {
		return err
	}
	if err := i.settleAccounts(); err != nil {
		return err
	}
	if err := i.q.CompactTicketSearch(i.ctx); err != nil {
		return fmt.Errorf("export: compact the search index: %w", err)
	}
	return i.record()
}

func hasCycle(blockers map[int64][]int64) bool {
	waiting, blocks := map[int64]int{}, map[int64][]int64{}
	for ticket, by := range blockers {
		waiting[ticket] = len(by)
		for _, blocker := range by {
			blocks[blocker] = append(blocks[blocker], ticket)
		}
	}
	var free []int64
	for blocker := range blocks {
		if waiting[blocker] == 0 {
			free = append(free, blocker)
		}
	}
	for len(free) > 0 {
		next := free[len(free)-1]
		free = free[:len(free)-1]
		for _, ticket := range blocks[next] {
			if waiting[ticket]--; waiting[ticket] == 0 {
				delete(waiting, ticket)
				free = append(free, ticket)
			}
		}
	}
	return len(waiting) > 0
}

func (i *importer) addMembers() error {
	for id := range i.boardKeys {
		err := i.q.AddHumansToBoard(i.ctx, db.AddHumansToBoardParams{BoardID: id, AddedAt: i.w.Now().UnixMilli()})
		if err != nil {
			return fmt.Errorf("export: add the humans to a board: %w", err)
		}
	}
	for _, row := range i.added {
		if str(row, "kind") != string(auth.KindHuman) {
			continue
		}
		i.out.HumansAdded = true
		if err := board.AddToAllBoards(i.w, number(row, "id")); err != nil {
			return err
		}
	}
	return nil
}

func (i *importer) settleAccounts() error {
	disabled := map[string]store.AccountState{}
	err := i.st.SecurityRead(i.ctx, func(sec *store.Security) error {
		known, err := sec.AccountStates(i.ctx)
		for _, state := range known {
			if state.State == store.AccountDisabled {
				disabled[state.AccountName] = state
			}
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, row := range i.added {
		if err := account.SettleImported(i.w, number(row, "id"), disabled[str(row, "name")]); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(i.matched)) {
		if err := account.SettleImported(i.w, id, store.AccountState{}); err != nil {
			return err
		}
	}
	return nil
}

func (i *importer) keepRemovedIDs() error {
	for name, t := range i.src.tables {
		if !t.KeepsIDs {
			continue
		}
		last := max(i.src.manifest.LastIDs[name], i.lastID[name])
		if last == 0 {
			continue
		}
		if i.offsets[name]+last > maxNumber {
			return refused("the last ID of %s is too high to import", name)
		}
		if err := t.RaiseLastID(i.ctx, i.q, i.offsets[name]+last); err != nil {
			return err
		}
	}
	return nil
}

func (i *importer) record() error {
	details := summary{Instance: i.out.InstanceUID, Boards: i.out.Boards, AccountsAdded: i.out.AccountsAdded, AccountsMatched: i.out.AccountsMatched, Settings: i.out.Settings}
	message := fmt.Sprintf("Imported %s from the instance %q", describeBoards(i.out.Boards), i.out.InstanceName)
	if err := i.w.Activity(write.ActivityEntry{Action: ActionImport, NewValue: details, Message: message}); err != nil {
		return err
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("export: event details: %w", err)
	}
	boards, err := i.q.ListImportedBoards(i.ctx, i.offsets["board"])
	if err != nil {
		return fmt.Errorf("export: read the imported boards: %w", err)
	}
	for _, b := range boards {
		if b.NextTicketNumber <= b.LastTicketNumber || b.NextEpicNumber <= b.LastEpicNumber {
			return refused("the next number of the board %s is already used", b.Key)
		}
	}
	return i.st.SecurityWrite(i.ctx, func(sec *store.Security) error {
		for _, b := range boards {
			if _, err := sec.EnsureHighWater(i.ctx, b.Key, store.CounterTicket, b.NextTicketNumber-1); err != nil {
				return err
			}
			if _, err := sec.EnsureHighWater(i.ctx, b.Key, store.CounterEpic, b.NextEpicNumber-1); err != nil {
				return err
			}
		}
		for _, row := range i.added {
			if str(row, "state") != string(store.AccountDisabled) {
				continue
			}
			if err := sec.RecordAccountState(i.ctx, str(row, "name"), store.AccountDisabled, str(row, "disabled_reason"), i.w.Now()); err != nil {
				return err
			}
		}
		return sec.AppendEvent(i.ctx, store.SecurityEvent{At: i.w.Now(), Event: EventImport, Interface: string(i.w.Meta().Interface), Details: raw})
	})
}

func describeBoards(keys []string) string {
	if len(keys) == 1 {
		return "the board " + keys[0]
	}
	return fmt.Sprintf("%d boards", len(keys))
}
