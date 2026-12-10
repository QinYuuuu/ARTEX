// Package notify owns notification management use cases. Background delivery remains with its existing lifecycle owner.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/notify"
)

type service struct{ store db.NotificationStore }

var _ component.Notify = (*service)(nil)

func New(cfg *config.Config) (component.Notify, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{store: db.NewNotificationStoreWithDB(pg)}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func channelError(err error) error {
	if errors.Is(err, db.ErrNotificationChannelNotFound) {
		return apperrors.New(apperrors.NotFound, "通知渠道不存在")
	}
	return err
}

// CheckChannel preserves lookup errors before PATCH body decoding without passing stored credentials to HTTP.
func (s *service) CheckChannel(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	_, err := s.store.Channel(ctx, id)
	return channelError(err)
}

func (s *service) Meta(ctx context.Context) (dto.NotifyMeta, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.NotifyMeta{}, err
	}
	kinds := make([]dto.NotifyKind, 0, len(notify.Kinds()))
	for _, k := range notify.Kinds() {
		ch, _ := notify.Get(k)
		kinds = append(kinds, dto.NotifyKind{Kind: k, DefaultRatePerMin: ch.DefaultRatePerMin(), SecretKeys: ch.SecretKeys()})
	}
	baseURL, _, _ := s.store.GetSetting("notify_public_base_url")
	digest, _, _ := s.store.GetSetting("notify_digest_interval_min")
	stats, err := s.store.Stats(ctx)
	if err != nil {
		return dto.NotifyMeta{}, err
	}
	return dto.NotifyMeta{Kinds: kinds, Enabled: s.store.GetBool("notify_enabled", true), PublicBaseURL: baseURL, DigestIntervalMin: digest, Defaults: dto.NotifyDefaults{DigestIntervalMin: 30}, Stats: dto.NotifyStats(*stats)}, nil
}

func (s *service) ListChannels(ctx context.Context) ([]dto.NotifyChannel, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	channels, err := s.store.Channels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dto.NotifyChannel, 0, len(channels))
	for _, ch := range channels {
		out = append(out, toNotifyChannelDTO(ch))
	}
	return out, nil
}

