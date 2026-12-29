package web

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
)

type settingText struct {
	key  string
	name string
	hint string
}

type settingArea struct {
	title    string
	settings []settingText
}

type durationUnit struct {
	Key  string
	Name string
	ms   int64
}

var settingAreas = []settingArea{
	{"Tickets and reviews", []settingText{
		{settings.AutoCloseAfter, "Close Done tickets after", "0 never closes them."},
		{settings.ReviewModel, "Review model", "Who may approve a ticket in Review."},
		{settings.DefaultPriority, "Default priority", "The priority of new tickets."},
		{settings.MaxActiveClaimsPerAgent, "Active claims per agent", "How many tickets one agent account may hold at once."},
	}},
	{"Policies for agents", []settingText{
		{settings.PolicyAgentsApproveReady, "Agents may approve tickets into Ready", ""},
		{settings.PolicyAgentsRaisePrio, "Agents may raise priorities to Urgent or High", ""},
		{settings.AllowAgentStaleTakeover, "Agents may take over stale claims", ""},
	}},
	{"Claims", []settingText{
		{settings.HeartbeatInterval, "Heartbeat interval", "How often an agent reports that it is still working."},
		{settings.StaleTimeout, "Stale claim timeout", "A claim without a heartbeat for this long is stale. At least 4 heartbeat intervals."},
		{settings.GracePeriod, "Grace period after a restart or maintenance", "No claim becomes stale during it."},
	}},
	{"Agent accounts", []settingText{
		{settings.AgentIdleDisable, "Disable unused agent accounts", ""},
		{settings.AgentIdleAfter, "Agent accounts are unused after", ""},
		{settings.EnrollmentLifetime, "Lifetime of enrollment credentials", ""},
		{settings.EnrollmentMaxUses, "Agents per enrollment credential", ""},
	}},
	{"Lists and limits", []settingText{
		{settings.NextPreviewSize, "Tickets shown by next", ""},
		{settings.ClaimNextMaxWait, "Longest wait of claim-next and review-next", ""},
		{settings.ListDefaultLimit, "Rows shown by list", ""},
		{settings.RateLimitPerAccount, "Requests per minute for one account", ""},
		{settings.RateLimitGlobal, "Requests per minute for the whole instance", ""},
	}},
	{"Clear-out, security log and backups", []settingText{
		{settings.ClearoutGrace, "Clear-out grace period", "How long a clear-out can be undone, in running time."},
		{settings.SecurityLogRetention, "Keep the security log for", ""},
		{settings.BackupSchedule, "Backup schedule", ""},
		{settings.BackupKeep, "Backups to keep", ""},
	}},
	{"GitHub", []settingText{
		{settings.PRSyncInterval, "Synchronise pull request status every", "0 turns the schedule off."},
		{settings.GitHubBudgetReservePct, "Budget reserve in percent", "The part of the hourly GitHub limit that JobBoard leaves unused."},
		{settings.GitHubGatewayMode, "GitHub gateway", ""},
	}},
}

var durationUnits = []durationUnit{
	{"ms", "milliseconds", 1},
	{"s", "seconds", int64(time.Second / time.Millisecond)},
	{"m", "minutes", int64(time.Minute / time.Millisecond)},
	{"h", "hours", int64(time.Hour / time.Millisecond)},
	{"d", "days", int64(24 * time.Hour / time.Millisecond)},
}

var settingMention = regexp.MustCompile(`\b([a-z_]+_ms) \(([0-9]+)\)`)

func settingName(key string) string {
	for _, area := range settingAreas {
		for _, text := range area.settings {
			if text.key == key {
				return text.name
			}
		}
	}
	return key
}

func unitOf(ms int64) durationUnit {
	for i := len(durationUnits) - 1; i > 0; i-- {
		if ms%durationUnits[i].ms == 0 {
			return durationUnits[i]
		}
	}
	return durationUnits[0]
}

func durationText(ms int64) string {
	unit := unitOf(ms)
	n := ms / unit.ms
	if n == 1 {
		return "1 " + strings.TrimSuffix(unit.Name, "s")
	}
	return strconv.FormatInt(n, 10) + " " + unit.Name
}

func millisecondsOf(number, unit string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(number), 10, 64)
	if err != nil {
		return 0, false
	}
	for _, u := range durationUnits {
		if u.Key == unit && n <= math.MaxInt64/u.ms && n >= math.MinInt64/u.ms {
			return n * u.ms, true
		}
	}
	return 0, false
}

func rangeText(def settings.Def) string {
	show := func(n int64) string { return strconv.FormatInt(n, 10) }
	switch def.Kind {
	case settings.KindInt:
	case settings.KindDuration:
		show = durationText
	default:
		return ""
	}
	text := "at least " + show(def.Min)
	if def.Max != 0 {
		text = fmt.Sprintf("from %s to %s", show(def.Min), show(def.Max))
	}
	if def.ZeroAllowed {
		text = "0, or " + text
	}
	return text
}

func outOfRange(def settings.Def, raw json.RawMessage) bool {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	return err == nil && (n < def.Min || def.Max != 0 && n > def.Max)
}

func settingProblem(def settings.Def, raw json.RawMessage, reason string) string {
	if def.Kind == settings.KindDuration && outOfRange(def, raw) {
		return sentence("must be " + rangeText(def))
	}
	return sentence(settingMention.ReplaceAllStringFunc(reason, func(mention string) string {
		m := settingMention.FindStringSubmatch(mention)
		ms, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil {
			return mention
		}
		return fmt.Sprintf("%s (%s)", settingName(m[1]), durationText(ms))
	}))
}
