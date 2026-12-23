package client

import (
	"context"
	"testing"
)

func TestABackupIsRepeatedWithItsStepUp(t *testing.T) {
	f := newFakeInstance(t,
		answer(200, `{"data":{"id":"s1","status":"approved"}}`),
		answer(201, `{"data":{"id":4,"kind":"manual","path":"/b","started_at":"2026-12-23T10:00:00Z","size_bytes":9},"acted_as":"alice"}`),
	)
	c, _ := newTestClient(t, f.URL)
	step, err := c.StepUp(context.Background(), "s1")
	if err != nil || step.Status != StepUpApproved {
		t.Fatalf("StepUp = %+v, %v", step, err)
	}
	taken, err := c.CreateBackup(context.Background(), WithStepUp(step.ID))
	if err != nil || taken.Data.Path != "/b" || taken.Data.SizeBytes != 9 || taken.ActedAs != "alice" {
		t.Fatalf("CreateBackup = %+v, %v", taken, err)
	}
	seen := f.expect(t, 2)
	if seen[0].method != "GET" || seen[0].target != "/api/v1/step-ups/s1" || seen[0].header.Get(HeaderStepUp) != "" {
		t.Errorf("step-up request = %+v", seen[0])
	}
	if seen[1].method != "POST" || seen[1].target != "/api/v1/backups" || seen[1].header.Get(HeaderStepUp) != "s1" || seen[1].header.Get(HeaderIdempotencyKey) == "" {
		t.Errorf("backup request = %+v", seen[1])
	}
}
