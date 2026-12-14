package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

// recordNotificationEventTx registers an event on the caller's transaction.
// A savepoint isolates notification failures so finding writes can still commit.
// Actual channel selection and delivery happen after the transaction commits.
func recordNotificationEventTx(ctx context.Context, tx *sql.Tx, snap dto.NotifySnapshot) bool {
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
	if _, err := tx.ExecContext(ctx, `INSERT INTO notification_events(kind,finding_id,snapshot) VALUES($1,$2,$3)`,
		snap.Kind, findingID, string(raw)); err != nil {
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
