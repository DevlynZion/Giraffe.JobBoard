package redact

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type subject struct {
	kind     Kind
	id       int64
	what     string
	boardID  int64
	boardKey string
	ticketID int64
	ticket   string
	epicID   int64
	epic     string
	version  []byte
	current  bool
	revision int64
	entries  []db.Activity
}

func (s subject) ref() string {
	if s.ticket != "" {
		return s.ticket
	}
	return s.epic
}

func (s subject) params(reason string) params {
	p := params{Type: s.kind, ID: s.id, Reason: reason}
	if s.kind == Description {
		p.Ticket, p.Epic, p.Version = s.ticket, s.epic, hex.EncodeToString(s.version)
	}
	return p
}

func (s subject) describe(reason string) string {
	what := s.what
	if s.kind == Description {
		what += fmt.Sprintf(" (version %s)", hex.EncodeToString(s.version)[:12])
	}
	return fmt.Sprintf("Permanently redact %s, reason: %s", what, reason)
}

func find(ctx context.Context, q *store.Queries, accountID int64, t Target) (subject, error) {
	switch {
	case t.Kind == Comment:
		return findComment(ctx, q, accountID, t.ID)
	case t.Kind == Activity:
		return findEntry(ctx, q, accountID, t.ID)
	case t.Epic != "":
		return findEpicDescription(ctx, q, accountID, t)
	default:
		return findTicketDescription(ctx, q, accountID, t)
	}
}

