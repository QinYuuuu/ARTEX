package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Autumn-27/artex/builder/notify"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	notifyruntime "github.com/Autumn-27/artex/internal/runtime/notify"
)

// 全局设置键（存在 settings 键值表里，无需建表）。
const (
	// settingNotifyEnabled 是推送总开关。默认开：它用于维护期一键止血，
	// 而不是功能的启用条件——真正的启用条件是「有没有配渠道」。
	settingNotifyEnabled = "notify_enabled"
	// settingNotifyPublicBaseURL 是生成漏洞详情回链的外部访问地址
	// （如 https://artex.example.com）。留空则消息里不带回链按钮。
	// 项目里没有可复用的外部地址配置，所以这里新增一项。
	settingNotifyPublicBaseURL = "notify_public_base_url"
	// settingNotifyDigestMinutes 是汇总模式的周期（分钟）。
	settingNotifyDigestMinutes = "notify_digest_interval_min"
)

const (
	// MaxNotifyAttempts 是单条投递的最大尝试次数，包含首次发送。
	MaxNotifyAttempts = 3

	// notifyLease 是领取投递时的租约时长。必须显著大于单次投递的最坏耗时
	// （notify 包的 HTTP 客户端超时 15 秒），否则会出现同一行被两个
	// dispatcher 同时投递。
	notifyLease = 3 * time.Minute
	// notifyFanOutPerTick 限制每轮分派的事件数，避免首次启用渠道时
	// 一次性把历史积压全部展开成投递任务。
	notifyFanOutPerTick = 200
	// notifyDefaultDigestMinutes 是汇总周期的默认值。
	notifyDefaultDigestMinutes = 30
	// notifyUnlimitedBurstPerTick 是渠道未设限流时的每轮投递上限。
	// 存在的意义是防止「一个渠道配成不限流 + 一次扫出上千条漏洞」把
	// 单轮循环拖成长时间阻塞。
	notifyUnlimitedBurstPerTick = 50
	// notifyMaxSendsPerChannelPerTick 是单渠道每轮最多投递几条。
	//
	// 这个上限由**租约时长**倒推：领取时给行打的是租约（notifyLease = 3 分钟），
	// 若一轮里串行投递的条数多到最坏耗时超过租约，后几条还没发完租约就过期了。
	// 单进程内无所谓（cron 在单个 goroutine 中串行调用，tick 不会重入），但**两个
	// 进程连同一个库**时，对端会把租约过期的行重新领走并重复发送，还会把
	// attempts 双份递增、在原进程仍在投递时就判成失败。
	//
	// 取值：3 分钟租约 / 30 秒单次超时 = 6 是**刚好用满租约**、零余量，
	// 不能取；取 5 让最坏耗时 150 秒留出 30 秒余量。这个关系由
	// TestNotifyTickBudgetFitsWithinLease 钉死——改 notifyLease、
	// notifySendTimeout 或本值中的任意一个都会让那条断言失败。
	notifyMaxSendsPerChannelPerTick = 5
	// notifySendTimeout 是单次投递的超时。它同时决定上一条常量的取值，
	// 两者相乘不能超过 notifyLease，见 TestNotifyTickBudgetFitsWithinLease。
	notifySendTimeout = 30 * time.Second
)

// notifyBackoff 是失败重试的退避序列，下标为已尝试次数。
// 3 次机会（含首次）与 MaxNotifyAttempts 对应，两者必须一起改。
var notifyBackoff = []time.Duration{
	time.Second,
	5 * time.Second,
	30 * time.Second,
}

// delivery performs one round of notification work. It starts no workers.
type delivery struct {
	store    db.NotificationDeliveryStore
	settings db.SettingsStore
	state    *notifyruntime.State
}

var _ component.NotificationDelivery = (*delivery)(nil)

// NewDelivery borrows published storage and rate-limit state without starting a worker.
func NewDelivery(cfg *config.Config) (component.NotificationDelivery, error) {
	store := db.NewNotificationDeliveryStore()
	if store == nil {
		return nil, errors.New("notification database is not initialized")
	}
	state, err := notifyruntime.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &delivery{store: store, settings: db.NewSettingsStore(), state: state}, nil
}

