package web

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
)

type settingText struct {
	key  string
	hint string
}

type settingArea struct {
	title    string
	settings []settingText
}

var settingAreas = []settingArea{
	{"Tickets and reviews", []settingText{
		{settings.AutoCloseAfter, "0 never closes them."},
		{settings.ReviewModel, "Who may approve a ticket in Review."},
		{settings.DefaultPriority, "The priority of new tickets."},
		{settings.MaxActiveClaimsPerAgent, "How many tickets one agent account may hold at once."},
	}},
	{"Policies for agents", []settingText{
		{settings.PolicyAgentsApproveReady, ""},
		{settings.PolicyAgentsRaisePrio, ""},
		{settings.AllowAgentStaleTakeover, ""},
	}},
	{"Claims", []settingText{
		{settings.HeartbeatInterval, "How often an agent reports that it is still working."},
		{settings.StaleTimeout, "A claim without a heartbeat for this long is stale. At least 4 heartbeat intervals."},
		{settings.GracePeriod, "No claim becomes stale during it."},
	}},
	{"Agent accounts", []settingText{
		{settings.AgentIdleDisable, ""},
		{settings.AgentIdleAfter, ""},
		{settings.EnrollmentLifetime, ""},
		{settings.EnrollmentMaxUses, ""},
	}},
	{"Lists and limits", []settingText{
		{settings.NextPreviewSize, ""},
		{settings.ClaimNextMaxWait, ""},
		{settings.ListDefaultLimit, ""},
		{settings.RateLimitPerAccount, ""},
		{settings.RateLimitGlobal, ""},
	}},
	{"Clear-out, security log and backups", []settingText{
		{settings.ClearoutGrace, "How long a clear-out can be undone, in running time."},
		{settings.SecurityLogRetention, ""},
		{settings.BackupSchedule, ""},
		{settings.BackupKeep, ""},
	}},
	{"GitHub", []settingText{
		{settings.PRSyncInterval, "0 turns the schedule off."},
		{settings.GitHubBudgetReservePct, "The part of the hourly GitHub limit that JobBoard leaves unused."},
		{settings.GitHubGatewayMode, ""},
	}},
}

var settingMention = regexp.MustCompile(`\b([a-z_]+_ms) \(([0-9]+)\)`)

func settingName(key string) string {
	if def, ok := settings.Lookup(key); ok {
		return def.Name
	}
	return key
}

func millisecondsOf(number, unit string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(number), 10, 64)
	if err != nil {
		return 0, false
	}
	for _, u := range settings.DurationUnits() {
		if u.Key == unit && n <= math.MaxInt64/u.Milliseconds && n >= math.MinInt64/u.Milliseconds {
			return n * u.Milliseconds, true
		}
	}
	return 0, false
}

func rangeText(def settings.Def) string {
	show := func(n int64) string { return strconv.FormatInt(n, 10) }
	switch def.Kind {
	case settings.KindInt:
	case settings.KindDuration:
		show = settings.DurationText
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
		return fmt.Sprintf("%s (%s)", settingName(m[1]), settings.DurationText(ms))
	}))
}
