package db

import "context"

// NotificationStore borrows the existing pool and retains the authoritative notification queries and transactions.
type NotificationStore interface {
	Channels(context.Context) ([]*NotificationChannel, error)
	Channel(context.Context, int64) (*NotificationChannel, error)
	SaveChannel(context.Context, *NotificationChannel) (int64, error)
	SetChannelEnabled(context.Context, int64, bool) error
	DeleteChannel(context.Context, int64) error
	Deliveries(context.Context, NotificationDeliveryFilter, int, int) ([]*NotificationDelivery, int, error)
	RetryDelivery(context.Context, int64) error
	Stats(context.Context) (*NotificationStats, error)
	GetSetting(string) (string, bool, error)
	GetBool(string, bool) bool
}

type notificationStore struct{ db *DB }

var _ NotificationStore = (*notificationStore)(nil)

func NewNotificationStore() NotificationStore { return NewNotificationStoreWithDB(GetDB()) }

func NewNotificationStoreWithDB(pg *DB) NotificationStore {
	if pg == nil {
		return nil
	}
	return &notificationStore{db: pg}
}

func (s *notificationStore) Channels(ctx context.Context) ([]*NotificationChannel, error) {
	return s.db.ListNotificationChannels(ctx)
}

func (s *notificationStore) Channel(ctx context.Context, id int64) (*NotificationChannel, error) {
	return s.db.NotificationChannelByID(ctx, id)
}

func (s *notificationStore) SaveChannel(ctx context.Context, ch *NotificationChannel) (int64, error) {
	return s.db.SaveNotificationChannel(ctx, ch)
}

func (s *notificationStore) SetChannelEnabled(ctx context.Context, id int64, enabled bool) error {
	return s.db.SetNotificationChannelEnabled(ctx, id, enabled)
}

func (s *notificationStore) DeleteChannel(ctx context.Context, id int64) error {
	return s.db.DeleteNotificationChannel(ctx, id)
}

func (s *notificationStore) Deliveries(ctx context.Context, f NotificationDeliveryFilter, page, size int) ([]*NotificationDelivery, int, error) {
	return s.db.ListNotificationDeliveries(ctx, f, page, size)
}

func (s *notificationStore) RetryDelivery(ctx context.Context, id int64) error {
	return s.db.RetryNotificationDelivery(ctx, id)
}

func (s *notificationStore) Stats(ctx context.Context) (*NotificationStats, error) {
	return s.db.NotificationStatsSnapshot(ctx)
}

func (s *notificationStore) GetSetting(key string) (string, bool, error) { return s.db.GetSetting(key) }

func (s *notificationStore) GetBool(key string, fallback bool) bool {
	return s.db.GetBool(key, fallback)
}
