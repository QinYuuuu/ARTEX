package notify

import (
	"encoding/json"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

// 用真实的过滤规则验证 Store 读出的渠道条件、事件类型和快照。
func TestFanOutRoutesEventsByFilter(t *testing.T) {
	pg := tests.InitSharedTestDB(t)
	ctx := t.Context()
	channels := db.NewNotificationStore()
	deliveries := db.NewNotificationDeliveryStore()
	create := func(filter string) int64 {
		t.Helper()
		id, err := channels.SaveChannel(ctx, &db.NotificationChannel{
			Name: filter, Kind: "dingtalk", Mode: db.NotifyModeRealtime, Filter: json.RawMessage(filter),
		})
		require.NoError(t, err)
		return id
	}
	all := create(`{}`)
	critical := create(`{"min_severity":"critical"}`)
	sqlOnly := create(`{"vulnclass_include":["SQL"]}`)
	changes := create(`{"on_status_change":true}`)

	// 最后一行模拟旧快照，分派以事件行的 kind 为准。
	_, err := pg.BunDB.DB.ExecContext(ctx, `INSERT INTO notification_events (kind, finding_id, snapshot) VALUES
		('finding_created', 1, '{"severity":"high","vulnclass":"SQL注入"}'),
		('finding_created', 2, '{"severity":"low","vulnclass":"XSS"}'),
		('finding_created', 3, '{"severity":"critical","vulnclass":"XSS"}'),
		('finding_status_changed', 4, '{"kind":"finding_created","severity":"critical"}')`)
	require.NoError(t, err)

	events, count, err := deliveries.FanOutPendingEvents(ctx, 100, matchFilter)
	require.NoError(t, err)
	require.Equal(t, 4, events)
	require.Equal(t, 9, count)
	for channelID, want := range map[int64][]int64{
		all: {1, 2, 3}, critical: {3}, sqlOnly: {1}, changes: {1, 2, 3, 4},
	} {
		rows, total, err := channels.Deliveries(ctx, dto.NotifyDeliveryQuery{ChannelID: channelID})
		require.NoError(t, err)
		require.Equal(t, len(want), total)
		var got []int64
		for _, row := range rows {
			got = append(got, row.FindingID)
		}
		require.ElementsMatch(t, want, got, "channel %d", channelID)
	}

	events, count, err = deliveries.FanOutPendingEvents(ctx, 100, matchFilter)
	require.NoError(t, err)
	require.Zero(t, events)
	require.Zero(t, count)
}
