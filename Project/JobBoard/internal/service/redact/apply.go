package redact

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

var blobPattern = regexp.MustCompile(`"blob":"([0-9a-f]{64})"`)

type redactedEntry struct {
	Activity int64 `json:"activity"`
}

type redactedComment struct {
	ID   int64         `json:"id"`
	Body write.BlobRef `json:"body"`
}

type redactedDescription struct {
	Description write.BlobRef `json:"description"`
}

func apply(w *write.W, p auth.Principal, s subject, reason string) (Redaction, error) {
	r := Redaction{
		Kind:       s.kind,
		ID:         s.id,
		Ticket:     s.ticket,
		Epic:       s.epic,
		Tombstone:  Tombstone(p.Name, reason),
		Reason:     reason,
		RedactedBy: p.Name,
		RedactedAt: w.Now().UTC(),
		Entries:    make([]int64, 0, len(s.entries)),
	}
	record := write.ActivityEntry{
		BoardID:  s.boardID,
		TicketID: s.ticketID,
		EpicID:   s.epicID,
		Action:   Action,
		Field:    string(s.kind),
		Message:  fmt.Sprintf("Redacted %s, reason: %s", s.what, reason),
	}
	change := map[string]any{}
	if err := replaceText(w, s, r, &record, change); err != nil {
		return Redaction{}, err
	}
	if err := redactEntries(w, s, &r); err != nil {
		return Redaction{}, err
	}
	if err := forgetTexts(w, s); err != nil {
		return Redaction{}, err
	}
	if err := forgetCopies(w, s); err != nil {
		return Redaction{}, err
	}
	if err := w.Activity(record); err != nil {
		return Redaction{}, err
	}
	change["redacted_activity"] = r.Entries
	return r, emit(w, s, change)
}

func replaceText(w *write.W, s subject, r Redaction, record *write.ActivityEntry, change map[string]any) error {
	if s.kind == Activity {
		record.NewValue = redactedEntry{Activity: s.id}
		return nil
	}
	if !s.current {
		return nil
	}
	hash, err := w.PutText(r.Tombstone)
	if err != nil {
		return err
	}
	ctx, q := w.Context(), w.Queries()
	at, by := w.Now().UnixMilli(), nullInt(w.Meta().ActorID)
	switch {
	case s.kind == Comment:
		record.NewValue = redactedComment{ID: s.id, Body: write.Blob(hash)}
		change["body"] = write.Blob(hash)
		change["revision"] = s.revision + 1
		change["redacted_at"] = r.RedactedAt.Format(time.RFC3339Nano)
		change["redacted_by"] = r.RedactedBy
		change["redaction_reason"] = r.Reason
		err = q.RedactComment(ctx, db.RedactCommentParams{
			BodyBlob:        hash,
			RedactedAt:      nullInt(at),
			RedactedBy:      by,
			RedactionReason: sql.NullString{String: r.Reason, Valid: true},
			ID:              s.id,
		})
	case s.epicID != 0:
		record.NewValue = redactedDescription{Description: write.Blob(hash)}
		change["description"] = write.Blob(hash)
		change["revision"], err = q.RedactEpicDescription(ctx, db.RedactEpicDescriptionParams{DescriptionBlob: hash, UpdatedAt: at, UpdatedBy: by, ID: s.epicID})
	default:
		record.NewValue = redactedDescription{Description: write.Blob(hash)}
		change["description"] = write.Blob(hash)
		change["revision"], err = q.RedactTicketDescription(ctx, db.RedactTicketDescriptionParams{DescriptionBlob: hash, UpdatedAt: at, UpdatedBy: by, ID: s.ticketID})
	}
	if err != nil {
		return fmt.Errorf("redact: replace %s: %w", s.what, err)
	}
	return nil
}

func redactEntries(w *write.W, s subject, r *Redaction) error {
	value, err := json.Marshal(r.Tombstone)
	if err != nil {
		return fmt.Errorf("redact: encode tombstone: %w", err)
	}
	for _, e := range s.entries {
		err := w.Queries().RedactActivity(w.Context(), db.RedactActivityParams{
			Value:      string(value),
			Message:    sql.NullString{String: r.Tombstone, Valid: true},
			RedactedAt: nullInt(w.Now().UnixMilli()),
			RedactedBy: nullInt(w.Meta().ActorID),
			ID:         e.ID,
		})
		if err != nil {
			return fmt.Errorf("redact: history entry %d: %w", e.ID, err)
		}
		r.Entries = append(r.Entries, e.ID)
	}
	return nil
}

func forgetTexts(w *write.W, s subject) error {
	hashes := map[string]bool{}
	if len(s.version) > 0 {
		hashes[hex.EncodeToString(s.version)] = true
	}
	for _, e := range s.entries {
		for _, match := range blobPattern.FindAllStringSubmatch(e.OldValue.String+" "+e.NewValue.String, -1) {
			hashes[match[1]] = true
		}
	}
	for text := range hashes {
		hash, err := hex.DecodeString(text)
		if err != nil {
			return fmt.Errorf("redact: text hash: %w", err)
		}
		if err := w.Queries().DeleteUnreferencedText(w.Context(), db.DeleteUnreferencedTextParams{Hash: hash, BlobRef: blobRef(hash)}); err != nil {
			return fmt.Errorf("redact: delete unreferenced text: %w", err)
		}
	}
	if err := w.Queries().CompactTicketSearch(w.Context()); err != nil {
		return fmt.Errorf("redact: compact the search index: %w", err)
	}
	return nil
}

func forgetCopies(w *write.W, s subject) error {
	ctx, q := w.Context(), w.Queries()
	if ref := s.ref(); ref != "" {
		if err := q.VoidStoredResponsesAbout(ctx, `"`+ref+`"`); err != nil {
			return fmt.Errorf("redact: void stored responses about %s: %w", ref, err)
		}
	}
	var latest int64
	for _, e := range s.entries {
		latest = max(latest, e.At)
		if err := q.VoidStoredResponsesAt(ctx, db.VoidStoredResponsesAtParams{AccountID: e.ActorID.Int64, CreatedAt: e.At}); err != nil {
			return fmt.Errorf("redact: void the stored response of history entry %d: %w", e.ID, err)
		}
	}
	if s.boardID == 0 || latest == 0 {
		return nil
	}
	if err := q.PruneBoardEventsUntil(ctx, db.PruneBoardEventsUntilParams{BoardID: s.boardID, UntilAt: latest}); err != nil {
		return fmt.Errorf("redact: drop old events of board %s: %w", s.boardKey, err)
	}
	return nil
}

func emit(w *write.W, s subject, change map[string]any) error {
	entity, id := write.EntityBoard, s.boardID
	switch {
	case s.boardID == 0:
		return nil
	case s.kind == Comment:
		entity, id = write.EntityComment, s.id
		change["id"], change["ticket"], change["ticket_id"] = s.id, s.ticket, s.ticketID
	case s.ticketID != 0:
		entity, id = write.EntityTicket, s.ticketID
		change["id"] = s.ticket
		if s.inEpic.Valid {
			change["epic_id"] = s.inEpic.Int64
		}
	case s.epicID != 0:
		entity, id = write.EntityEpic, s.epicID
		change["id"] = s.epic
	}
	return w.Event(s.boardID, entity, id, change)
}
