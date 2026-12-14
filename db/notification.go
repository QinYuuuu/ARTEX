package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
	core := s.db.Core
	channels := core.NewSelect().Table("notification_channels").
		ColumnExpr("count(*) AS channels").
		ColumnExpr("count(*) FILTER (WHERE enabled) AS channels_on")
	deliveries := core.NewSelect().Table("notification_deliveries").
		ColumnExpr("count(*) FILTER (WHERE state IN (?, ?)) AS pending", NotifyStatePending, NotifyStateSending).
		ColumnExpr("count(*) FILTER (WHERE state = ?) AS failed", NotifyStateFailed).
		ColumnExpr("count(*) FILTER (WHERE state = ? AND sent_at >= date_trunc('day', now())) AS sent_today", NotifyStateSent).
		ColumnExpr(`COALESCE(EXTRACT(EPOCH FROM (now() - min(created_at) FILTER (WHERE state = ?))) * 1000, 0)::bigint AS backlog_age_ms`, NotifyStatePending)

	var stats dto.NotifyStats
	err := core.NewSelect().TableExpr("(?) AS c", channels).
		Join("CROSS JOIN (?) AS d", deliveries).Scan(ctx, &stats)
	if err != nil {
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

// recordNotificationEventTx registers an event on the caller's transaction.
// A savepoint isolates notification failures so finding writes can still commit.
// Actual channel selection and delivery happen after the transaction commits.
func recordNotificationEventTx(ctx context.Context, tx evidenceTx, snap dto.NotifySnapshot) bool {
	findingID := snap.FindingID
	raw, err := json.Marshal(snap)
	if err != nil {
		log.Printf("[notify] 序列化推送事件失败 finding=%d: %v", findingID, err)
		return false
	}
	if _, err := tx.ExecContext(ctx, `SAVEPOINT notify_event`); err != nil {
		log.Printf("[notify] 建立保存点失败 finding=%d: %v", findingID, err)
		return false
	}
	values := map[string]any{"kind": snap.Kind, "finding_id": findingID, "snapshot": string(raw)}
	if _, err := tx.NewInsert().Table("notification_events").Model(&values).Exec(ctx); err != nil {
		log.Printf("[notify] 写入推送事件失败 finding=%d（漏洞记录不受影响）: %v", findingID, err)
		// 回滚到保存点，把事务从 aborted 状态里救回来。
		if _, rbErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT notify_event`); rbErr != nil {
			log.Printf("[notify] 回滚到保存点失败 finding=%d: %v", findingID, rbErr)
		}
		return false
	}
	// 释放保存点，避免长事务里积攒无用的保存点。
	_, _ = tx.ExecContext(ctx, `RELEASE SAVEPOINT notify_event`)
	return true
}

// FanOutPendingEvents 按 id 领取事件，写入投递并标记整批事件已分派。
// 未命中任何渠道的事件同样标记，避免后续轮次重复扫描。
func (s *notificationStore) FanOutPendingEvents(ctx context.Context, limit int, match NotificationMatcher) (int, int, error) {
	if match == nil {
		return 0, 0, errors.New("缺少通知匹配规则")
	}
	if limit <= 0 {
		limit = 200
	}
	var eventCount, deliveryCount int
	err := s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		var channels []struct {
			ID     int64
			Filter json.RawMessage
		}
		if err := tx.Core.NewSelect().Table("notification_channels").Column("id", "filter").
			Where("enabled").Order("id").Scan(ctx, &channels); err != nil {
			return err
		}
		var events []struct {
			ID       int64
			Kind     string
			Snapshot json.RawMessage
		}
		if err := tx.Core.NewSelect().Table("notification_events").Column("id", "kind", "snapshot").
			Where("NOT fanned_out").Order("id").Limit(limit).For("UPDATE SKIP LOCKED").Scan(ctx, &events); err != nil || len(events) == 0 {
			return err
		}

		// 宽容读取旧配置与快照，单行字段类型错误不能阻塞整批事件。
		filters := make([]dto.NotifyFilter, len(channels))
		for i, ch := range channels {
			_ = json.Unmarshal(ch.Filter, &filters[i])
		}
		type target struct{ EventID, ChannelID int64 }
		var targets []target
		ids := make([]int64, 0, len(events))
		for _, ev := range events {
			ids = append(ids, ev.ID)
			var snap dto.NotifySnapshot
			_ = json.Unmarshal(ev.Snapshot, &snap)
			snap.Kind = ev.Kind // 旧快照的事件类型可能不完整，以事件行为准。
			for i, ch := range channels {
				if match(filters[i], snap) {
					targets = append(targets, target{ev.ID, ch.ID})
				}
			}
		}
		if len(targets) > 0 {
			if _, err := tx.Core.NewInsert().Model(&targets).ModelTableExpr("notification_deliveries").Exec(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.Core.NewUpdate().Table("notification_events").Set("fanned_out = true").
			Where("id IN (?)", bun.In(ids)).Exec(ctx); err != nil {
			return err
		}
		eventCount, deliveryCount = len(events), len(targets)
		return nil
	})
	return eventCount, deliveryCount, err
}

// 投递任务的领取与状态流转。
//
// 领取用「租约」而非长事务：把行置为 sending 并把 next_attempt_at 推到未来作为
// 租约到期时间，提交事务后再去做网络投递。这样投递期间不持有数据库锁——
// 网络请求可能耗时数秒（客户端超时 15 秒），占着行锁不放会拖垮同库的其它写操作。
//
// 代价是进程若在投递途中崩溃，行会停在 sending。这是**可自愈**的：租约到期后
// next_attempt_at 落入过去，下一轮领取会把同一行重新捞起来（见领取条件里的
// state IN ('pending','sending')）。重试计数在领取时就已 +1，所以崩溃不会造成
// 无限重试，组件会根据尝试次数判断是否需要人工处理。

// MaxDigestBatchSize 是单个汇总批次一次最多合并多少条投递。
//
// 存在的理由是资源：一个汇总周期内如果扫出几万个漏洞（完全可能——一次全量扫描
// 就能做到），不设上界的话领取会把全部行读进内存、渲染成一条超长消息，
// 然后被渠道的长度上限截掉大半——既浪费内存，又**静默丢失**被截掉的那些漏洞。
// 设上界后，超出的部分留在库里成为下一个批次，下个周期自然发出去，不会丢。
//
// 取 500 的依据：它是渲染成消息后在企微 4096 字节上限内还"有内容可读"的量级；
// 再大也只是让截断发生在更靠后的位置而已。
const MaxDigestBatchSize = 500

// NotificationDelivery 是一条投递任务，含渲染所需的渠道配置与事件快照。
type NotificationDelivery struct {
	ID            int64           `json:"id"`
	EventID       int64           `json:"event_id"`
	ChannelID     int64           `json:"channel_id"`
	State         string          `json:"state"`
	Attempts      int             `json:"attempts"`
	NextAttemptAt time.Time       `json:"next_attempt_at"`
	LastError     string          `json:"last_error"`
	BatchID       *int64          `json:"batch_id,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	SentAt        *time.Time      `json:"sent_at,omitempty"`
	Snapshot      json.RawMessage `json:"snapshot,omitempty"`
	// 联合加载的渲染上下文，不进 JSON（由通知组件组装 DTO）。
	Channel *NotificationChannel `json:"-"`
	// FindingID/EventKind 从事件带出，供历史列表直接跳转漏洞详情。
	FindingID int64  `json:"finding_id,string"`
	EventKind string `json:"event_kind"`
	// ChannelName/ChannelKind 是列表展示用的冗余字段，省掉前端二次查询。
	ChannelName string `json:"channel_name"`
	ChannelKind string `json:"channel_kind"`
}

// 领取与历史查询使用同一行映射，排序和分页由调用方指定。
func joinedDeliveries(core bun.IDB) *bun.SelectQuery {
	return core.NewSelect().TableExpr("notification_deliveries AS d").
		ColumnExpr("d.id, d.event_id, d.channel_id, d.state, d.attempts, d.next_attempt_at, d.last_error, d.batch_id, d.created_at, d.sent_at").
		ColumnExpr("e.snapshot, e.kind, e.finding_id").
		ColumnExpr("c.id, c.name, c.kind, c.enabled, c.config, c.mode, c.filter, c.rate_per_min").
		Join("JOIN notification_events AS e ON e.id = d.event_id").
		Join("JOIN notification_channels AS c ON c.id = d.channel_id")
}

func readDeliveries(ctx context.Context, q *bun.SelectQuery) ([]*NotificationDelivery, error) {
	rows, err := q.Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationDelivery{}
	for rows.Next() {
		dl, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dl)
	}
	return out, rows.Err()
}

func scanNotificationDelivery(sc interface{ Scan(...any) error }) (*NotificationDelivery, error) {
	var (
		dl        NotificationDelivery
		lastErr   sql.NullString
		batchID   sql.NullInt64
		sentAt    sql.NullTime
		snapshot  []byte
		eventKind string
		channel   NotificationChannel
		chEnabled bool
	)
	if err := sc.Scan(&dl.ID, &dl.EventID, &dl.ChannelID, &dl.State, &dl.Attempts, &dl.NextAttemptAt,
		&lastErr, &batchID, &dl.CreatedAt, &sentAt,
		&snapshot, &eventKind, &dl.FindingID,
		&channel.ID, &channel.Name, &channel.Kind, &chEnabled, &channel.Config, &channel.Mode, &channel.Filter, &channel.RatePerMin); err != nil {
		return nil, err
	}
	dl.LastError = lastErr.String
	if batchID.Valid {
		dl.BatchID = &batchID.Int64
	}
	if sentAt.Valid {
		dl.SentAt = &sentAt.Time
	}
	dl.Snapshot = json.RawMessage(snapshot)
	dl.EventKind = eventKind
	dl.ChannelName = channel.Name
	dl.ChannelKind = channel.Kind
	channel.Enabled = &chEnabled
	dl.Channel = &channel
	return &dl, nil
}

// ClaimRealtimeDeliveries 按渠道领取，调用方已按限流额度计算本轮上限。
func (s *notificationStore) ClaimRealtimeDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	return s.claimDeliveries(ctx, channelID, limit, lease, false)
}