func (s *service) CreateChannel(ctx context.Context, req dto.NotifyChannelInput) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	if req.Kind == nil || !notify.ValidKind(*req.Kind) {
		return 0, apperrors.New(apperrors.Invalid, fmt.Sprintf("渠道类型无效，可选：%s", strings.Join(notify.Kinds(), " / ")))
	}
	name := ""
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
	}
	if name == "" {
		return 0, apperrors.New(apperrors.Invalid, "缺少渠道名称")
	}
	channel, _ := notify.Get(*req.Kind)
	if err := channel.Validate(req.Config); err != nil {
		return 0, apperrors.New(apperrors.Invalid, err.Error())
	}
	ch := &db.NotificationChannel{
		Name:       name,
		Kind:       *req.Kind,
		Enabled:    req.Enabled,
		Mode:       db.NotifyModeRealtime,
		RatePerMin: channel.DefaultRatePerMin(),
	}
	if req.Mode != nil {
		if !db.ValidNotifyMode(*req.Mode) {
			return 0, apperrors.New(apperrors.Invalid, "推送模式无效，可选：realtime / digest")
		}
		ch.Mode = *req.Mode
	}
	if req.RatePerMin != nil {
		// 显式给值就照用——包括 0，它表示「不限流」，是合法配置。
		if *req.RatePerMin < 0 {
			return 0, apperrors.New(apperrors.Invalid, "限流值不能为负")
		}
		ch.RatePerMin = *req.RatePerMin
	}
	// 只有「字段缺省」才套用渠道默认值。默认值必须在这里决定而不是在 db 层：
	// 只有请求体能区分「没传这个字段」与「显式传了 0」，而两者的含义完全不同
	// （前者=用默认，后者=不限流）。db 层把 0 也当未指定，会让不限流配置不可达。
	if req.RatePerMin == nil {
		ch.RatePerMin = channel.DefaultRatePerMin()
	}
	if req.Filter != nil {
		// 写入时校验取值受限的过滤字段（如 min_severity）。详见 notify.Filter.Validate：
		// 门槛打错字会让过滤器静默失效变成全推，必须在入口拦掉。
		if err := notify.Filter(*req.Filter).Validate(); err != nil {
			return 0, apperrors.New(apperrors.Invalid, err.Error())
		}
		raw, _ := json.Marshal(req.Filter)
		ch.Filter = raw
	}
	rawCfg, _ := json.Marshal(req.Config)
	ch.Config = rawCfg

	id, err := s.store.SaveChannel(ctx, ch)
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (s *service) UpdateChannel(ctx context.Context, id int64, req dto.NotifyChannelInput) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	current, err := s.store.Channel(ctx, id)
	if err != nil {
		return 0, channelError(err)
	}
	// kind 允许修改，但改类型意味着凭据字段整套替换，不能与旧配置合并。
	kind := current.Kind
	if req.Kind != nil {
		if !notify.ValidKind(*req.Kind) {
			return 0, apperrors.New(apperrors.Invalid, fmt.Sprintf("渠道类型无效，可选：%s", strings.Join(notify.Kinds(), " / ")))
		}
		kind = *req.Kind
	}
	channel, _ := notify.Get(kind)

	var stored map[string]any
	if kind == current.Kind {
		if len(current.Config) > 0 {
			_ = json.Unmarshal(current.Config, &stored)
		}
	}
	if stored == nil {
		stored = map[string]any{}
	}
	// 用 PrepareConfigUpdate 而不是裸的 MergeConfig：目标地址变更时必须让操作者
	// 对凭据字段重新表态，否则「只改地址、凭据沿用」会把库里的真凭据发到新地址。
	merged, err := notify.PrepareConfigUpdate(kind, stored, req.Config)
	if err != nil {
		return 0, apperrors.New(apperrors.Invalid, err.Error())
	}
	if err := channel.Validate(merged); err != nil {
		return 0, apperrors.New(apperrors.Invalid, err.Error())
	}
	rawCfg, _ := json.Marshal(merged)

	ch := &db.NotificationChannel{
		ID:         id,
		Name:       current.Name,
		Kind:       kind,
		Enabled:    current.Enabled,
		Mode:       current.Mode,
		Config:     rawCfg,
		Filter:     current.Filter,
		RatePerMin: current.RatePerMin,
	}
	if req.Name != nil {
		if ch.Name = strings.TrimSpace(*req.Name); ch.Name == "" {
			return 0, apperrors.New(apperrors.Invalid, "渠道名称不能为空")
		}
	}
	if req.Enabled != nil {
		ch.Enabled = req.Enabled
	}
	if req.Mode != nil {
		if !db.ValidNotifyMode(*req.Mode) {
			return 0, apperrors.New(apperrors.Invalid, "推送模式无效，可选：realtime / digest")
		}
		ch.Mode = *req.Mode
	}
	if req.RatePerMin != nil {
		if *req.RatePerMin < 0 {
			return 0, apperrors.New(apperrors.Invalid, "限流值不能为负")
		}
		ch.RatePerMin = *req.RatePerMin
	}
	if req.Filter != nil {
		if err := notify.Filter(*req.Filter).Validate(); err != nil {
			return 0, apperrors.New(apperrors.Invalid, err.Error())
		}
		raw, _ := json.Marshal(req.Filter)
		ch.Filter = raw
	}

	// 走 SetNotificationChannelEnabled 而非 SaveNotificationChannel 的路径，
	// 是为了让「停用」同时把存量待发投递标记为 skipped，避免重新启用时收到
	// 一批已过时的积压消息。
	enabledChanged := ch.Enabled != nil && current.Enabled != nil && *ch.Enabled != *current.Enabled
	if enabledChanged {
		// 先把配置更新落库（此时 enabled 用旧值，避免提前触发跳过逻辑），
		// 再单独切开关，保留已有提交顺序与失败语义。
		prev := ch.Enabled
		ch.Enabled = current.Enabled
		if _, err := s.store.SaveChannel(ctx, ch); err != nil {
			return 0, err
		}
		if err := s.store.SetChannelEnabled(ctx, id, *prev); err != nil {
			return 0, err
		}
		return id, nil
	}
	if _, err := s.store.SaveChannel(ctx, ch); err != nil {
		return 0, err
	}
	return id, nil
}

func (s *service) DeleteChannel(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return channelError(s.store.DeleteChannel(ctx, id))
}

