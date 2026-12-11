package db

import (
	"context"
	"time"
)

// NotificationDeliveryStore borrows the shared pool for delivery claims and state transitions.
type NotificationDeliveryStore interface {
	FanOutPendingEvents(ctx context.Context, limit int) (int, int, error)
	ListNotificationChannels(ctx context.Context) ([]*NotificationChannel, error)
	ClaimRealtimeDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error)
	DigestBatchDue(ctx context.Context, channelID int64, minAge time.Duration) (bool, error)
	ClaimDigestBatch(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error)
	MarkDeliveriesSent(ctx context.Context, ids []int64) error
	RescheduleDeliveries(ctx context.Context, ids []int64, delay time.Duration, errMsg string) error
	DeferDeliveries(ctx context.Context, ids []int64, reason string) error
	FailDeliveries(ctx context.Context, ids []int64, errMsg string) error
	NotificationAssetNames(ctx context.Context, ids []int64) ([]string, error)
	GetSetting(key string) (string, bool, error)
	GetBool(key string, fallback bool) bool
}
type notificationDeliveryStore struct{ db *DB }

var _ NotificationDeliveryStore = (*notificationDeliveryStore)(nil)

func NewNotificationDeliveryStore() NotificationDeliveryStore {
	return NewNotificationDeliveryStoreWithDB(GetDB())
}
func NewNotificationDeliveryStoreWithDB(pg *DB) NotificationDeliveryStore {
	if pg == nil {
		return nil
	}
	return &notificationDeliveryStore{db: pg}
}
func (s *notificationDeliveryStore) FanOutPendingEvents(ctx context.Context, limit int) (int, int, error) {
	return s.db.FanOutPendingEvents(ctx, limit)
}
func (s *notificationDeliveryStore) ListNotificationChannels(ctx context.Context) ([]*NotificationChannel, error) {
	return s.db.ListNotificationChannels(ctx)
}
func (s *notificationDeliveryStore) ClaimRealtimeDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	return s.db.ClaimRealtimeDeliveries(ctx, channelID, limit, lease)
}
func (s *notificationDeliveryStore) DigestBatchDue(ctx context.Context, channelID int64, minAge time.Duration) (bool, error) {
	return s.db.DigestBatchDue(ctx, channelID, minAge)
}
func (s *notificationDeliveryStore) ClaimDigestBatch(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	return s.db.ClaimDigestBatch(ctx, channelID, limit, lease)
}
func (s *notificationDeliveryStore) MarkDeliveriesSent(ctx context.Context, ids []int64) error {
	return s.db.MarkDeliveriesSent(ctx, ids)
}
func (s *notificationDeliveryStore) RescheduleDeliveries(ctx context.Context, ids []int64, delay time.Duration, errMsg string) error {
	return s.db.RescheduleDeliveries(ctx, ids, delay, errMsg)
}
func (s *notificationDeliveryStore) DeferDeliveries(ctx context.Context, ids []int64, reason string) error {
	return s.db.DeferDeliveries(ctx, ids, reason)
}
func (s *notificationDeliveryStore) FailDeliveries(ctx context.Context, ids []int64, errMsg string) error {
	return s.db.FailDeliveries(ctx, ids, errMsg)
}
func (s *notificationDeliveryStore) NotificationAssetNames(ctx context.Context, ids []int64) ([]string, error) {
	return s.db.NotificationAssetNames(ctx, ids)
}
func (s *notificationDeliveryStore) GetSetting(key string) (string, bool, error) {
	return s.db.GetSetting(key)
}
func (s *notificationDeliveryStore) GetBool(key string, fallback bool) bool {
	return s.db.GetBool(key, fallback)
}