// DeliverPending 跑一轮：先分派新事件，再投递到期的任务。
//
// 任何一步失败都只记日志、不中断循环——通知系统的故障绝不能升级成进程级问题。
// 每个 tick 都是独立的，下一轮会自然重试。
func (n *delivery) DeliverPending(ctx context.Context) {
	if !n.enabled() {
		return
	}
	if _, _, err := n.store.FanOutPendingEvents(ctx, notifyFanOutPerTick, matchFilter); err != nil {
		slog.Warn("分派通知事件失败", "error", err)
		return
	}
	channels, err := n.store.Channels(ctx)
	if err != nil {
		slog.Warn("读取通知渠道失败", "error", err)
		return
	}
	baseURL := n.publicBaseURL()
	for _, ch := range channels {
		if !ch.IsEnabled() {
			continue
		}
		// 令牌桶的计量单位是**消息条数**（等价于 HTTP 请求数），不是漏洞条数。
		// 实时模式下两者相同（一条漏洞一条消息）；汇总模式下一整批漏洞合成
		// 一条消息，所以只消耗一个令牌。
		//
		// 两种模式都先问令牌桶、再按额度去领——顺序不能反，否则被限流挡下的
		// 投递已经消耗过重试次数。
		now := time.Now()
		if ch.Mode == db.NotifyModeDigest {
			tokens, claimLimit := digestTickPlan()
			if n.takeTokens(ch.ID, ch.RatePerMin, tokens, now) <= 0 {
				continue
			}
			n.stepDigest(ctx, ch, claimLimit, baseURL)
			continue
		}
		allow := n.takeTokens(ch.ID, ch.RatePerMin, notifyMaxSendsPerChannelPerTick, now)
		if allow <= 0 {
			continue
		}
		n.stepRealtime(ctx, ch, allow, baseURL)
	}
}

// digestTickPlan 返回汇总渠道本轮的令牌消耗与批次大小上界。
//
// 两个返回值是**两个不同的量纲**，这正是独立成函数的理由：
//
//   - tokens 是消息条数。一批漏洞合成一条消息、发一次 HTTP 请求，所以恒为 1。
//     rate_per_min 因此仍然对 digest 生效（每分钟最多这么多条汇总消息）。
//   - claimLimit 是这一批最多装几条漏洞。它只受内存上界约束，与请求预算无关。
//
// 曾经为了让 rate_per_min 对 digest 生效，把每轮请求预算
// （notifyMaxSendsPerChannelPerTick，由租约倒推而来）直接当批次大小传下去。
// 后果是 rate_per_min=20 的渠道在 3 秒的 tick 里只补到 1 个令牌，于是每条汇总
// 消息只装 1 个漏洞——digest 退化成「带汇总文案的实时推送」，读者收到的是一串
// 「近 30 分钟新增 1 个漏洞」，而 db.MaxDigestBatchSize 永不可达。
//
// 这个症状在端到端测试里不容易发现（现有用例都手动传一个够大的 limit 给
// stepDigest，绕过了 DeliverPending 里的额度计算），所以把决策收在这里由
// TestDigestTickPlanDecouplesBatchSizeFromSendBudget 直接钉住。
func digestTickPlan() (tokens, claimLimit int) {
	return 1, db.MaxDigestBatchSize
}

// stepRealtime 领取并投递某渠道的实时任务，一条漏洞一条消息。
func (n *delivery) stepRealtime(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	deliveries, err := n.store.ClaimRealtimeDeliveries(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		slog.Warn("领取实时投递失败", "channel", ch.ID, "error", err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.store.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("渠道类型 %q 未注册", ch.Kind))
		return
	}
	for _, dl := range deliveries {
		msg, err := n.renderSingle(ctx, dl, baseURL)
		if err != nil {
			// 渲染失败是本地数据问题，重试不会变好。
			_ = n.store.FailDeliveries(ctx, []int64{dl.ID}, err.Error())
			continue
		}
		n.send(ctx, channel, cfg, msg, []*db.NotificationDelivery{dl})
	}
}

