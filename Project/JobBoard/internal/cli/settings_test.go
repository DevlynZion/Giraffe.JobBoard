package cli

import (
	"slices"
	"strings"
	"testing"
)

const poll = "GET step-ups/S1"

func TestSettingsGet(t *testing.T) {
	c, s := newAdminCLI(t)
	const instance = `{"key":"auto_close_after_ms","value":259200000,"source":"default"},{"key":"agent_idle_disable","value":true,"source":"instance"},` +
		`{"key":"backup_schedule","value":"daily","source":"default"},{"key":"pr_sync_interval_ms","value":0,"source":"default"}`
	s.answers["GET settings"] = `{"data":[` + instance + `]}`
	s.answers["GET boards/AB/settings"] = `{"data":[{"key":"auto_close_after_ms","value":43200000,"source":"board"},{"key":"review_model","value":"human","source":"default"}]}`
	c.want([]string{"settings", "get"}, 0,
		"auto_close_after_ms  3d     default\nagent_idle_disable   true   instance\nbackup_schedule      daily  default\npr_sync_interval_ms  0      default\n", "")
	c.want([]string{"settings", "get", "--json"}, 0, `{"contract":"1","ok":true,"data":{"items":[`+instance+`]}}`+"\n", "")
	c.want([]string{"settings", "get", "auto_close_after_ms", "--board", " ab "}, 0, "auto_close_after_ms  12h  board\n", "")
	c.want([]string{"settings", "get", "review_model", "--board", "AB", "--json"}, 0, `{"contract":"1","ok":true,"data":{"key":"review_model","value":"human","source":"default"}}`+"\n", "")
	s.want(t, "GET settings", "GET settings", "GET boards/AB/settings", "GET boards/AB/settings")
	c.want([]string{"settings", "get", "review_model"}, 13, "", "error: the whole instance has no setting \"review_model\"; a setting that only boards have needs --board\n")
	c.want([]string{"settings", "get", "nope", "--board", "AB"}, 13, "", "error: board AB has no setting \"nope\"\n")
}

