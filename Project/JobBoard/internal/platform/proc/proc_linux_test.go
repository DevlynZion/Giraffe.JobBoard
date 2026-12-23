package proc

import (
	"encoding/binary"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestParseStatHandlesParenthesesInCommandName(t *testing.T) {
	stat := "4242 (odd) name (x)) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 98765 1000 100 18446744073709551615\n"
	state, ticks, err := parseStat([]byte(stat))
	if err != nil {
		t.Fatalf("parseStat: %v", err)
	}
	if state != "S" || ticks != 98765 {
		t.Errorf("parseStat = (%q, %d), want (\"S\", 98765)", state, ticks)
	}
}

func TestParseStatRejectsShortOrBrokenInput(t *testing.T) {
	for _, stat := range []string{"", "4242 no-paren S 1", "4242 (sh) S 1 2 3", "4242 (sh) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 notanumber", "4242 (sh) S 1 4242 4242 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 -5"} {
		if _, _, err := parseStat([]byte(stat)); err == nil {
			t.Errorf("parseStat(%q) error = nil, want an error", stat)
		}
	}
}

func TestStartFromTicks(t *testing.T) {
	boot := time.Unix(1_700_000_000, 0)
	cases := []struct {
		ticks, hz int64
		want      time.Time
	}{
		{0, 100, boot},
		{12345, 100, boot.Add(123*time.Second + 450*time.Millisecond)},
		{1001, 1000, boot.Add(time.Second + time.Millisecond)},
	}
	for _, c := range cases {
		if got := startFromTicks(boot, c.ticks, c.hz); !got.Equal(c.want) {
			t.Errorf("startFromTicks(%d, %d) = %v, want %v", c.ticks, c.hz, got, c.want)
		}
	}
}

func TestParseBootTime(t *testing.T) {
	got, err := parseBootTime([]byte("cpu  1 2 3\nintr 5\nbtime 1700000000\nprocesses 9\n"))
	if err != nil {
		t.Fatalf("parseBootTime: %v", err)
	}
	if !got.Equal(time.Unix(1_700_000_000, 0)) {
		t.Errorf("parseBootTime = %v", got)
	}
	if _, err := parseBootTime([]byte("cpu 1 2 3\n")); err == nil {
		t.Errorf("parseBootTime without btime: error = nil")
	}
}

func movingBootTime() func() ([]byte, error) {
	seconds := int64(1_700_000_000)
	return func() ([]byte, error) {
		seconds += 5
		return fmt.Appendf(nil, "btime %d\n", seconds), nil
	}
}

func TestTheBootTimeIsReadOnce(t *testing.T) {
	boot := fixedBootTime(movingBootTime())
	for range 2 {
		if got, err := boot(); err != nil || !got.Equal(time.Unix(1_700_000_005, 0)) {
			t.Errorf("boot time = %v, %v; want the first one read", got, err)
		}
	}
}

func TestAChangedClockDoesNotMoveAStartTime(t *testing.T) {
	original := bootTime
	t.Cleanup(func() { bootTime = original })
	bootTime = fixedBootTime(movingBootTime())
	start, err := StartTime(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if again, err := StartTime(os.Getpid()); err != nil || !again.Equal(start) {
		t.Errorf("start time = %v, %v; want %v again", again, err, start)
	}
	if !Alive(os.Getpid(), start) {
		t.Error("the process counts as gone after the clock changed")
	}
}

func auxv(wordSize int, pairs ...uint32) []byte {
	out := make([]byte, len(pairs)*wordSize)
	for i, v := range pairs {
		if wordSize == 8 {
			binary.NativeEndian.PutUint64(out[i*8:], uint64(v))
		} else {
			binary.NativeEndian.PutUint32(out[i*4:], v)
		}
	}
	return out
}

func TestParseClockTicks(t *testing.T) {
	for _, size := range []int{4, 8} {
		if got := parseClockTicks(auxv(size, 6, 4096, auxvClockTicks, 250, 0, 0), size); got != 250 {
			t.Errorf("word size %d: got %d, want 250", size, got)
		}
		if got := parseClockTicks(auxv(size, 6, 4096, 0, 0, auxvClockTicks, 250), size); got != defaultClockTicks {
			t.Errorf("word size %d, key after end: got %d, want default", size, got)
		}
		if got := parseClockTicks(auxv(size, auxvClockTicks, 0), size); got != defaultClockTicks {
			t.Errorf("word size %d, zero value: got %d, want default", size, got)
		}
		if got := parseClockTicks(auxv(size, auxvClockTicks, maxClockTicks+1), size); got != defaultClockTicks {
			t.Errorf("word size %d, implausible value: got %d, want default", size, got)
		}
	}
	if got := parseClockTicks(nil, 8); got != defaultClockTicks {
		t.Errorf("empty auxv: got %d, want default", got)
	}
}

func TestClockTicksIsPositive(t *testing.T) {
	if hz := clockTicks(); hz == 0 {
		t.Fatalf("clockTicks() = 0")
	}
}