// stepDigest 在批次到期时把某渠道的待发投递聚合成一条消息发出。
func (n *delivery) stepDigest(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	window := n.digestInterval()
	due, err := n.store.DigestBatchDue(ctx, ch.ID, window)
	if err != nil {
		slog.Warn("判断汇总批次失败", "channel", ch.ID, "error", err)
		return
	}
	if !due {
		return
	}
	deliveries, err := n.store.ClaimDigestBatch(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		slog.Warn("领取汇总批次失败", "channel", ch.ID, "error", err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.store.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("渠道类型 %q 未注册", ch.Kind))
		return
	}
	msg, included, err := n.renderBatch(ctx, deliveries, baseURL, int(window.Minutes()))
	if err != nil {
		_ = n.store.FailDeliveries(ctx, deliveryIDs(deliveries), err.Error())
		return
	}
	// 快照坏掉、没能进消息的那些投递要显式判失败。不这么做的话它们会留在
	// included 之外、既不进消息也不进失败列表——发送成功时它们的状态会被
	// 之后的批量标记漏掉，永远停在 sending 直到租约过期被反复领取。
	if skipped := excludeDeliveries(deliveries, included); len(skipped) > 0 {
		reason := "事件快照无法解析，本条漏洞无法渲染成消息"
		if fErr := n.store.FailDeliveries(ctx, deliveryIDs(skipped), reason); fErr != nil {
			slog.Warn("标记坏快照投递失败", "kind", ch.Kind, "ids", deliveryIDs(skipped), "error", fErr)
		}
		slog.Warn("跳过快照无法解析的投递", "count", len(skipped), "channel", ch.ID)
	}
	// 只把进了消息的那些交给 send：included[i] 与 msg.Items[i] 严格对应，
	// send 依赖这个对应关系把「渠道回报装下了前 K 条」落到正确的投递行上。
	n.send(ctx, channel, cfg, msg, included)
}

// send 投递并按结果流转状态。
//
// 同一批投递（汇总模式下可能几十条）共享一个发送结果：要么送达、要么整批重试。
// 不做逐条重试——汇总消息是一条，重发其中一部分会让批次语义错乱。
//
// 唯一的例外是**渠道长度上限导致的分段**：渠道回报实际只装下了前 K 条，
// 那么第 K+1 条起必须留到下一批，而不是跟着一起被标记成功。否则被截掉的
// 那些漏洞既不在消息里、也不在失败列表里，彻底消失。
func (n *delivery) send(ctx context.Context, channel notify.Channel, cfg map[string]any, msg notify.Message, deliveries []*db.NotificationDelivery) {
	// 单次投递设上限，避免某个渠道卡住把这一轮剩余渠道全部拖住。
	sendCtx, cancel := context.WithTimeout(ctx, notifySendTimeout)
	defer cancel()
	delivered, err := channel.Send(sendCtx, cfg, msg)
	if err == nil && delivered > 0 {
		if delivered > len(deliveries) {
			// 渠道回报的条数不可能超过投递数；真发生了说明渲染层算错了，
			// 按全部送达处理并把问题记下来，总好过把记录写乱。
			slog.Warn("渠道回报送达条数超过投递数，按全部送达处理", "delivered", delivered, "count", len(deliveries), "kind", channel.Kind())
			delivered = len(deliveries)
		}
		sent, rest := deliveries[:delivered], deliveries[delivered:]
		if err := n.store.MarkDeliveriesSent(ctx, deliveryIDs(sent)); err != nil {
			slog.Warn("标记已送达失败", "kind", channel.Kind(), "ids", deliveryIDs(sent), "error", err)
		}
		if len(rest) > 0 {
			// 本条消息已达渠道长度上限：剩下的立刻回队，由下一个 tick 续发。
			// 用 DeferDeliveries 而非 RescheduleDeliveries —— 这不是失败，
			// 不该消耗重试预算（领取时已经乐观 +1 了，那里会减回去）。
			if err := n.store.DeferDeliveries(ctx, deliveryIDs(rest),
				fmt.Sprintf("本条消息已达渠道长度上限，仅送达前 %d 条，其余留待下一批", delivered)); err != nil {
				slog.Warn("分段续发排队失败", "kind", channel.Kind(), "ids", deliveryIDs(rest), "error", err)
			}
		}
		return
	}
	if err == nil {
		// 渠道既没报错也没说送达了多少条。按失败处理（走退避），
		// 免得这条投递被反复领取却永远标记不掉。
		err = fmt.Errorf("渠道未报告送达条数（delivered=%d）", delivered)
	}

	// 失败处置**逐条**决定，而不是拿整批的最大尝试次数做判断。
	//
	// 曾经是 `if maxAttempts(deliveries) >= MaxNotifyAttempts` 整批判死，但批次里
	// 各条的尝试次数并不相同：一个已经重试两次的老投递（attempts=2）会把同一批里
	// 全新的投递（attempts=1）一起拖进 failed——新漏洞一条重试都没用上就永久丢了，
	// 与「不让老行拖新行下水」的初衷正好相反。
	permanent := notify.IsPermanent(err)
	var failIDs, exhaustedIDs []int64
	byDelay := map[time.Duration][]int64{}
	for _, dl := range deliveries {
		switch {
		case permanent:
			failIDs = append(failIDs, dl.ID)
		case dl.Attempts >= MaxNotifyAttempts:
			exhaustedIDs = append(exhaustedIDs, dl.ID)
		default:
			delay := notifyBackoff[min(dl.Attempts, len(notifyBackoff)-1)]
			byDelay[delay] = append(byDelay[delay], dl.ID)
		}
	}

	if len(failIDs) > 0 {
		if fErr := n.store.FailDeliveries(ctx, failIDs, err.Error()); fErr != nil {
			slog.Warn("标记失败状态出错", "kind", channel.Kind(), "ids", failIDs, "error", fErr)
		}
	}
	if len(exhaustedIDs) > 0 {
		reason := fmt.Sprintf("重试 %d 次后仍失败: %s", MaxNotifyAttempts, err)
		if fErr := n.store.FailDeliveries(ctx, exhaustedIDs, reason); fErr != nil {
			slog.Warn("标记失败状态出错", "kind", channel.Kind(), "ids", exhaustedIDs, "error", fErr)
		}
	}
	// 按延迟分组重排：只有 3 档退避，分组数天然很小，不必为每条单独发一次
	// UPDATE（那会让一个 500 条的批次产生 500 次往返）。
	for delay, group := range byDelay {
		if rErr := n.store.RescheduleDeliveries(ctx, group, delay, err.Error()); rErr != nil {
			slog.Warn("重排投递失败", "kind", channel.Kind(), "ids", group, "error", rErr)
		}
	}
	if len(failIDs)+len(exhaustedIDs) > 0 {
		slog.Warn("通知投递失败", "channel", deliveries[0].ChannelID, "kind", channel.Kind(), "permanent", len(failIDs), "exhausted", len(exhaustedIDs), "retry_groups", len(byDelay), "error", err)
	}
}

