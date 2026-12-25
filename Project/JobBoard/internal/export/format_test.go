package export

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestEveryTableAndColumnIsExportedOrLeftOutOnPurpose(t *testing.T) {
	data, err := os.ReadFile("../../../../Document/Export-Format.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	var inFiles []string
	for _, g := range groups {
		inFiles = append(inFiles, g.tables...)
		if !strings.Contains(doc, "`"+g.name+"`") {
			t.Errorf("Export-Format.md does not name the file %s", g.name)
		}
	}
	exported := tables()
	if len(inFiles) != len(exported) {
		t.Errorf("the files have %d tables, the store lists %d", len(inFiles), len(exported))
	}
	notExported := store.TablesNotExported()
	i := newInstance(t, "uid", 1)
	var known []string
	for _, database := range []*store.Database{i.st.Task, i.st.Security} {
		rows, err := database.Reader.Query(`SELECT m.name, c.name FROM sqlite_schema m JOIN pragma_table_info(m.name) c
			WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND m.name NOT LIKE 'ticket_fts_%' ORDER BY m.name, c.cid`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var table, column string
			if err := rows.Scan(&table, &column); err != nil {
				t.Fatal(err)
			}
			spec, isExported := exported[table]
			if !slices.Contains(known, table) {
				known = append(known, table)
				if isExported == slices.Contains(notExported, table) {
					t.Errorf("the table %s must be in the files of an export or in the list of tables left out, and not in both", table)
				}
				if isExported != slices.Contains(inFiles, table) {
					t.Errorf("the table %s is not in exactly one file", table)
				}
				if !strings.Contains(doc, "`"+table+"`") {
					t.Errorf("Export-Format.md does not name the table %s", table)
				}
			}
			if !isExported {
				continue
			}
			isColumn := slices.ContainsFunc(spec.Columns, func(c store.PortableColumn) bool { return c.Name == column })
			if isColumn == slices.Contains(spec.LeftOut, column) {
				t.Errorf("the column %s.%s must be exported or left out, and not both", table, column)
			}
			if !strings.Contains(doc, "`"+column+"`") {
				t.Errorf("Export-Format.md does not name the column %s.%s", table, column)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
	}
	for name, spec := range exported {
		keeps := i.one("SELECT sql LIKE '%AUTOINCREMENT%' FROM sqlite_schema WHERE type = 'table' AND name = ?", name) == "1"
		if keeps != spec.KeepsIDs {
			t.Errorf("the table %s has KeepsIDs %v, but its own counter is %v", name, spec.KeepsIDs, keeps)
		}
	}
	for _, table := range slices.Concat(inFiles, notExported) {
		if !slices.Contains(known, table) {
			t.Errorf("the table %s does not exist", table)
		}
	}
}

func TestHasCycle(t *testing.T) {
	for name, c := range map[string]struct {
		blockers map[int64][]int64
		want     bool
	}{
		"none":      {map[int64][]int64{}, false},
		"chain":     {map[int64][]int64{3: {2}, 2: {1}}, false},
		"diamond":   {map[int64][]int64{4: {2, 3}, 2: {1}, 3: {1}}, false},
		"circle":    {map[int64][]int64{1: {2}, 2: {3}, 3: {1}}, true},
		"tail":      {map[int64][]int64{1: {2}, 2: {1}, 5: {1}, 2000: {7}}, true},
		"to itself": {map[int64][]int64{1: {1}}, true},
	} {
		if got := hasCycle(c.blockers); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
