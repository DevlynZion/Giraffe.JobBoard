package export

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/fsperm"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	folderMode = 0o700
	fileMode   = 0o600
)

var blobPattern = regexp.MustCompile(`"blob":"([0-9a-f]{64})"`)

type Options struct {
	Board      string
	AppVersion string
	Now        time.Time
}

type Exported struct {
	Path     string
	Manifest Manifest
}

type exporter struct {
	ctx      context.Context
	q        *store.Queries
	root     *os.Root
	path     string
	tables   map[string]store.PortableTable
	boardID  int64
	wanted   map[string]map[int64]bool
	texts    map[string]bool
	manifest Manifest
	files    map[string]ManifestFile
	written  []string
}

func Write(ctx context.Context, st *store.Store, dir string, opts Options) (out Exported, err error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return Exported{}, fmt.Errorf("export: %q: %w", dir, err)
	}
	created, err := makeEmpty(path)
	if err != nil {
		return Exported{}, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return Exported{}, fmt.Errorf("export: %w", err)
	}
	e := &exporter{
		ctx: ctx, root: root, path: path, tables: tables(), wanted: map[string]map[int64]bool{}, texts: map[string]bool{}, files: map[string]ManifestFile{},
		manifest: Manifest{Format: FormatName, FormatVersion: FormatVersion, AppVersion: opts.AppVersion, ExportedAt: opts.Now.UnixMilli(), Scope: ScopeInstance, Boards: []string{}},
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, e.discard())
		}
		err = errors.Join(err, root.Close())
		if err != nil && created {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	err = st.ReadTx(ctx, func(q *store.Queries) error {
		e.q = q
		return e.run(strings.ToUpper(strings.TrimSpace(opts.Board)))
	})
	if err != nil {
		return Exported{}, err
	}
	return Exported{Path: path, Manifest: e.manifest}, nil
}

func makeEmpty(path string) (created bool, err error) {
	entries, err := os.ReadDir(path)
	if err == nil {
		if len(entries) > 0 {
			return false, refused("the folder %s is not empty; name a new one", path)
		}
		return false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("export: %w", err)
	}
	if err := os.Mkdir(path, folderMode); err != nil {
		return false, fmt.Errorf("export: %w", err)
	}
	if _, err := fsperm.OwnerOnlyDir(path); err != nil {
		return false, errors.Join(fmt.Errorf("export: %w", err), os.Remove(path))
	}
	return true, nil
}

func (e *exporter) discard() error {
	var failed error
	for _, name := range e.written {
		failed = errors.Join(failed, e.root.Remove(name))
	}
	return failed
}

func (e *exporter) run(board string) error {
	instance, err := e.q.GetInstance(e.ctx)
	if err != nil {
		return fmt.Errorf("export: read the instance: %w", err)
	}
	e.manifest.Instance = ManifestInstance{UID: instance.InstanceUid, Name: instance.Name, ClockITime: instance.ClockItime}
	if board != "" {
		e.manifest.Scope = ScopeBoard
		e.boardID, err = e.q.GetExportBoard(e.ctx, board)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})
		}
		if err != nil {
			return fmt.Errorf("export: read the board: %w", err)
		}
	}
	e.manifest.LastIDs = map[string]int64{}
	for name, t := range e.tables {
		if !t.KeepsIDs {
			continue
		}
		last, err := t.HighestID(e.ctx, e.q)
		if err != nil {
			return err
		}
		if last < 0 || last > maxID {
			return refused("the last ID of %s is %d, but the export format allows only up to %d", name, last, int64(maxID))
		}
		e.manifest.LastIDs[name] = last
	}
	for _, name := range []string{"boards.jsonl", "settings.jsonl", "clearouts.jsonl", "tickets.jsonl", "claims.jsonl", "history.jsonl", "pull-requests.jsonl", "texts.jsonl"} {
		if err := e.writeFile(name); err != nil {
			return err
		}
	}
	if err := e.followAccounts(); err != nil {
		return err
	}
	for _, name := range []string{"accounts.jsonl", "catalogue.jsonl"} {
		if err := e.writeFile(name); err != nil {
			return err
		}
	}
	for _, g := range groups {
		e.manifest.Files = append(e.manifest.Files, e.files[g.name])
	}
	return e.writeManifest()
}