func findComment(ctx context.Context, q *store.Queries, accountID, id int64) (subject, error) {
	c, err := q.GetRedactionComment(ctx, db.GetRedactionCommentParams{ID: id, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return subject{}, noSuch("id", fmt.Sprintf("comment %d", id))
	}
	if err != nil {
		return subject{}, fmt.Errorf("redact: read comment %d: %w", id, err)
	}
	if c.RedactedAt.Valid {
		return subject{}, alreadyRedacted(fmt.Sprintf("comment %d", id))
	}
	s := subject{
		kind:     Comment,
		id:       id,
		boardID:  c.BoardID,
		boardKey: c.BoardKey,
		ticketID: c.TicketID,
		ticket:   ticket.Ref(c.BoardKey, c.TicketNumber),
		version:  c.BodyBlob,
		current:  true,
		revision: c.Revision,
	}
	s.what = fmt.Sprintf("comment %d by %s on %s, with all its versions", id, c.Author, s.ticket)
	s.entries, err = q.ListCommentEntries(ctx, db.ListCommentEntriesParams{TicketID: nullInt(c.TicketID), CommentID: id})
	if err != nil {
		return subject{}, fmt.Errorf("redact: read the history of comment %d: %w", id, err)
	}
	return s, nil
}

func findEntry(ctx context.Context, q *store.Queries, accountID, id int64) (subject, error) {
	row, err := q.GetRedactionEntry(ctx, db.GetRedactionEntryParams{ID: id, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return subject{}, noSuch("id", fmt.Sprintf("history entry %d", id))
	}
	if err != nil {
		return subject{}, fmt.Errorf("redact: read history entry %d: %w", id, err)
	}
	if row.RedactedAt.Valid {
		return subject{}, alreadyRedacted(fmt.Sprintf("history entry %d", id))
	}
	s := subject{
		kind:     Activity,
		id:       id,
		boardID:  row.BoardID.Int64,
		boardKey: row.BoardKey.String,
		ticketID: row.TicketID.Int64,
		epicID:   row.EpicID.Int64,
		entries:  []db.Activity{{ID: row.ID, BoardID: row.BoardID, At: row.At, ActorID: row.ActorID, OldValue: row.OldValue, NewValue: row.NewValue}},
	}
	place := "the instance"
	switch {
	case row.TicketNumber.Valid:
		s.ticket = ticket.Ref(s.boardKey, row.TicketNumber.Int64)
		place = s.ticket
	case row.EpicNumber.Valid:
		s.epic = epicRef(s.boardKey, row.EpicNumber.Int64)
		place = s.epic
	case row.BoardID.Valid:
		place = "board " + s.boardKey
	}
	s.what = fmt.Sprintf("history entry %d (%s) of %s", id, row.Action, place)
	return s, nil
}

func findTicketDescription(ctx context.Context, q *store.Queries, accountID int64, t Target) (subject, error) {
	key, number, err := ticket.ParseRef(t.Ticket)
	if err != nil {
		return subject{}, err
	}
	ref := ticket.Ref(key, number)
	row, err := q.GetMemberTicket(ctx, db.GetMemberTicketParams{Key: key, TicketNumber: number, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return subject{}, noSuch("ticket", "ticket "+ref)
	}
	if err != nil {
		return subject{}, fmt.Errorf("redact: read %s: %w", ref, err)
	}
	s := subject{kind: Description, boardID: row.BoardID, boardKey: row.BoardKey, ticketID: row.ID, ticket: ref}
	return s.withVersion(t.Version, row.DescriptionBlob, func(blobRef string) ([]db.Activity, error) {
		return q.ListTicketTextEntries(ctx, db.ListTicketTextEntriesParams{TicketID: nullInt(row.ID), BlobRef: blobRef})
	})
}

func findEpicDescription(ctx context.Context, q *store.Queries, accountID int64, t Target) (subject, error) {
	key, number, err := parseEpicRef(t.Epic)
	if err != nil {
		return subject{}, err
	}
	ref := epicRef(key, number)
	row, err := q.GetRedactionEpic(ctx, db.GetRedactionEpicParams{Key: key, EpicNumber: number, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return subject{}, noSuch("epic", "epic "+ref)
	}
	if err != nil {
		return subject{}, fmt.Errorf("redact: read %s: %w", ref, err)
	}
	s := subject{kind: Description, boardID: row.BoardID, boardKey: row.BoardKey, epicID: row.ID, epic: ref}
	return s.withVersion(t.Version, row.DescriptionBlob, func(blobRef string) ([]db.Activity, error) {
		return q.ListEpicTextEntries(ctx, db.ListEpicTextEntriesParams{EpicID: nullInt(row.ID), BlobRef: blobRef})
	})
}

func (s subject) withVersion(version string, current []byte, list func(blobRef string) ([]db.Activity, error)) (subject, error) {
	s.version = current
	if version != "" {
		hash, err := hex.DecodeString(strings.TrimSpace(version))
		if err != nil || len(hash) != len(write.TextHash("")) {
			return subject{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "version", Reason: "must be the hash of a description, 64 hexadecimal digits"})
		}
		s.version = hash
	}
	if len(s.version) == 0 {
		return subject{}, noSuch("description", "description: "+s.ref()+" has none")
	}
	s.current = string(s.version) == string(current)
	entries, err := list(blobRef(s.version))
	if err != nil {
		return subject{}, fmt.Errorf("redact: read the history of %s: %w", s.ref(), err)
	}
	if !s.current && len(entries) == 0 {
		return subject{}, noSuch("version", "description version of "+s.ref())
	}
	s.entries = entries
	s.what = "the current description of " + s.ref()
	if !s.current {
		s.what = "an earlier description of " + s.ref()
	}
	return s, nil
}

func parseEpicRef(id string) (string, int64, error) {
	key, digits, ok := strings.Cut(strings.ToUpper(strings.TrimSpace(id)), "-E")
	if ok {
		if key, number, err := ticket.ParseRef(key + "-" + digits); err == nil {
			return key, number, nil
		}
	}
	return "", 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: "epic", Reason: fmt.Sprintf("%q is not an epic ID; expected <KEY>-E<number>, e.g. GJ-E3", id)})
}

func epicRef(boardKey string, number int64) string {
	return boardKey + "-E" + strconv.FormatInt(number, 10)
}

func blobRef(hash []byte) string {
	return `"blob":"` + hex.EncodeToString(hash) + `"`
}

func noSuch(field, what string) error {
	return errs.With(errs.ErrNotFound, errs.Details{Field: field, Reason: "no such " + what})
}

func alreadyRedacted(what string) error {
	return errs.With(errs.ErrConflict, errs.Details{Field: "id", Reason: what + " is already redacted"})
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}
