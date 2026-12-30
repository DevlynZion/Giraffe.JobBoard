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
	Name        string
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
	hour                 = int64(time.Hour / time.Millisecond)
	minute               = int64(time.Minute / time.Millisecond)
	second               = int64(time.Second / time.Millisecond)
	MaxDuration          = 100 * 365 * day
	StaleHeartbeatFactor = 4
)

const both = LevelInstance | LevelBoard

var registry = []Def{
	{Key: AutoCloseAfter, Name: "Close Done tickets after", Kind: KindDuration, Levels: both, Default: 3 * day, Min: 0, Max: MaxDuration},
	{Key: HeartbeatInterval, Name: "Heartbeat interval", Kind: KindDuration, Levels: LevelInstance, Default: 5 * minute, Min: 10 * second, Max: MaxDuration},
	{Key: StaleTimeout, Name: "Stale claim timeout", Kind: KindDuration, Levels: both, Default: 30 * minute, Min: 40 * second, Max: MaxDuration},
	{Key: GracePeriod, Name: "Grace period after a restart or maintenance", Kind: KindDuration, Levels: LevelInstance, DefaultFrom: StaleTimeout, Min: 0, Max: MaxDuration},
	{Key: AllowAgentStaleTakeover, Name: "Agents may take over stale claims", Kind: KindBool, Levels: both, Default: true},
	{Key: MaxActiveClaimsPerAgent, Name: "Active claims per agent", Kind: KindInt, Levels: both, Default: int64(1), Min: 1, Max: 100},
	{Key: ReviewModel, Name: "Review model", Kind: KindEnum, Levels: LevelBoard, Default: "human", Values: []string{"human", "agent", "mixed"}},
	{Key: PolicyAgentsApproveReady, Name: "Agents may approve tickets into Ready", Kind: KindBool, Levels: LevelBoard, Default: false},
	{Key: PolicyAgentsRaisePrio, Name: "Agents may raise priorities to Urgent or High", Kind: KindBool, Levels: LevelBoard, Default: false},
	{Key: DefaultPriority, Name: "Default priority", Kind: KindEnum, Levels: LevelBoard, Default: "medium", Values: []string{"urgent", "high", "medium", "low"}},
	{Key: AgentIdleDisable, Name: "Disable unused agent accounts", Kind: KindBool, Levels: LevelInstance, Default: true},
	{Key: AgentIdleAfter, Name: "Agent accounts are unused after", Kind: KindDuration, Levels: LevelInstance, Default: 14 * day, Min: day, Max: MaxDuration},
	{Key: EnrollmentLifetime, Name: "Lifetime of enrollment credentials", Kind: KindDuration, Levels: LevelInstance, Default: 30 * day, Min: minute, Max: MaxDuration},
	{Key: EnrollmentMaxUses, Name: "Agents per enrollment credential", Kind: KindInt, Levels: LevelInstance, Default: int64(50), Min: 1},
	{Key: NextPreviewSize, Name: "Tickets shown by next", Kind: KindInt, Levels: LevelInstance, Default: int64(5), Min: 1, Max: 100},
	{Key: ClaimNextMaxWait, Name: "Longest wait of claim-next and review-next", Kind: KindDuration, Levels: LevelInstance, Default: 90 * second, Min: 0, Max: MaxDuration},
	{Key: ListDefaultLimit, Name: "Rows shown by list", Kind: KindInt, Levels: LevelInstance, Default: int64(50), Min: 1, Max: 1000},
	{Key: RateLimitPerAccount, Name: "Requests per minute for one account", Kind: KindInt, Levels: LevelInstance, Default: int64(3000), TeamDefault: int64(600), Min: 1},
	{Key: RateLimitGlobal, Name: "Requests per minute for the whole instance", Kind: KindInt, Levels: LevelInstance, Default: int64(30000), TeamDefault: int64(120000), Min: 1},
	{Key: ClearoutGrace, Name: "Clear-out grace period", Kind: KindDuration, Levels: LevelInstance, Default: 7 * day, Min: 0, Max: MaxDuration},
	{Key: SecurityLogRetention, Name: "Keep the security log for", Kind: KindDuration, Levels: LevelInstance, Default: 365 * day, Min: day, Max: MaxDuration},
	{Key: BackupSchedule, Name: "Backup schedule", Kind: KindEnum, Levels: LevelInstance, Default: "daily", Values: []string{"off", "hourly", "daily", "weekly"}},
	{Key: BackupKeep, Name: "Backups to keep", Kind: KindInt, Levels: LevelInstance, Default: int64(14), Min: 1},
	{Key: PRSyncInterval, Name: "Synchronise pull request status every", Kind: KindDuration, Levels: both, Default: int64(0), Min: 15 * minute, Max: MaxDuration, ZeroAllowed: true},
	{Key: GitHubBudgetReservePct, Name: "Budget reserve in percent", Kind: KindInt, Levels: LevelInstance, Default: int64(20), Min: 0, Max: 100},
	{Key: GitHubGatewayMode, Name: "GitHub gateway", Kind: KindEnum, Levels: LevelInstance, Default: "off", Values: []string{"off", "polling"}},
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