// DigestBatchDue 按最老一条投递的年龄判定汇总周期。
func (s *notificationStore) DigestBatchDue(ctx context.Context, channelID int64, minAge time.Duration) (bool, error) {
	return s.db.Core.NewSelect().TableExpr("notification_deliveries AS d").ColumnExpr("1").
		Join("JOIN notification_channels AS c ON c.id = d.channel_id").
		Where("d.channel_id = ?", channelID).Where("d.state IN (?, ?)", NotifyStatePending, NotifyStateSending).
		Where("c.enabled").Group("d.channel_id").
		Having("min(d.created_at) <= now() - make_interval(secs => ?)", int64(minAge.Seconds())).Exists(ctx)
}

// ClaimDigestBatch 的条数上限独立于每分钟允许发送的消息数。
func (s *notificationStore) ClaimDigestBatch(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	return s.claimDeliveries(ctx, channelID, min(limit, MaxDigestBatchSize), lease, true)
}

// 在同一事务里领取、续租并加载完整行。过期的 sending 也可领取，允许崩溃后恢复。
func (s *notificationStore) claimDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration, digest bool) ([]*NotificationDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []*NotificationDelivery
	err := s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		q := tx.Core.NewSelect().TableExpr("notification_deliveries AS dd").Column("dd.id").
			Join("JOIN notification_channels AS c ON c.id = dd.channel_id").
			Where("dd.channel_id = ?", channelID).Where("dd.state IN (?, ?)", NotifyStatePending, NotifyStateSending).
			Where("dd.next_attempt_at <= now()").Where("c.enabled")
		if !digest {
			q.Where("c.mode = ?", NotifyModeRealtime).Order("dd.next_attempt_at")
		}
		var ids []int64
		if err := q.Order("dd.id").Limit(limit).For("UPDATE OF dd SKIP LOCKED").Scan(ctx, &ids); err != nil || len(ids) == 0 {
			return err
		}
		update := tx.Core.NewUpdate().Table("notification_deliveries").
			Set("state = ?", NotifyStateSending).Set("attempts = attempts + 1").
			Set("next_attempt_at = now() + make_interval(secs => ?)", lease.Seconds()).
			Where("id IN (?)", bun.In(ids))
		if digest {
			// 汇总按 id 升序领取，最小 id 作为批次号。重试保留原批次号。
			update.Set("batch_id = COALESCE(batch_id, ?)", ids[0])
		}
		if _, err := update.Exec(ctx); err != nil {
			return err
		}
		var err error
		out, err = readDeliveries(ctx, joinedDeliveries(tx.Core).Where("d.id IN (?)", bun.In(ids)).Order("d.id"))
		return err
	})
	return out, err
}

