package dto

import "time"

// 事件类型，对应 notification_events.kind。
const (
	NotifyEventFindingCreated       = "finding_created"
	NotifyEventFindingStatusChanged = "finding_status_changed"
)

// NotifySnapshot 保留事件发生时的字段，与 notification_events.snapshot 的 JSONB 格式一致。
type NotifySnapshot struct {
	// 事件类型：finding_created / finding_status_changed
	Kind      string  `json:"kind"`
	FindingID int64   `json:"finding_id"`
	TaskID    int64   `json:"task_id"`
	VulnClass string  `json:"vulnclass"`
	Name      string  `json:"name"`
	Severity  string  `json:"severity"`
	Summary   string  `json:"summary"`
	AssetIDs  []int64 `json:"asset_ids"`
	// 仅 kind=finding_status_changed 时非空。
	FromStatus string `json:"from_status,omitempty"`
	ToStatus   string `json:"to_status,omitempty"`
}

type NotifyFilter struct {
	// MinSeverity 是最低级别门槛（low/medium/high/critical），空=不设门槛。
	MinSeverity string `json:"min_severity"`
	// TaskIDs / AssetIDs 为空数组表示不限；非空则要求事件与它有交集。
	TaskIDs  []int64 `json:"task_ids"`
	AssetIDs []int64 `json:"asset_ids"`
	// VulnClassInclude 为空表示全收；非空则要求 vulnclass 命中其中任一关键词。
	// VulnClassExclude 命中任一关键词即排除（排除优先于包含）。
	// 匹配方式为大小写不敏感的子串——比正则安全：用户配错正则不会让渠道静默失效。
	VulnClassInclude []string `json:"vulnclass_include"`
	VulnClassExclude []string `json:"vulnclass_exclude"`
	// OnStatusChange 决定该渠道是否接收漏洞状态变更事件（仅 realtime 模式有意义）。
	OnStatusChange bool `json:"on_status_change"`
}

// NotifyChannel contains only masked credentials for public responses.
type NotifyChannel struct {
	ID         int64          `json:"id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Enabled    bool           `json:"enabled"`
	Mode       string         `json:"mode"`
	Config     map[string]any `json:"config"`
	Filter     NotifyFilter   `json:"filter"`
	RatePerMin int            `json:"rate_per_min"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	// SecretKeys 告知前端哪些字段是凭据；回传掩码表示保留原值。
	// 由渠道自己声明（notify.Channel.SecretKeys），前端不硬编码渠道知识。
	SecretKeys []string `json:"secret_keys"`
}

// NotifyDelivery 是投递历史的对外表述。
type NotifyDelivery struct {
	ID          int64      `json:"id"`
	FindingID   int64      `json:"finding_id,string"`
	EventKind   string     `json:"event_kind"`
	ChannelID   int64      `json:"channel_id"`
	ChannelName string     `json:"channel_name"`
	ChannelKind string     `json:"channel_kind"`
	State       string     `json:"state"`
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error"`
	BatchID     *int64     `json:"batch_id,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	SentAt      *time.Time `json:"sent_at,omitempty"`
	NextAttempt time.Time  `json:"next_attempt_at"`
	// 消息标题摘要，让历史列表不必展开就能看出这条推的是什么。
	Title    string `json:"title"`
	Severity string `json:"severity"`
}

// NotifyChannelInput distinguishes omitted fields from explicit zero values.
type NotifyChannelInput struct {
	Name       *string        `json:"name"`
	Kind       *string        `json:"kind"`
	Enabled    *bool          `json:"enabled"`
	Mode       *string        `json:"mode"`
	Config     map[string]any `json:"config"`
	Filter     *NotifyFilter  `json:"filter"`
	RatePerMin *int           `json:"rate_per_min"`
}

type NotifyKind struct {
	Kind              string   `json:"kind"`
	DefaultRatePerMin int      `json:"default_rate_per_min"`
	SecretKeys        []string `json:"secret_keys"`
}

type NotifyStats struct {
	Channels     int   `json:"channels"`
	ChannelsOn   int   `json:"channels_on"`
	Pending      int   `json:"pending"`
	Failed       int   `json:"failed"`
	SentToday    int   `json:"sent_today"`
	BacklogAgeMS int64 `json:"backlog_age_ms"`
}

type NotifyDefaults struct {
	DigestIntervalMin int `json:"digest_interval_min"`
}

type NotifyMeta struct {
	Kinds             []NotifyKind   `json:"kinds"`
	Enabled           bool           `json:"enabled"`
	PublicBaseURL     string         `json:"public_base_url"`
	DigestIntervalMin string         `json:"digest_interval_min"`
	Defaults          NotifyDefaults `json:"defaults"`
	Stats             NotifyStats    `json:"stats"`
}

type NotifyDeliveryQuery struct {
	ChannelID int64
	State     string
	EventKind string
	Page      int
	PageSize  int
}

type NotifyDeliveryPage struct {
	Deliveries []NotifyDelivery `json:"deliveries"`
	Total      int              `json:"total"`
	Page       int              `json:"page"`
	PageSize   int              `json:"page_size"`
}

type NotifyTestResult struct {
	OK        bool  `json:"ok"`
	LatencyMS int64 `json:"latency_ms"`
}
