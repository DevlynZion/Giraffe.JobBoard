package clearout

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	PurgeBatch   = 200
	historyBatch = 5000
)

var blobPattern = regexp.MustCompile(`"blob":"([0-9a-f]{64})"`)

type Purger struct {
	store    *store.Store
	pipeline *write.Pipeline
}

func NewPurger(st *store.Store, p *write.Pipeline) *Purger {
	return &Purger{store: st, pipeline: p}
}

func (p *Purger) Run(ctx context.Context, now int64) (bool, error) {
	var due []db.ListClearoutsToPurgeRow
	err := p.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		due, err = q.ListClearoutsToPurge(ctx, now)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("clearout: list the clear-outs to purge: %w", err)
	}
	more := false
	var failed error
	for _, c := range due {
		if err := ctx.Err(); err != nil {
			return false, errors.Join(failed, err)
		}
		unfinished, err := p.purge(ctx, c.ID, c.BoardID)
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("clearout: purge clear-out %d: %w", c.ID, err))
		}
		more = more || unfinished
	}
	return more, failed
}

func (p *Purger) purge(ctx context.Context, id, boardID int64) (bool, error) {
	deleted, err := p.write(ctx, func(w *write.W) (int64, error) {
		return w.Queries().DeleteClearedTickets(ctx, db.DeleteClearedTicketsParams{ClearoutID: nullInt(id), MaxRows: PurgeBatch})
	})
	if err != nil || deleted == PurgeBatch {
		return err == nil, err
	}
	deleted, err = p.write(ctx, func(w *write.W) (int64, error) {
		return w.Queries().DeleteClearedEpics(ctx, db.DeleteClearedEpicsParams{ClearoutID: nullInt(id), MaxRows: PurgeBatch})
	})
	if err != nil || deleted == PurgeBatch {
		return err == nil, err
	}
	if err := p.deleteUnusedTexts(ctx); err != nil {
		return false, err
	}
	_, err = p.write(ctx, func(w *write.W) (int64, error) { return 0, finish(w, id, boardID) })
	return false, err
}

func finish(w *write.W, id, boardID int64) error {
	ctx, q := w.Context(), w.Queries()
	done, err := q.FinishClearout(ctx, db.FinishClearoutParams{PurgedAt: nullInt(w.Now().UnixMilli()), ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := q.CompactTicketSearch(ctx); err != nil {
		return fmt.Errorf("compact the search index: %w", err)
	}
	counts := Counts{Tickets: done.TicketCount, Epics: done.EpicCount}
	return w.Activity(write.ActivityEntry{
		BoardID:  boardID,
		Action:   ActionPurge,
		NewValue: summary{Clearout: id, Counts: counts},
		Message:  fmt.Sprintf("Permanently deleted the %s of clear-out %d", counts, id),
	})
}

func (p *Purger) deleteUnusedTexts(ctx context.Context) error {
	unused, last, err := p.unusedTexts(ctx)
	if err != nil {
		return err
	}
	return p.deleteTexts(ctx, unused, last)
}

func (p *Purger) deleteTexts(ctx context.Context, unused [][]byte, last int64) error {
	for batch := range slices.Chunk(unused, PurgeBatch) {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := p.write(ctx, func(w *write.W) (int64, error) {
			reused := map[string]bool{}
			if err := eachTextInHistory(ctx, w.Queries(), last, func(hash string) { reused[hash] = true }); err != nil {
				return 0, err
			}
			for _, hash := range batch {
				if reused[hex.EncodeToString(hash)] {
					continue
				}
				if _, err := w.Queries().DeleteTextWithoutOwner(ctx, hash); err != nil {
					return 0, fmt.Errorf("delete an unused text: %w", err)
				}
			}
			return 0, nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *Purger) unusedTexts(ctx context.Context) ([][]byte, int64, error) {
	var unused [][]byte
	var last int64
	err := p.store.ReadTx(ctx, func(q *store.Queries) error {
		candidates, err := q.ListTextsOnlyHistoryMayUse(ctx)
		if err != nil {
			return fmt.Errorf("list the texts only history may use: %w", err)
		}
		if len(candidates) == 0 {
			return nil
		}
		if last, err = q.LastActivityID(ctx); err != nil {
			return fmt.Errorf("read the newest history entry: %w", err)
		}
		used := map[string]bool{}
		if err := eachTextInHistory(ctx, q, 0, func(hash string) { used[hash] = true }); err != nil {
			return err
		}
		for _, hash := range candidates {
			if !used[hex.EncodeToString(hash)] {
				unused = append(unused, hash)
			}
		}
		return nil
	})
	return unused, last, err
}

func eachTextInHistory(ctx context.Context, q *store.Queries, after int64, use func(hash string)) error {
	for {
		entries, err := q.ListTextEntriesAfter(ctx, db.ListTextEntriesAfterParams{AfterID: after, MaxRows: historyBatch})
		if err != nil {
			return fmt.Errorf("read the texts in history: %w", err)
		}
		for _, e := range entries {
			for _, match := range blobPattern.FindAllStringSubmatch(e.OldValue.String+" "+e.NewValue.String, -1) {
				use(match[1])
			}
			after = e.ID
		}
		if len(entries) < historyBatch {
			return nil
		}
	}
}

func (p *Purger) write(ctx context.Context, fn func(w *write.W) (int64, error)) (int64, error) {
	var deleted int64
	_, err := p.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		var err error
		deleted, err = fn(w)
		return write.Result{}, err
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