func (s *notificationStore) MarkDeliveriesSent(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Core.NewUpdate().Table("notification_deliveries").
		Set("state = ?", NotifyStateSent).Set("sent_at = now()").Set("last_error = ''").
		Where("id IN (?)", bun.In(ids)).Exec(ctx)
	return err
}

func (s *notificationStore) RescheduleDeliveries(ctx context.Context, ids []int64, delay time.Duration, errMsg string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Core.NewUpdate().Table("notification_deliveries").
		Set("state = ?", NotifyStatePending).Set("next_attempt_at = now() + make_interval(secs => ?)", delay.Seconds()).
		Set("last_error = ?", truncateNotifyError(errMsg)).Where("id IN (?)", bun.In(ids)).Exec(ctx)
	return err
}

// DeferDeliveries 将分段消息未装下的条目放回队列，撤销领取计数，避免消耗重试预算。
func (s *notificationStore) DeferDeliveries(ctx context.Context, ids []int64, reason string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Core.NewUpdate().Table("notification_deliveries").
		Set("state = ?", NotifyStatePending).Set("attempts = GREATEST(attempts - 1, 0)").Set("next_attempt_at = now()").
		Set("last_error = ?", truncateNotifyError(reason)).Where("id IN (?)", bun.In(ids)).Exec(ctx)
	return err
}

