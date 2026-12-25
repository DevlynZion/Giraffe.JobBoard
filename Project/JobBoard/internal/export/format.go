package export

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	FormatName       = "jobboard-export"
	FormatVersion    = 1
	ManifestFileName = "manifest.json"
	ScopeInstance    = "instance"
	ScopeBoard       = "board"

	maxManifestBytes = 4 << 20
	maxLineBytes     = 16 << 20
	maxNumber        = 1 << 52
	maxID            = 1 << 48
	maxTimeMS        = 253402300799999
	maxTextRunes     = 200
)

type fileGroup struct {
	name   string
	tables []string
}

var groups = []fileGroup{
	{"catalogue.jsonl", []string{"ai_product", "ai_model"}},
	{"accounts.jsonl", []string{"account"}},
	{"texts.jsonl", []string{"text_blob"}},
	{"boards.jsonl", []string{"board", "board_key_reservation", "board_member"}},
	{"settings.jsonl", []string{"instance_setting", "board_setting"}},
	{"clearouts.jsonl", []string{"clearout"}},
	{"pull-requests.jsonl", []string{"pull_request"}},
	{"tickets.jsonl", []string{"label", "epic", "ticket", "ticket_label", "subtask", "ticket_link", "dependency", "comment"}},
	{"claims.jsonl", []string{"claim", "review_claim"}},
	{"history.jsonl", []string{"activity"}},
}

type Manifest struct {
	Format        string           `json:"format"`
	FormatVersion int              `json:"format_version"`
	AppVersion    string           `json:"app_version"`
	ExportedAt    int64            `json:"exported_at"`
	Scope         string           `json:"scope"`
	Instance      ManifestInstance `json:"instance"`
	Boards        []string         `json:"boards"`
	LastIDs       map[string]int64 `json:"last_ids"`
	Files         []ManifestFile   `json:"files"`
}

type ManifestInstance struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	ClockITime int64  `json:"clock_itime"`
}

type ManifestFile struct {
	Name   string           `json:"name"`
	Bytes  int64            `json:"bytes"`
	SHA256 string           `json:"sha256"`
	Rows   map[string]int64 `json:"rows"`
}

type line struct {
	Table string                     `json:"table"`
	Row   map[string]json.RawMessage `json:"row"`
}

func refused(format string, args ...any) error {
	return errs.With(errs.ErrInvalidInput, errs.Details{Reason: fmt.Sprintf(format, args...)})
}

func tables() map[string]store.PortableTable {
	byName := map[string]store.PortableTable{}
	for _, t := range store.PortableTables() {
		byName[t.Name] = t
	}
	return byName
}

func encodeLine(t store.PortableTable, row store.Row) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString(`{"table":"` + t.Name + `","row":{`)
	first := true
	for _, c := range t.Columns {
		value, ok := row[c.Name]
		if !ok {
			continue
		}
		if hash, ok := value.([]byte); ok {
			value = hex.EncodeToString(hash)
		}
		if text, ok := value.(string); ok && !utf8.ValidString(text) {
			return nil, fmt.Errorf("export: %s.%s holds text that is not UTF-8", t.Name, c.Name)
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.WriteString(`"` + c.Name + `":`)
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(value); err != nil {
			return nil, fmt.Errorf("export: encode %s.%s: %w", t.Name, c.Name, err)
		}
		out.Truncate(out.Len() - 1)
	}
	out.WriteString("}}\n")
	if out.Len() > maxLineBytes {
		return nil, fmt.Errorf("export: a row of %s is larger than the format allows", t.Name)
	}
	return out.Bytes(), nil
}

func decodeStrict(data []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

func decodeRow(t store.PortableTable, fields map[string]json.RawMessage) (store.Row, error) {
	row := store.Row{}
	known := 0
	for _, c := range t.Columns {
		raw, ok := fields[c.Name]
		if !ok {
			continue
		}
		known++
		value, err := decodeValue(c, raw)
		if err != nil {
			return nil, refused("%s %s", c.Name, err)
		}
		row[c.Name] = value
	}
	if known != len(fields) {
		return nil, refused("a field that %s does not have", t.Name)
	}
	return row, nil
}

func decodeValue(c store.PortableColumn, raw json.RawMessage) (any, error) {
	switch c.Kind {
	case store.ColumnText, store.ColumnJSON, store.ColumnHash:
		if len(raw) == 0 || raw[0] != '"' {
			return nil, errors.New("must be a string")
		}
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, errors.New("must be a string")
		}
		if c.Kind == store.ColumnJSON && !json.Valid([]byte(text)) {
			return nil, errors.New("must hold JSON")
		}
		if c.Kind == store.ColumnHash {
			hash, err := hex.DecodeString(text)
			if err != nil || len(hash) != 32 {
				return nil, errors.New("must be a SHA-256 in hexadecimal")
			}
			return hash, nil
		}
		return text, nil
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return nil, errors.New("must be a whole number")
	}
	low, high := int64(0), int64(maxNumber)
	switch c.Kind {
	case store.ColumnID, store.ColumnReference:
		low, high = 1, maxID
	case store.ColumnTime:
		high = maxTimeMS
	case store.ColumnInstanceTime:
		low = -maxNumber
	}
	if n < low || n > high {
		return nil, fmt.Errorf("must be from %d to %d", low, high)
	}
	return n, nil
}
