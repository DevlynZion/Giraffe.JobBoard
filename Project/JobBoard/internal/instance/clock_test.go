//go:build !loadtest

package instance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalBuildIgnoresTheLoadTestClock(t *testing.T) {
	t.Setenv("JOBBOARD_LOADTEST_CLOCK_SPEED", "60")
	t.Setenv("JOBBOARD_LOADTEST_CLOCK_ORIGIN_MS", "1")
	source, err := newClockSource(quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	if source.ticks != nil {
		t.Error("a normal build must leave the ticks to the scheduler")
	}
	before := time.Now()
	got := source.now()
	if got.Before(before) || got.After(time.Now()) {
		t.Errorf("now = %v, want the wall clock (%v)", got, before)
	}
}

func TestBuildsAndReleasesDoNotUseTheLoadTestTag(t *testing.T) {
	for _, name := range []string{"build.sh", "build.ps1", "release.sh", "../../.goreleaser.yaml"} {
		body, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "loadtest") {
			t.Errorf("%s names the loadtest build tag, which must stay out of it", name)
		}
	}
}
