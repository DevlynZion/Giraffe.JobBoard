package ticket

import (
	"context"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func (f *fixture) clearAttention(p auth.Principal, tk Ticket) (Ticket, error) {
	f.t.Helper()
	return f.svc.ClearAttention(context.Background(), f.actor(p), tk.Ref)
}

func TestClearAttention(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.exec(`UPDATE ticket SET attention = 1, attention_reason = 'Went stale' WHERE id = ?`, tk.ID)
	got, err := f.clearAttention(f.alice, tk)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attention || got.AttentionReason != "" || got.Revision != tk.Revision+1 || got.UpdatedBy != "alice" {
		t.Errorf("cleared = %+v", got)
	}
	if field, oldValue, newValue := f.lastActivity(tk, ActionEdit); field != FieldAttention || oldValue != `"Went stale"` || newValue != "" {
		t.Errorf("activity = %s %s -> %s", field, oldValue, newValue)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE entity_id = ? AND json_extract(change, '$.attention') = 0 AND json_extract(change, '$.revision') = ?`, tk.ID, got.Revision); n != 1 {
		t.Errorf("events = %d, want 1", n)
	}
	events := f.count(`SELECT COUNT(*) FROM board_event`)
	again, err := f.clearAttention(f.alice, tk)
	if err != nil || again.Revision != got.Revision || f.count(`SELECT COUNT(*) FROM board_event`) != events {
		t.Errorf("clearing again = revision %d, %v", again.Revision, err)
	}
}

func TestClearAttentionRefusals(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.exec(`UPDATE ticket SET attention = 1, attention_reason = 'Went stale' WHERE id = ?`, tk.ID)
	_, err := f.clearAttention(f.robot, tk)
	wantField(t, err, contract.Forbidden, FieldAttention)
	_, err = f.clearAttention(f.other, tk)
	wantCode(t, err, contract.NotFound)
	_, err = f.clearAttention(auth.Principal{}, tk)
	wantCode(t, err, contract.IdentityNotResolved)
	if !f.show(tk).Attention {
		t.Error("a refused call cleared the flag")
	}
}

func TestShowTellsTheKindOfTheHolder(t *testing.T) {
	f := newFixture(t)
	for _, p := range []auth.Principal{f.alice, f.robot} {
		tk := f.mustCreate(f.alice, Fields{Title: p.Name})
		f.claim(tk, p, "claim")
		if got := f.show(tk).Claim; got == nil || got.HolderKind != string(p.Kind) {
			t.Errorf("claim of %s = %+v", p.Name, got)
		}
	}
}
