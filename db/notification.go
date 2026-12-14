package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

// NotificationStore 管理渠道、投递历史和手动重发。
type NotificationStore interface {
	Channels(context.Context) ([]*NotificationChannel, error)
	Channel(context.Context, int64) (*NotificationChannel, error)
	SaveChannel(context.Context, *NotificationChannel) (int64, error)
	SetChannelEnabled(context.Context, int64, bool) error
	DeleteChannel(context.Context, int64) error
	Deliveries(context.Context, dto.NotifyDeliveryQuery) ([]*NotificationDelivery, int, error)
	RetryDelivery(context.Context, int64) error
	Stats(context.Context) (*dto.NotifyStats, error)
}

// NotificationDeliveryStore 提供后台分派、领取及投递状态流转。
type NotificationDeliveryStore interface {
	FanOutPendingEvents(ctx context.Context, limit int, match NotificationMatcher) (int, int, error)
	Channels(ctx context.Context) ([]*NotificationChannel, error)
	ClaimRealtimeDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error)
	DigestBatchDue(ctx context.Context, channelID int64, minAge time.Duration) (bool, error)
	ClaimDigestBatch(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error)
	MarkDeliveriesSent(ctx context.Context, ids []int64) error
	RescheduleDeliveries(ctx context.Context, ids []int64, delay time.Duration, errMsg string) error
	DeferDeliveries(ctx context.Context, ids []int64, reason string) error
	FailDeliveries(ctx context.Context, ids []int64, errMsg string) error
	Assets(ctx context.Context, ids []int64) ([]Asset, error)
}

// NotificationMatcher 在分派事务内执行，只根据过滤条件和快照做内存匹配。
type NotificationMatcher func(dto.NotifyFilter, dto.NotifySnapshot) bool

type notificationStore struct{ db *DB }

func NewNotificationStore() NotificationStore {
	db := GetDB()
	if db == nil {
		return nil
	}
	return &notificationStore{db: db}
}

func NewNotificationDeliveryStore() NotificationDeliveryStore {
	db := GetDB()
	if db == nil {
		return nil
	}
	return &notificationStore{db: db}
}

// ErrNotificationChannelNotFound 渠道不存在。
var ErrNotificationChannelNotFound = errors.New("通知渠道不存在")

// 投递状态。
const (
	NotifyStatePending = "pending" // 待发
	NotifyStateSending = "sending" // 已被某个 dispatcher 领取，租约未到期
	NotifyStateSent    = "sent"    // 已送达
	NotifyStateFailed  = "failed"  // 重试耗尽或永久失败，可手动重发
	NotifyStateSkipped = "skipped" // 渠道已停用，不再发送
)

// 推送模式。
const (
	NotifyModeRealtime = "realtime"
	NotifyModeDigest   = "digest"
)

