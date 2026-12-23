package client

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestAdministrationPathsNeverEscapeTheirSegment(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusOK, `{"data":{"key":"x"},"acted_as":"alice"}`))
	c, _ := newTestClient(t, f.URL)
	ctx := context.Background()
	if _, err := c.SetSetting(ctx, "A/B", "k?x", "v"); err != nil {
		t.Fatal(err)
	}
	if got := f.expect(t, 1)[0]; got.target != "/api/v1/boards/A%2FB/settings/k%3Fx" || got.body != `{"value":"v"}` {
		t.Errorf("request = %s %s", got.target, got.body)
	}
	if _, err := c.UnsetSetting(ctx, "", "k"); err == nil {
		t.Error("a setting was unset without a board")
	}
	if _, err := c.DeleteBoard(ctx, ".."); err == nil {
		t.Error("a board named .. was accepted")
	}
}

func TestClearoutOutlivesTheDefaultTimeout(t *testing.T) {
	f := newFakeInstance(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		answer(http.StatusOK, `{"data":{"id":7},"acted_as":"alice"}`)(w, r)
	})
	c, _ := newTestClient(t, f.URL)
	c.timeout = 100 * time.Millisecond
	got, err := c.RunClearout(context.Background(), ClearoutPreview{Board: "GJ", All: true, Tickets: 2})
	if err != nil || got.Data.ID != 7 {
		t.Fatalf("clear-out = %+v, %v", got, err)
	}
	if seen := f.expect(t, 1)[0]; seen.body != `{"all":true,"expected":{"tickets":2,"epics":0}}` {
		t.Errorf("body = %s", seen.body)
	}
}