// excludeDeliveries 返回 all 中不在 keep 里的那些（按指针身份比较）。
// 用于找出「没能进消息」的投递——它们必须被显式处置，不能留在灰色地带。
func excludeDeliveries(all, keep []*db.NotificationDelivery) []*db.NotificationDelivery {
	inKeep := make(map[*db.NotificationDelivery]bool, len(keep))
	for _, dl := range keep {
		inKeep[dl] = true
	}
	var out []*db.NotificationDelivery
	for _, dl := range all {
		if !inKeep[dl] {
			out = append(out, dl)
		}
	}
	return out
}

// adapt 取渠道实现并解析其配置。
// 返回 ok=false 表示类型未注册，投递应直接判失败而不是无限重试。
func (n *delivery) adapt(ch *db.NotificationChannel) (notify.Channel, map[string]any, bool) {
	channel, ok := notify.Get(ch.Kind)
	if !ok {
		return nil, nil, false
	}
	var cfg map[string]any
	if len(ch.Config) > 0 {
		// 配置解析失败时给一个空 map：渠道自身的 Validate 会报出「缺哪个字段」，
		// 那个错误比 JSON 解析错误更能指导用户修复。
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return channel, cfg, true
}

// renderSingle 渲染单条漏洞消息。
func (n *delivery) renderSingle(ctx context.Context, dl *db.NotificationDelivery, baseURL string) (notify.Message, error) {
	snap, err := parseSnapshot(dl)
	if err != nil {
		return notify.Message{}, err
	}
	item, err := n.itemFor(ctx, snap, baseURL)
	if err != nil {
		return notify.Message{}, err
	}
	return notify.Message{Items: []notify.Item{item}, HomeURL: baseURL}, nil
}

// renderBatch 渲染汇总消息。逐条解析快照——单条坏了只跳过那一条，
// 不让它把整批汇总拖没。
//
// 返回值 included 与 msg.Items **严格一一对应**（第 i 个投递 ↔ 第 i 个条目）。
// 这个对应关系是硬要求：调用方按「渠道回报装下了前 K 条」来决定前 K 个投递
// 标记已送达。若这里跳过了坏快照却不把跳过的投递从 included 里剔除，
// 下标就会错位——本该失败的坏条目会被标成已送达，而好条目被误判为未送达。
// 坏掉的那些由调用方显式标记失败，见 stepDigest。
func (n *delivery) renderBatch(ctx context.Context, deliveries []*db.NotificationDelivery, baseURL string, windowMinutes int) (notify.Message, []*db.NotificationDelivery, error) {
	items := make([]notify.Item, 0, len(deliveries))
	included := make([]*db.NotificationDelivery, 0, len(deliveries))
	for _, dl := range deliveries {
		snap, err := parseSnapshot(dl)
		if err != nil {
			// 坏快照不进消息，也不进 included——它的处置由调用方负责
			// （显式标记失败，而不是混在「已送达」里蒙混过关）。
			slog.Warn("汇总批次中跳过无法解析的快照", "delivery", dl.ID, "error", err)
			continue
		}
		item, err := n.itemFor(ctx, snap, baseURL)
		if err != nil {
			return notify.Message{}, nil, err
		}
		items = append(items, item)
		included = append(included, dl)
	}
	if len(items) == 0 {
		return notify.Message{}, nil, fmt.Errorf("汇总批次 %d 条投递全部无法解析", len(deliveries))
	}
	return notify.Message{
		Items:         items,
		Batch:         true,
		WindowMinutes: windowMinutes,
		HomeURL:       baseURL,
	}, included, nil
}

// itemFor 把事件快照渲染成待推送条目，顺带解析资产名与详情回链。
func (n *delivery) itemFor(ctx context.Context, snap dto.NotifySnapshot, baseURL string) (notify.Item, error) {
	assets, err := n.assetNames(ctx, snap.AssetIDs)
	if err != nil {
		// 资产名解析失败不该阻止推送：读不到名字比收不到通知轻得多，
		// 消息里少一行资产而已。
		slog.Warn("解析资产名失败", "finding", snap.FindingID, "error", err)
	}
	item := notify.Item{
		FindingID:  snap.FindingID,
		Name:       snap.Name,
		VulnClass:  snap.VulnClass,
		Severity:   snap.Severity,
		Summary:    snap.Summary,
		Assets:     assets,
		FromStatus: snap.FromStatus,
		ToStatus:   snap.ToStatus,
	}
	if baseURL != "" {
		// 详情页路由见 web/src/app/(main)/function/findings/detail/page.tsx，
		// 它从 query 参数 id 读取漏洞 id。
		item.DetailURL = fmt.Sprintf("%s/function/findings/detail?id=%d", baseURL, snap.FindingID)
	}
	return item, nil
}

// takeTokens applies the per-round unlimited budget before consuming shared tokens.
func (n *delivery) takeTokens(channelID int64, ratePerMin, want int, now time.Time) int {
	if want <= 0 {
		return 0
	}
	if ratePerMin <= 0 {
		return min(want, notifyUnlimitedBurstPerTick)
	}
	return n.state.TakeTokens(channelID, ratePerMin, want, now)
}

// enabled 读取总开关。
func (n *delivery) enabled() bool {
	return n.settings.GetBool(settingNotifyEnabled, true)
}

// publicBaseURL 返回回链用的外部地址，去掉尾部斜杠。
func (n *delivery) publicBaseURL() string {
	v, ok, err := n.settings.GetSetting(settingNotifyPublicBaseURL)
	if err != nil || !ok {
		return ""
	}
	return trimTrailingSlash(v)
}

// digestInterval 返回汇总周期，非法或未配置时回落到默认值。
func (n *delivery) digestInterval() time.Duration {
	v, ok, err := n.settings.GetSetting(settingNotifyDigestMinutes)
	if err != nil || !ok {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	m := 0
	if _, err := fmt.Sscanf(v, "%d", &m); err != nil || m <= 0 {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	return time.Duration(m) * time.Minute
}

// parseSnapshot 解析投递对应事件的快照。
func parseSnapshot(dl *db.NotificationDelivery) (dto.NotifySnapshot, error) {
	var snap dto.NotifySnapshot
	if len(dl.Snapshot) == 0 {
		return snap, fmt.Errorf("投递 %d 的事件快照为空", dl.ID)
	}
	if err := json.Unmarshal(dl.Snapshot, &snap); err != nil {
		return snap, fmt.Errorf("解析投递 %d 的事件快照失败: %w", dl.ID, err)
	}
	if snap.Kind == "" {
		// 事件类型以事件行为准，快照里那份可能由旧版本写过。
		snap.Kind = dl.EventKind
	}
	return snap, nil
}

func deliveryIDs(deliveries []*db.NotificationDelivery) []int64 {
	out := make([]int64, 0, len(deliveries))
	for _, dl := range deliveries {
		out = append(out, dl.ID)
	}
	return out
}

func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}