// NotificationChannel 保存原始渠道配置，含未脱敏的凭据。
type NotificationChannel struct {
	ID     int64           `json:"id"`
	Name   string          `json:"name"`
	Kind   string          `json:"kind"`
	Mode   string          `json:"mode"`
	Config json.RawMessage `json:"config"`
	Filter json.RawMessage `json:"filter"`
	// Enabled 用指针是为了区分「没传这个字段」与「显式传 false」——
	// 前端开关控件只提交被改动的字段。
	Enabled    *bool     `json:"enabled,omitempty"`
	RatePerMin int       `json:"rate_per_min"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// IsEnabled 返回渠道是否启用；Enabled 为 nil（未加载）时按启用处理。
func (c *NotificationChannel) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// Channels 让管理页和投递组件按相同的稳定顺序读取渠道。
func (s *notificationStore) Channels(ctx context.Context) ([]*NotificationChannel, error) {
	out := []*NotificationChannel{}
	err := s.db.Core.NewSelect().Table("notification_channels").Order("enabled DESC", "id").Scan(ctx, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *notificationStore) Channel(ctx context.Context, id int64) (*NotificationChannel, error) {
	var c NotificationChannel
	err := s.db.Core.NewSelect().Table("notification_channels").Where("id = ?", id).Scan(ctx, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotificationChannelNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// SaveChannel 保存组件合并后的完整配置。显式的零限流值必须原样写入。
func (s *notificationStore) SaveChannel(ctx context.Context, c *NotificationChannel) (int64, error) {
	if c.Mode == "" {
		c.Mode = NotifyModeRealtime
	}
	if c.RatePerMin < 0 {
		return 0, errors.New("限流值不能为负")
	}
	if c.Config == nil {
		c.Config = json.RawMessage(`{}`)
	}
	if c.Filter == nil {
		c.Filter = json.RawMessage(`{}`)
	}

	values := map[string]any{
		"name": c.Name, "kind": c.Kind, "enabled": c.IsEnabled(),
		"config": string(c.Config), "mode": c.Mode, "filter": string(c.Filter),
		"rate_per_min": c.RatePerMin,
	}
	if c.ID == 0 {
		var id int64
		err := s.db.Core.NewInsert().Model(&values).Table("notification_channels").Returning("id").Scan(ctx, &id)
		return id, err
	}
	res, err := s.db.Core.NewUpdate().Model(&values).Table("notification_channels").Where("id = ?", c.ID).Exec(ctx)
	if err := channelWriteResult(res, err); err != nil {
		return 0, err
	}
	return c.ID, nil
}

func channelWriteResult(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotificationChannelNotFound
	}
	return nil
}

// 停用和跳过存量投递必须一起提交，避免重新启用后发送旧消息。
func (s *notificationStore) SetChannelEnabled(ctx context.Context, id int64, enabled bool) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		res, err := tx.Core.NewUpdate().Table("notification_channels").Set("enabled = ?", enabled).Where("id = ?", id).Exec(ctx)
		if err := channelWriteResult(res, err); err != nil {
			return err
		}
		if enabled {
			return nil
		}
		_, err = tx.Core.NewUpdate().Table("notification_deliveries").
			Set("state = ?", NotifyStateSkipped).Set("last_error = ?", "渠道已停用").
			Where("channel_id = ?", id).Where("state IN (?, ?)", NotifyStatePending, NotifyStateSending).Exec(ctx)
		return err
	})
}

func (s *notificationStore) DeleteChannel(ctx context.Context, id int64) error {
	return channelWriteResult(s.db.Core.NewDelete().Table("notification_channels").Where("id = ?", id).Exec(ctx))
}

// Stats 在同一条查询中统计渠道与投递，积压时间以毫秒为单位。
func (s *notificationStore) Stats(ctx context.Context) (*dto.NotifyStats, error) {
	var stats dto.NotifyStats
	if err := s.db.QueryRowContext(ctx, `SELECT
    (SELECT count(*) FROM notification_channels),
    (SELECT count(*) FROM notification_channels WHERE enabled),
    (SELECT count(*) FROM notification_deliveries WHERE state IN ($1,$2)),
    (SELECT count(*) FROM notification_deliveries WHERE state=$3),
    (SELECT count(*) FROM notification_deliveries WHERE state=$4 AND sent_at >= date_trunc('day', now())),
    COALESCE((SELECT EXTRACT(EPOCH FROM (now() - min(created_at))) * 1000 FROM notification_deliveries WHERE state=$1), 0)::bigint`,
		NotifyStatePending, NotifyStateSending, NotifyStateFailed, NotifyStateSent).
		Scan(&stats.Channels, &stats.ChannelsOn, &stats.Pending, &stats.Failed, &stats.SentToday, &stats.BacklogAgeMS); err != nil {
		return nil, err
	}
	return &stats, nil
}

// Assets 只读取生成通知所需的资产标识。
func (s *notificationStore) Assets(ctx context.Context, ids []int64) ([]Asset, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var assets []Asset
	err := s.db.Core.NewSelect().Table("assets").Column("id", "type", "domain", "ip", "url", "app_name", "bundle_id").
		Where("id IN (?)", bun.In(ids)).Scan(ctx, &assets)
	return assets, err
}