func (e *exporter) followAccounts() error {
	if e.boardID == 0 {
		return nil
	}
	accounts := map[int64]store.Row{}
	err := e.tables["account"].EachRow(e.ctx, e.q, e.boardID, func(row store.Row) error {
		if id, ok := row["id"].(int64); ok {
			accounts[id] = row
		}
		return nil
	})
	if err != nil {
		return err
	}
	var follow func(id int64)
	seen := map[int64]bool{}
	follow = func(id int64) {
		if seen[id] {
			return
		}
		seen[id] = true
		e.want("account", id)
		for _, by := range []string{"created_by", "disabled_by"} {
			if next, ok := accounts[id][by].(int64); ok {
				follow(next)
			}
		}
		if product, ok := accounts[id]["agent_product_id"].(int64); ok {
			e.want("ai_product", product)
		}
	}
	named := e.wanted["account"]
	e.wanted["account"] = map[int64]bool{}
	for id := range named {
		follow(id)
	}
	return e.tables["ai_model"].EachRow(e.ctx, e.q, e.boardID, func(row store.Row) error {
		if id, ok := row["id"].(int64); ok && e.wanted["ai_model"][id] {
			if product, ok := row["product_id"].(int64); ok {
				e.want("ai_product", product)
			}
		}
		return nil
	})
}

func (e *exporter) want(table string, id int64) {
	if e.wanted[table] == nil {
		e.wanted[table] = map[int64]bool{}
	}
	e.wanted[table][id] = true
}

func (e *exporter) keep(table string, row store.Row) bool {
	id, _ := row["id"].(int64)
	switch table {
	case "text_blob":
		hash, _ := row["hash"].([]byte)
		return e.texts[hex.EncodeToString(hash)]
	case "pull_request":
		return e.wanted[table][id]
	case "account", "ai_product", "ai_model":
		return e.boardID == 0 || e.wanted[table][id]
	}
	return true
}

func (e *exporter) note(t store.PortableTable, row store.Row) {
	for _, c := range t.Columns {
		switch value := row[c.Name].(type) {
		case int64:
			if c.Kind == store.ColumnReference {
				e.want(c.Target, value)
			}
		case []byte:
			if c.Target != "" {
				e.texts[hex.EncodeToString(value)] = true
			}
		case string:
			if c.Kind == store.ColumnJSON {
				for _, match := range blobPattern.FindAllStringSubmatch(value, -1) {
					e.texts[match[1]] = true
				}
			}
		}
	}
	if key, ok := row["key"].(string); ok && t.Name == "board" {
		e.manifest.Boards = append(e.manifest.Boards, key)
	}
}

func checkIDs(t store.PortableTable, row store.Row) error {
	for _, c := range t.Columns {
		id, ok := row[c.Name].(int64)
		if !ok || c.Kind != store.ColumnID && c.Kind != store.ColumnReference || id >= 1 && id <= maxID {
			continue
		}
		if c.Kind == store.ColumnReference {
			return refused("%s.%s names the ID %d of %s, but the export format allows only IDs from 1 to %d", t.Name, c.Name, id, c.Target, int64(maxID))
		}
		return refused("%s has the ID %d, but the export format allows only IDs from 1 to %d", t.Name, id, int64(maxID))
	}
	if t.Name != "activity" {
		return nil
	}
	for _, item := range itemIDsOf(row) {
		if _, ok := item.number(); !ok {
			return refused("%s.%s of the entry %d names an ID of %s that is not from 1 to %d, as the export format needs", t.Name, item.column, number(row, "id"), item.table, int64(maxID))
		}
	}
	return nil
}

func (e *exporter) writeFile(name string) error {
	out := ManifestFile{Name: name, Rows: map[string]int64{}}
	hash := sha256.New()
	err := e.create(name, func(w io.Writer) error {
		buffered := bufio.NewWriter(io.MultiWriter(w, hash))
		for _, g := range groups {
			if g.name != name {
				continue
			}
			for _, table := range g.tables {
				t := e.tables[table]
				out.Rows[table] = 0
				err := t.EachRow(e.ctx, e.q, e.boardID, func(row store.Row) error {
					if !e.keep(table, row) {
						return nil
					}
					if err := checkIDs(t, row); err != nil {
						return err
					}
					e.note(t, row)
					data, err := encodeLine(t, row)
					if err != nil {
						return err
					}
					out.Rows[table]++
					out.Bytes += int64(len(data))
					_, err = buffered.Write(data)
					return err
				})
				if err != nil {
					return err
				}
			}
		}
		return buffered.Flush()
	})
	if err != nil {
		return err
	}
	out.SHA256 = hex.EncodeToString(hash.Sum(nil))
	e.files[name] = out
	return nil
}

func (e *exporter) writeManifest() error {
	data, err := json.MarshalIndent(e.manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("export: encode the manifest: %w", err)
	}
	return e.create(ManifestFileName, func(w io.Writer) error {
		_, err := w.Write(append(data, '\n'))
		return err
	})
}

func (e *exporter) create(name string, fill func(w io.Writer) error) error {
	file, err := e.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	e.written = append(e.written, name)
	if _, err := fsperm.OwnerOnlyFile(filepath.Join(e.path, name)); err != nil {
		return errors.Join(fmt.Errorf("export: %w", err), file.Close())
	}
	if err := errors.Join(fill(file), file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("export: write %s: %w", name, err)
	}
	return nil
}
