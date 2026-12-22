package ticket

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	FieldLabel   = "label"
	FieldHolder  = "holder"
	FieldBlocked = "blocked"
	FieldFlagged = "flagged"
	FieldEpic    = "epic"
	FieldQuery   = "q"
)

const sectionClosed Column = "closed"

var (
	openSections = []Column{Backlog, Ready, InProgress, Review}
	boardColumns = []Column{Backlog, Ready, InProgress, Review, Done}
	allSections  = append(slices.Clone(boardColumns), sectionClosed)
)

type Filter struct {
	Columns  []string
	Label    string
	Priority string
	Assignee string
	Holder   string
	AIAgent  string
	Blocked  *bool
	Flagged  *bool
	Epic     string
	Text     string
}

type filterInput struct {
	columns  []Column
	label    string
	priority sql.NullInt64
	assignee string
	holder   string
	aiAgent  string
	blocked  sql.NullInt64
	flagged  sql.NullInt64
	epic     string
	search   string
}

type filterIDs struct {
	assignee sql.NullInt64
	holder   sql.NullInt64
	product  sql.NullInt64
	epic     sql.NullInt64
}

func (f Filter) parse(known []Column) (filterInput, error) {
	in := filterInput{
		label:    strings.TrimSpace(f.Label),
		assignee: strings.TrimSpace(f.Assignee),
		holder:   strings.TrimSpace(f.Holder),
		aiAgent:  strings.TrimSpace(f.AIAgent),
		blocked:  nullBool(f.Blocked),
		flagged:  nullBool(f.Flagged),
		epic:     strings.TrimSpace(f.Epic),
	}
	var err error
	if in.columns, err = filterColumns(f.Columns, known); err != nil {
		return filterInput{}, err
	}
	if in.label != "" {
		if err := validate.LabelName(in.label); err != nil {
			return filterInput{}, err
		}
	}
	if strings.TrimSpace(f.Priority) != "" {
		p, ok := ParsePriority(f.Priority)
		if !ok {
			return filterInput{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldPriority, Reason: "must be urgent, high, medium or low"})
		}
		in.priority = sql.NullInt64{Int64: p.level(), Valid: true}
	}
	if in.search, err = matchExpression(f.Text); err != nil {
		return filterInput{}, err
	}
	return in, nil
}

func filterColumns(names []string, known []Column) ([]Column, error) {
	asked := make([]Column, 0, len(names))
	for _, name := range names {
		c := Column(strings.ToLower(strings.TrimSpace(name)))
		if c == "" {
			continue
		}
		if !slices.Contains(known, c) {
			return nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldColumn, Reason: "must be one of " + joinColumns(known, ", ")})
		}
		asked = append(asked, c)
	}
	out := make([]Column, 0, len(asked))
	for _, c := range known {
		if slices.Contains(asked, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func joinColumns(columns []Column, separator string) string {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = string(c)
	}
	return strings.Join(names, separator)
}

func matchExpression(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	if err := validate.SearchText(text); err != nil {
		return "", err
	}
	var phrases []string
	for _, word := range strings.Fields(text) {
		if strings.ContainsFunc(word, searchable) {
			phrases = append(phrases, `"`+strings.ReplaceAll(word, `"`, `""`)+`"`)
		}
	}
	if len(phrases) == 0 {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldQuery, Reason: "must hold at least one letter or digit"})
	}
	return strings.Join(phrases, " AND "), nil
}

func searchable(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func nullBool(v *bool) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	if *v {
		return sql.NullInt64{Int64: 1, Valid: true}
	}
	return sql.NullInt64{Valid: true}
}

func (in filterInput) resolve(ctx context.Context, q *store.Queries, b ticketBoard) (filterIDs, error) {
	var ids filterIDs
	var err error
	if ids.assignee, err = filterAccount(ctx, q, b, FieldAssignee, in.assignee); err != nil {
		return filterIDs{}, err
	}
	if ids.holder, err = filterAccount(ctx, q, b, FieldHolder, in.holder); err != nil {
		return filterIDs{}, err
	}
	if in.aiAgent != "" {
		p, err := q.GetEditAIProduct(ctx, in.aiAgent)
		if ids.product, err = foundID(p.ID, err, FieldAIAgent, fmt.Sprintf("%q is not an AI agent in the catalogue", in.aiAgent)); err != nil {
			return filterIDs{}, err
		}
	}
	if in.epic != "" {
		number, err := epicNumber(b.key, in.epic)
		if err != nil {
			return filterIDs{}, err
		}
		id, err := q.GetBoardEpicID(ctx, db.GetBoardEpicIDParams{BoardID: b.id, Number: number})
		if ids.epic, err = foundID(id, err, FieldEpic, fmt.Sprintf("board %s has no epic %s", b.key, strings.ToUpper(in.epic))); err != nil {
			return filterIDs{}, err
		}
	}
	return ids, nil
}

func filterAccount(ctx context.Context, q *store.Queries, b ticketBoard, field, name string) (sql.NullInt64, error) {
	if name == "" {
		return sql.NullInt64{}, nil
	}
	acc, err := q.GetEditAccount(ctx, db.GetEditAccountParams{BoardID: b.id, Name: name})
	return foundID(acc.ID, err, field, fmt.Sprintf("no account is named %q", name))
}

func foundID(id int64, err error, field, missing string) (sql.NullInt64, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return sql.NullInt64{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: missing})
	}
	if err != nil {
		return sql.NullInt64{}, fmt.Errorf("ticket: read filter %s: %w", field, err)
	}
	return sql.NullInt64{Int64: id, Valid: true}, nil
}

func epicRef(boardKey string, number int64) string {
	return boardKey + "-E" + strconv.FormatInt(number, 10)
}

func epicNumber(boardKey, ref string) (int64, error) {
	digits, ok := strings.CutPrefix(strings.ToUpper(ref), boardKey+"-E")
	number, err := strconv.ParseInt(digits, 10, 64)
	if !ok || err != nil || epicRef(boardKey, number) != strings.ToUpper(ref) || number < 1 {
		return 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldEpic, Reason: fmt.Sprintf("%q is not an epic ID of this board; expected %s-E<number>", ref, boardKey)})
	}
	return number, nil
}
