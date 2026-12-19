package settings

import (
	"slices"
	"time"
)

type Kind int

const (
	KindInt Kind = iota + 1
	KindDuration
	KindBool
	KindEnum
)

func (k Kind) String() string {
	switch k {
	case KindInt:
		return "integer"
	case KindDuration:
		return "duration in milliseconds"
	case KindBool:
		return "boolean"
	case KindEnum:
		return "string"
	}
	return "unknown"
}

type Level uint8

const (
	LevelInstance Level = 1 << iota
	LevelBoard
)

type Def struct {
	Key         string
	Kind        Kind
	Levels      Level
	Default     any
	TeamDefault any
	DefaultFrom string
	Min         int64
	Max         int64
	ZeroAllowed bool
	Values      []string
}

const (
	AutoCloseAfter           = "auto_close_after_ms"
	HeartbeatInterval        = "heartbeat_interval_ms"
	StaleTimeout             = "stale_timeout_ms"
	GracePeriod              = "grace_period_ms"
	AllowAgentStaleTakeover  = "allow_agent_stale_takeover"
	MaxActiveClaimsPerAgent  = "max_active_claims_per_agent"
	ReviewModel              = "review_model"
	PolicyAgentsApproveReady = "policy_agents_approve_ready"
	PolicyAgentsRaisePrio    = "policy_agents_raise_priority"
	DefaultPriority          = "default_priority"
	AgentIdleDisable         = "agent_idle_disable"
	AgentIdleAfter           = "agent_idle_after_ms"
	EnrollmentLifetime       = "enrollment_lifetime_ms"
	EnrollmentMaxUses        = "enrollment_max_uses"
	NextPreviewSize          = "next_preview_size"
	ClaimNextMaxWait         = "claim_next_max_wait_ms"
	ListDefaultLimit         = "list_default_limit"
	RateLimitPerAccount      = "rate_limit_per_account"
	RateLimitGlobal          = "rate_limit_global"
	ClearoutGrace            = "clearout_grace_ms"
	SecurityLogRetention     = "security_log_retention_ms"
	BackupSchedule           = "backup_schedule"
	BackupKeep               = "backup_keep"
	PRSyncInterval           = "pr_sync_interval_ms"
	GitHubBudgetReservePct   = "github_budget_reserve_pct"
	GitHubGatewayMode        = "github_gateway_mode"
)

const (
	day                  = int64(24 * time.Hour / time.Millisecond)
	minute               = int64(time.Minute / time.Millisecond)
	second               = int64(time.Second / time.Millisecond)
	MaxDuration          = 100 * 365 * day
	StaleHeartbeatFactor = 4
)

const both = LevelInstance | LevelBoard

var registry = []Def{
	{Key: AutoCloseAfter, Kind: KindDuration, Levels: both, Default: 3 * day, Min: 0, Max: MaxDuration},
	{Key: HeartbeatInterval, Kind: KindDuration, Levels: LevelInstance, Default: 5 * minute, Min: 10 * second, Max: MaxDuration},
	{Key: StaleTimeout, Kind: KindDuration, Levels: both, Default: 30 * minute, Min: 40 * second, Max: MaxDuration},
	{Key: GracePeriod, Kind: KindDuration, Levels: LevelInstance, DefaultFrom: StaleTimeout, Min: 0, Max: MaxDuration},
	{Key: AllowAgentStaleTakeover, Kind: KindBool, Levels: both, Default: true},
	{Key: MaxActiveClaimsPerAgent, Kind: KindInt, Levels: both, Default: int64(1), Min: 1, Max: 100},
	{Key: ReviewModel, Kind: KindEnum, Levels: LevelBoard, Default: "human", Values: []string{"human", "agent", "mixed"}},
	{Key: PolicyAgentsApproveReady, Kind: KindBool, Levels: LevelBoard, Default: false},
	{Key: PolicyAgentsRaisePrio, Kind: KindBool, Levels: LevelBoard, Default: false},
	{Key: DefaultPriority, Kind: KindEnum, Levels: LevelBoard, Default: "medium", Values: []string{"urgent", "high", "medium", "low"}},
	{Key: AgentIdleDisable, Kind: KindBool, Levels: LevelInstance, Default: true},
	{Key: AgentIdleAfter, Kind: KindDuration, Levels: LevelInstance, Default: 14 * day, Min: day, Max: MaxDuration},
	{Key: EnrollmentLifetime, Kind: KindDuration, Levels: LevelInstance, Default: 30 * day, Min: minute, Max: MaxDuration},
	{Key: EnrollmentMaxUses, Kind: KindInt, Levels: LevelInstance, Default: int64(50), Min: 1},
	{Key: NextPreviewSize, Kind: KindInt, Levels: LevelInstance, Default: int64(5), Min: 1, Max: 100},
	{Key: ClaimNextMaxWait, Kind: KindDuration, Levels: LevelInstance, Default: 90 * second, Min: 0, Max: MaxDuration},
	{Key: ListDefaultLimit, Kind: KindInt, Levels: LevelInstance, Default: int64(50), Min: 1, Max: 1000},
	{Key: RateLimitPerAccount, Kind: KindInt, Levels: LevelInstance, Default: int64(3000), TeamDefault: int64(600), Min: 1},
	{Key: RateLimitGlobal, Kind: KindInt, Levels: LevelInstance, Default: int64(30000), TeamDefault: int64(120000), Min: 1},
	{Key: ClearoutGrace, Kind: KindDuration, Levels: LevelInstance, Default: 7 * day, Min: 0, Max: MaxDuration},
	{Key: SecurityLogRetention, Kind: KindDuration, Levels: LevelInstance, Default: 365 * day, Min: day, Max: MaxDuration},
	{Key: BackupSchedule, Kind: KindEnum, Levels: LevelInstance, Default: "daily", Values: []string{"off", "hourly", "daily", "weekly"}},
	{Key: BackupKeep, Kind: KindInt, Levels: LevelInstance, Default: int64(14), Min: 1},
	{Key: PRSyncInterval, Kind: KindDuration, Levels: both, Default: int64(0), Min: 15 * minute, Max: MaxDuration, ZeroAllowed: true},
	{Key: GitHubBudgetReservePct, Kind: KindInt, Levels: LevelInstance, Default: int64(20), Min: 0, Max: 100},
	{Key: GitHubGatewayMode, Kind: KindEnum, Levels: LevelInstance, Default: "off", Values: []string{"off", "polling"}},
}

func Registry() []Def {
	defs := make([]Def, len(registry))
	for i, d := range registry {
		d.Values = slices.Clone(d.Values)
		defs[i] = d
	}
	return defs
}

func Lookup(key string) (Def, bool) {
	for _, d := range registry {
		if d.Key == key {
			d.Values = slices.Clone(d.Values)
			return d, true
		}
	}
	return Def{}, false
}