func (s *notificationStore) FailDeliveries(ctx context.Context, ids []int64, errMsg string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Core.NewUpdate().Table("notification_deliveries").
		Set("state = ?", NotifyStateFailed).Set("last_error = ?", truncateNotifyError(errMsg)).
		Where("id IN (?)", bun.In(ids)).Exec(ctx)
	return err
}

// RetryDelivery 只允许人工重发失败或跳过的投递，并重置重试预算。
func (s *notificationStore) RetryDelivery(ctx context.Context, id int64) error {
	res, err := s.db.Core.NewUpdate().Table("notification_deliveries").
		Set("state = ?", NotifyStatePending).Set("attempts = 0").Set("next_attempt_at = now()").Set("last_error = ''").
		Where("id = ?", id).Where("state IN (?, ?)", NotifyStateFailed, NotifyStateSkipped).Exec(ctx)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("投递 %d 不存在或当前状态不允许重发", id)
	}
	return nil
}

func (s *notificationStore) Deliveries(ctx context.Context, f dto.NotifyDeliveryQuery) ([]*NotificationDelivery, int, error) {
	q := joinedDeliveries(s.db.Core)
	if f.ChannelID > 0 {
		q.Where("d.channel_id = ?", f.ChannelID)
	}
	if f.State != "" {
		q.Where("d.state = ?", f.State)
	}
	if f.EventKind != "" {
		q.Where("e.kind = ?", f.EventKind)
	}
	total, err := q.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	if f.PageSize <= 0 || f.PageSize > 200 {
		f.PageSize = 50
	}
	out, err := readDeliveries(ctx, q.Order("d.id DESC").Limit(f.PageSize).Offset((max(f.Page, 1)-1)*f.PageSize))
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// truncateNotifyError 把错误信息截到列可接受的长度。渠道返回的响应体可能很长
// （通用 Webhook 打到自建服务时尤甚），不截断会让历史列表的载荷膨胀。
func truncateNotifyError(msg string) string {
	const max = 500
	if len(msg) <= max {
		return msg
	}
	// 按字符边界回退，避免留下半个 UTF-8 字符让前端显示成乱码。
	cut := max
	for cut > 0 && !isUTF8Start(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}

func isUTF8Start(b byte) bool { return b&0xC0 != 0x80 }