func TestSettingsSetAndUnset(t *testing.T) {
	c, s := newAdminCLI(t)
	const whole, own = "PUT settings/auto_close_after_ms", "PUT boards/AB/settings/review_model"
	s.answers["confirmed "+whole] = `{"data":{"key":"auto_close_after_ms","value":129600000,"source":"instance"},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"settings", "set", "auto_close_after_ms", "36h"}, "Set auto_close_after_ms to 36h for the whole instance\nas alice\n", s.prompt(),
		whole+` {"value":129600000}`, poll, whole+` {"value":129600000} [S1]`)
	s.answers["confirmed "+own] = `{"data":{"key":"review_model","value":"mixed","source":"board"},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"settings", "set", "review_model", "mixed", "--board", "ab"}, "Set review_model to mixed for board AB\nas alice\n", s.prompt(),
		own+` {"value":"mixed"}`, poll, own+` {"value":"mixed"} [S1]`)

	const unset = "DELETE boards/AB/settings/auto_close_after_ms"
	s.answers["confirmed "+unset] = `{"data":{"key":"auto_close_after_ms","value":259200000,"source":"default"},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"settings", "unset", "auto_close_after_ms", "--board", "ab"}, "Removed auto_close_after_ms from board AB; now 3d (default)\nas alice\n", s.prompt(),
		unset, poll, unset+" [S1]")
	c.want([]string{"settings", "unset", "review_model"}, 13, "", "error: name the board with --board; only a board's own value can be removed\n")
	s.want(t)
}

func TestSettingValue(t *testing.T) {
	for _, tc := range []struct {
		key, given string
		want       any
	}{
		{"agent_idle_disable", "true", true}, {"agent_idle_disable", "false", false},
		{"backup_keep", "14", int64(14)}, {"backup_schedule", "off", "off"}, {"backup_keep", "30d", "30d"},
		{"stale_timeout_ms", "1800000", int64(1800000)}, {"stale_timeout_ms", "30m", int64(1800000)},
		{"stale_timeout_ms", "1h30m", int64(5400000)}, {"clearout_grace_ms", "7d", int64(604800000)}, {"clearout_grace_ms", "0d", int64(0)},
	} {
		if got, err := settingValue(tc.key, tc.given); err != nil || got != tc.want {
			t.Errorf("%s %q = %v, %v, want %v", tc.key, tc.given, got, err, tc.want)
		}
	}
	for _, given := range []string{"", "soon", "d", "-1d", "-5m", "36501d", "1.5d", "1us"} {
		if got, err := settingValue("stale_timeout_ms", given); err == nil {
			t.Errorf("%q = %v, want an error", given, got)
		}
	}
}

func TestCommandsThatUseABoard(t *testing.T) {
	c, s := newAdminCLI(t)
	c.gitDir = t.TempDir()
	for _, tc := range []struct {
		args       []string
		repository string
	}{
		{[]string{"ticket", "create", "--title", "T"}, "POST boards/GJ/tickets "},
		{[]string{"ticket", "list"}, "GET boards/GJ/tickets"},
		{[]string{"list"}, "GET boards/GJ/tickets"},
		{[]string{"ticket", "archive"}, "GET boards/GJ/archive"},
		{[]string{"epic", "list"}, "GET boards/GJ/epics"},
		{[]string{"epic", "create", "--title", "E"}, "POST boards/GJ/epics "},
		{[]string{"claim-next"}, "POST boards/GJ/claim-next"},
		{[]string{"next"}, "GET boards/GJ/next"},
		{[]string{"review-next"}, "POST boards/GJ/review-next"},
		{[]string{"enrollment", "create"}, "POST boards/GJ/enrollment"},
		{[]string{"enrollment", "list"}, "GET boards/GJ/enrollment"},
		{[]string{"enrollment", "revoke", "5"}, "DELETE boards/GJ/enrollment"},
		{[]string{"triage", "grant", "robot"}, "PUT boards/GJ/"},
		{[]string{"triage", "revoke", "robot"}, "DELETE boards/GJ/"},
		{[]string{"tui"}, "GET boards/GJ"},
		{[]string{"clearout", "preview", "--all"}, "POST boards/GJ/clearouts/preview"},
		{[]string{"clearout", "run", "--all"}, "POST boards/GJ/clearouts/preview"},
		{[]string{"board", "show"}, "GET boards/GJ"},
		{[]string{"board", "edit", "--name", "New"}, "PATCH boards/GJ "},
		{[]string{"board", "show", "GJ"}, ""},
		{[]string{"board", "create", "GJ", "--name", "G"}, ""},
		{[]string{"board", "archive", "GJ"}, ""},
		{[]string{"board", "restore", "GJ"}, ""},
		{[]string{"board", "delete", "GJ"}, ""},
		{[]string{"settings", "get"}, ""},
		{[]string{"settings", "set", "backup_keep", "3"}, ""},
		{[]string{"settings", "unset", "review_model"}, ""},
		{[]string{"security-log"}, ""},
		{[]string{"doctor"}, ""},
		{[]string{"enroll"}, ""},
		{[]string{"whoami"}, ""},
		{[]string{"show", "GJ-1"}, ""},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			for _, empty := range []string{"", "  "} {
				code, stdout, stderr := c.run(append(slices.Clone(tc.args), "--board", empty)...)
				if code != 13 || stdout != "" || stderr != "error: the board key must not be empty\n" {
					t.Errorf("--board %q = %d, %q, %q", empty, code, stdout, stderr)
				}
				s.want(t)
			}
			if tc.repository == "" {
				return
			}
			c.run(tc.args...)
			if !slices.ContainsFunc(s.seen, func(request string) bool { return strings.HasPrefix(request, tc.repository) }) {
				t.Errorf("without --board: requests = %q, want %q", s.seen, tc.repository)
			}
			s.seen = nil
		})
	}
}

func TestCommandsThatNameNoBoardRefuseOne(t *testing.T) {
	c, s := newAdminCLI(t)
	const catalogue = "the catalogue is the same for the whole instance"
	for _, tc := range []struct {
		args   []string
		reason string
	}{
		{[]string{"clearout", "undo", "1"}, "a clear-out is named by its ID alone"},
		{[]string{"catalogue", "list"}, catalogue}, {[]string{"catalogue", "add", "x", "--name", "X"}, catalogue}, {[]string{"catalogue", "edit", "x", "--name", "X"}, catalogue},
		{[]string{"catalogue", "retire", "x"}, catalogue}, {[]string{"catalogue", "retire", "x", "y"}, catalogue},
		{[]string{"redact", "1", "--reason", "r"}, "the ID alone names what to redact"},
	} {
		for _, board := range []string{"GJ", ""} {
			c.want(append(tc.args, "--board", board), 13, "", "error: leave out --board: "+tc.reason+"\n")
		}
	}
	s.want(t)
}