func (s *service) TestChannel(ctx context.Context, id int64) (dto.NotifyTestResult, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.NotifyTestResult{}, err
	}
	ch, err := s.store.Channel(ctx, id)
	if err != nil {
		return dto.NotifyTestResult{}, channelError(err)
	}
	channel, ok := notify.Get(ch.Kind)
	if !ok {
		return dto.NotifyTestResult{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("渠道类型 %q 未注册", ch.Kind))
	}
	var cfg map[string]any
	if len(ch.Config) > 0 {
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if err := channel.Validate(cfg); err != nil {
		return dto.NotifyTestResult{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	base, _, _ := s.store.GetSetting("notify_public_base_url")
	msg := testMessage(strings.TrimRight(base, "/"))
	start := time.Now()
	if _, err := channel.Send(ctx, cfg, msg); err != nil {
		return dto.NotifyTestResult{}, apperrors.New(apperrors.Upstream, err.Error())
	}
	return dto.NotifyTestResult{OK: true, LatencyMS: time.Since(start).Milliseconds()}, nil
}

func (s *service) ListDeliveries(ctx context.Context, q dto.NotifyDeliveryQuery) (dto.NotifyDeliveryPage, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.NotifyDeliveryPage{}, err
	}
	items, total, err := s.store.Deliveries(ctx, db.NotificationDeliveryFilter{ChannelID: q.ChannelID, State: q.State, EventKind: q.EventKind}, q.Page, q.PageSize)
	if err != nil {
		return dto.NotifyDeliveryPage{}, err
	}
	out := make([]dto.NotifyDelivery, 0, len(items))
	for _, dl := range items {
		out = append(out, toNotifyDeliveryDTO(dl))
	}
	return dto.NotifyDeliveryPage{Deliveries: out, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

func (s *service) RetryDelivery(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	if err := s.store.RetryDelivery(ctx, id); err != nil {
		return apperrors.New(apperrors.Invalid, err.Error())
	}
	return nil
}

func testMessage(baseURL string) notify.Message {
	return notify.Message{
		Items: []notify.Item{{
			FindingID: 0,
			Name:      "测试消息 · 渠道配置正常",
			VulnClass: "连通性测试",
			Severity:  "low",
			Summary:   "这是 ARTEX 推送渠道的测试消息，收到即表示该渠道配置可用。",
			Assets:    []string{"artex.example.com"},
			DetailURL: baseURL,
		}},
		HomeURL: baseURL,
	}
}

func toNotifyChannelDTO(ch *db.NotificationChannel) dto.NotifyChannel {
	var cfg map[string]any
	if len(ch.Config) > 0 {
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	secrets := []string{}
	if c, ok := notify.Get(ch.Kind); ok {
		secrets = c.SecretKeys()
	}
	return dto.NotifyChannel{
		ID:         ch.ID,
		Name:       ch.Name,
		Kind:       ch.Kind,
		Enabled:    ch.IsEnabled(),
		Mode:       ch.Mode,
		Config:     notify.MaskConfig(ch.Kind, cfg),
		Filter:     dto.NotifyFilter(notify.ParseFilter(ch.Filter)),
		RatePerMin: ch.RatePerMin,
		CreatedAt:  ch.CreatedAt,
		UpdatedAt:  ch.UpdatedAt,
		SecretKeys: secrets,
	}
}

func toNotifyDeliveryDTO(dl *db.NotificationDelivery) dto.NotifyDelivery {
	var snap notify.Snapshot
	_ = json.Unmarshal(dl.Snapshot, &snap)
	out := dto.NotifyDelivery{
		ID:          dl.ID,
		FindingID:   dl.FindingID,
		EventKind:   dl.EventKind,
		ChannelID:   dl.ChannelID,
		ChannelName: dl.ChannelName,
		ChannelKind: dl.ChannelKind,
		State:       dl.State,
		Attempts:    dl.Attempts,
		LastError:   dl.LastError,
		BatchID:     dl.BatchID,
		CreatedAt:   dl.CreatedAt,
		SentAt:      dl.SentAt,
		NextAttempt: dl.NextAttemptAt,
		Severity:    snap.Severity,
	}
	if snap.Name != "" {
		out.Title = snap.Name
	} else {
		out.Title = snap.VulnClass
	}
	return out
}
