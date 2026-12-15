# ARTEX 后端分层重构

2026 年 12 月 15 日 · HTTP 入口已迁至 `api/`，`server.Manager`、`server.Orchestrator` 和 `internal/compat/` 已移除。任务执行已切换到内部运行句柄，剩余工作集中在存储边界和 CI。

## 当前架构

[Router](api/router/) 创建 Handler，Handler 创建组件，组件创建 Store 或外部客户端。以任务分类为例，[Handler](api/handler/taskcategory/handler.go) 解析请求，[组件](component/taskcategory/service.go) 校验名称，[Store](db/task_categories.go) 完成事务，数据库保证并发唯一性。组件接口集中在 [component/interface.go](component/interface.go)。

| 模块 | 职责 |
| --- | --- |
| [cmd/artex](cmd/artex/main.go) · [server](server/server.go) | 入口管理应用生命周期。Server 负责装配，Runtime 管共享资源，TaskCoordinator 管准入和删除屏障，Engine 管执行循环。 |
| [db](db/) · [builder](builder/) | 同属基础设施层。`db` 保留在根目录，管理 PostgreSQL 和 Store。`builder` 封装外部协议、文件和 SQLite。 |
| [internal](internal/) | 运行模块各自持有可变状态、锁和取消句柄。模型客户端、限流和健康状态按配置 ID 隔离。 |
| [宿主工具](internal/runtime/hosttool/) | 按任务、证据、复测、技能、平台和自定义执行拆分。[执行适配](server/task_tool_adapter.go) 按运行句柄提供的探索 ID 获取 Store，[启动模块](server/startup/) 负责恢复、首次播种和历史升级。 |

完整分层、构造和测试规范见 [AGENTS.md](AGENTS.md)。每次迁移一个业务功能，按路由和装配一起切换或回退。每条写路径只保留一个实现。

## 运行时与一致性

- **启动与退出**　`InitDB`、`MigrateDB` 完成 schema 和 seed 后才发布共享连接。`GetDB` 只读，初始化失败可重试。`db.DB` 通过 Bun 和 pgx 共享连接池，Store 使用 `Core` 执行查询。建表和会话锁使用同一条专用连接，内置数据通过 Bun 初始化。重复构造组件不得重置状态或启动后台任务。请求取消不影响已准入的后台工作。退出时先停止接收请求，再由 [Lifetime](server/lifetime.go) 取消并等待使用者、刷盘和解除绑定，最后由入口关闭数据库。
- **任务边界**　[存储适配](server/task_storage.go) 将 [db.Task](db/tasks.go) 转换为创建时的 [TaskInfo](common/dto/task_info.go)、生命周期和模型链初值。创建和恢复使用同一[句柄构造函数](internal/runtime/task/handle.go)，每个句柄独立持有状态和审计钩子。执行侧从句柄读取 `ExplorationID`，注册表不保存 Store。
- **任务列表统计**　[TaskStore](db/tasks.go) 用一条 Bun 查询汇总未删除任务的指标。五个 `LATERAL` 子查询分别按探索 ID 统计 Token、最近活动时间、目标进度和运行中的意图，按任务 ID 统计各严重度的漏洞数。结果按探索 ID 索引。
- **任务状态**　[Registry](internal/runtime/task/registry.go) 管索引、选中项和锁，单次请求固定首次选择。[State](internal/runtime/task/state.go) 管生命周期、模型链、通知和触发队列。[任务组件](component/tasks/snapshot.go) 从独立快照组装响应。保留模型链版本检查、非阻塞唤醒和批量取出顺序。排队时间用纳秒，生命周期时间用秒。
- **写入与恢复**　跨 Store 事务由 `db` 内负责写入的 Store 管理，沿用原有锁顺序。跨表共享的包内函数接收当前 `ctx` 和事务执行器。[生命周期写入](internal/runtime/task/writes.go) 提交后才发布内存状态。文件独立暂存，失败时逆序恢复，提交后清理。父任务引用在句柄发布前填好，发布后、执行前尽力持久化。
- **删除与归档**　共用[准入屏障](internal/runtime/task/lifecycle.go)，等待可取消，上限 10 秒。提交前失败恢复屏障。删除提交后先移除句柄、来源引用和选中项，再停止执行并清缓存，清理失败返回 `cleanup_warning`。[归档](internal/runtime/task/archive.go) 提交后先停止执行并清缓存，再移除句柄。
- **归档队列**　[归档 Store](db/task_archives.go) 使用 Bun 查询元数据、检查依赖和管理队列。领取按请求时间和 ID 排序，用 `FOR UPDATE SKIP LOCKED` 跳过已锁定的记录。重复入队保留原位置。归档中断后需手动重试，恢复和删除中断后自动重新排队。
- **归档写入**　[数据压缩、恢复和删除](db/task_archives_restore.go)通过 Bun 事务先取得 schema 协调锁，再锁定归档和任务行。压缩在表锁内复查资产归属。恢复时先重建资产映射，再写入任务、关联数据、流量证据和 LLM 记录。流式记录数量与清单不符时整笔回滚。外部文件处理仍由组件编排。
- **[旁路提问](docs/siderequest/README.md)**　[运行时](internal/runtime/siderequest/)捕获主 Agent 的结构化快照并绑定实际模型。[组件](component/siderequest/)负责上下文预算、历史摘要和独立回答。[Store](db/side_questions.go) 通过共享 DTO 读写快照与请求。
- **Agent、模型与对话**　[LLMStore](db/config.go) 管理模型配置和重试策略，[ModelRuntimeStore](db/model_runtime_store.go) 复用配置读取逻辑并查询故障转移链。[ConversationStore](db/conversation.go) 管理对话和活动历史，通过 [AgentStore](db/agents.go) 查询 Agent。绑定模型时先锁引用行，再锁模型。删除模型按任务、Agent、对话顺序锁定引用，获得模型锁后复查，发现新引用则回滚重试。对话历史与探索活动共用游标及翻页逻辑。
- **触发器**　[TriggerStore](db/triggers.go) 使用 Bun 读写配置、调度水位并查询事件。配置编辑保留所属 Agent 和上次触发时间。工具调用按探索 ID 和调用 ID 配对，以结果行 ID 推进水位。[组件](component/trigger/service.go) 通过配置获取已发布的队列和模型运行时，内部创建对话组件。
- **LLM 记录与用量**　[记录](db/llm_store.go)的分页和计数共用筛选条件，仅详情读取正文。常开[用量账本](db/llm_usage.go)与录制开关独立，实时与归档统计复用聚合逻辑，按 UTC 日分桶。裁判用量的天数只限制每日序列。[熔断状态](db/model_runtime_store.go)按配置 ID 更新，重启时只恢复仍在冷却的配置。
- **拦截与审批**　[InterceptStore](db/intercept.go) 管理规则、审批和执行记录，复用同一连接池上的对话与模型 Store。分页和计数共用筛选条件，只有详情读取审计快照。审批统一由 `ResolveIntercept` 检查待处理状态，保证只有一个决定生效。结果回写校验运行和调用标识。
- **探索存储**　[ExplorationStore](db/exploration.go) 负责探索主表、直接来源和漏洞关联事务。[节点](db/exploration_nodes.go)、[边](db/exploration_edges.go)、[资产锚点](db/exploration_anchors.go)、[活动](db/activity_store.go)、[主会话](db/main_sessions.go)和[任务约束](db/task_constraints.go)分别提供独立的 Store。各 Store 无状态，复用同一连接池。组件和 Blackboard 在调用时传入探索 ID，读取直接来源时用同一个 Store 传入来源探索 ID。[继承活动](db/exploration_sources.go)同时检查来源、意图终态和记录类型。取消意图在同一事务内锁定意图、保留共享节点、按 UTC 日汇总 Token 并清理独占记录。
- **漏洞与证据**　[列表、分组和导出](db/findings.go)与[资产树](db/finding_assets.go)共用 Bun 筛选条件，勾选导出按指定 ID 查询。漏洞登记和流量绑定共用[证据事务](db/evidence.go)，使用当前 Bun 执行器，外层事务统一负责提交或回滚。[复测](db/finding_retests.go)先锁漏洞再更新复测记录，确认修复后复用人工处置的状态变更和通知逻辑。
- **通知**　[组件](component/notify/)管理渠道配置、事件匹配和投递重试，[传输适配](builder/notify/)负责渲染与发送。[Store](db/notification.go) 分别提供管理和后台投递接口。渠道与投递统计在同一条 Bun 查询中分别聚合，待发数包含发送中的投递，积压时长只按最早的待发记录计算。漏洞写入事务通过保存点登记[事件快照](common/dto/notify.go)，分派事务调用组件的纯匹配函数，把投递写入和事件标记一起提交。
- **日志与聊天引用**　[LogStore](db/logs.go) 按 ID 倒序读取最近一页或指定 ID 之前的日志，按正序返回。[ChatMentionStore](db/chat_mentions.go) 按引用类型选择漏洞、企业和资产查询，使用 Bun 的 `UnionAll` 合并结果。各表和合并结果共用排序与分页规则，精确 ID 优先，再按 ID 降序、类型升序翻页。
- **资产范围**　[范围组件](component/assetscope/)统一解析企业和任务范围。企业创建与追加允许部分成功，替换和任务批量登记在写入前校验整批。[批量登记](db/task_assets.go)在归属锁内调用[任务范围写入函数](db/task_scope.go)，范围、资产和来源一起提交。
- **企业归属**　[企业 Store](db/companies.go) 使用 Bun 分批读取企业和范围。规则变更和归属重算共用事务和归属锁。实时查询与重算均依次匹配域名、最长网络前缀和备案号，同优先级取最小企业 ID。
- **资产写入**　[AssetStore](db/assets.go) 在最外层 Upsert 获取归属锁，将同一 `bun.IDB` 执行器传给企业归属查询和派生资产写入函数。数据库冲突更新保留显式归属并合并任务 ID。[手工关联](db/task_assets.go)先更新资产，让触发器生成关联记录，再写入用户指定的来源。
- **资产读取**　[AssetStore](db/assets.go) 通过 Bun 统一读取资产字段，按任务查询时一并读取当前任务的来源。类型、任务和范围条件作用于整个 DSL 表达式。[任务视图](db/task_assets.go) 只继承直接来源。[覆盖率](db/task_coverage.go)的合并视图包含锚定资产，声明范围查询只匹配范围规则。任务删除与归档各自在原事务内调用同一查询检查主机归属。
- **工具目录**　[重置目录](internal/runtime/hosttool/catalog.go) 只保存元数据。保留首次绑定与手动重置的差异、各升级标志的重试语义和复测工具的独立初始化。每轮从同一份自定义工具记录生成可调用项和延迟绑定。
- **工具与技能统计**　[工具存储](db/tools.go) 使用 Bun 初始化目录、更新绑定、查询自定义工具和统计调用次数。首次初始化保留已有编辑，绑定按工具逐项提交并支持重试。[技能统计](db/skills.go) 分开汇总命中和缺失的调用。[命令历史](db/activity_store.go) 的分页、总数与工具错误统计共用筛选条件，统计覆盖全部匹配的调用。

## 剩余工作与验收

1. 复核剩余原生 SQL，保留迁移专用连接、事务锁和保存点的会话语义。
2. CI 分开检查短测试、容器集成、竞态、依赖方向和 Mock 一致性，补齐前端、Docker 与发布构建验证。

迁移须保持 HTTP 路径、方法、权限、状态码、错误、JSON 字段、空数组与 `null`、时间单位、SSE、配置和归档格式兼容。目录迁移不改变 schema、存储格式或调度策略。更新功能待评估是否移除，暂不扩展。

## 验证入口

在仓库根目录按改动范围执行。Agent 单测通过 Mockery 生成的 Store 和 FindingRecorder 模拟依赖，数据写入、派生记录与事务行为在 `db` 包单独验证。PostgreSQL 测试使用 [common/tests](common/tests/database.go) 的隔离容器，禁止读取业务数据库配置。仅短测试可跳过容器，集成模式下启动或迁移失败必须报错。

```bash
# 分层单测与运行时并发
go test -race ./agent
go test -race ./api/handler/assetsync
go test -short ./api/handler/taskcategory ./component/taskcategory
go test -race ./component/siderequest ./internal/runtime/siderequest ./api/handler/siderequest ./internal/runtime/llm
go test -race -short ./internal/lifecycle ./internal/runtime/task ./internal/runtime/hosttool ./server/... ./cmd/artex
go test -race ./api/handler/notify ./component/notify ./builder/notify ./internal/notifyruntime
go test -race ./component/assetscope ./component/company ./component/tasks ./component/assetsync ./api/handler/company ./api/handler/tasks
go test -race ./component/asset ./api/handler/asset

# PostgreSQL 集成
go test -race ./db ./component/taskarchive ./api/handler/taskarchive ./server -run '^Test(TaskArchive|RecoverInterruptedArchive|Archive|Management|Snapshot|WriteTaskArchive|RemapArchive|FindingTrafficArchive|SideArchive|InterceptDetails|TaskRelationsAndLLM)'
go test -race ./db ./builder/llm/record ./builder/llm/client ./component/taskarchive ./server ./server/startup -run '^Test(Trigger|LLMRecords|LLMUsage|LLMHealth|SideUsageRecorded|RecorderPersists|TaskArchive|CoreTaskLifecyclePG)'
go test -race ./db -run '^Test(Agent|ConfigStores|Intercept|Side|FindingRetesterSeed|PoolProfiles|Profile|DeleteProfile|LLMStore|LLMRetry|TaskLLMProfile|TaskRelationsAndLLM|NonTaskProfile|CreateConversation|Conversation|DeleteConversations)'
go test -race ./db ./component/exploration ./component/taskarchive ./api/handler/exploration ./server -run '^Test(.*Finding|Retest|Evidence|RecordNotificationEventTx|TaskArchive|Deepen)'
go test -race ./db -run '^Test(Exploration|NodesPage|Intent|CompareAndSetIntent|CancelIntent|SoftDeleteIntent|HardDelete|InheritedActivity|ActivityHistory|TokenStatsBySession|TaskListMetrics)'
go test -race ./server -run '^Test(InheritedActivity|Deepen|TaskConstraint|TaskGoal|ProfileDeleteRestores)'
go test -race ./db -run 'Company|Companies|Scope|TaskAsset|ResolveAndRecompute|RecomputeAttribution|IntentAssets|ExplorationDirectSourceReadView'
go test -race ./db -run '^Test(AssetReads|AssetPagination|QueryBy|QueryDSL|CountsByType|AssetInterceptStore|DeleteTaskTrafficHosts|TaskDeleteCascadeAssets)'
go test -race ./db -run '^Test(AssetWrites|AssetUpsert|Upsert|AppendIP|DeleteByTaskID|RegisterTaskAsset|TaskAssetAttach|TaskScopeStore|CompanyLookup)'
go test -race ./server -run '^Test(CreateCompany|DeleteCompany|CompanyScope)'
go test -race ./db ./server -run 'Notify|Notification|FanOut|Claim|DigestBatch|DeliveryState|DeleteChannelCascades|FinishFindingRetestEmits'
go test -race ./db ./api/handler/chat -run '^Test(LogStore|ChatMention|SearchMentions|ReadStores)'
go test -race ./db ./component/taskarchive -run '^Test(Side|TaskArchive)'
go test ./db -run 'TaskCategory|TasksCategory|MissingCategory|ToolStore|ReadStores'
go test -race ./server -run '^Test(HostTool|WireTools|FindingWorkflow|FindingTraffic|Retest|PauseTaskTool)'
go test -race ./server -run 'RuntimeBorrowsSharedDatabase|TaskCategoryBatchRoute|InitializationFailureLeavesBorrowedDatabaseOpen'

# 两种构建下 server 的生产依赖均应排除 api
set -o pipefail
go list -deps ./server/... | awk '/\/artex\/api(\/|$)/ {print; bad=1} END {exit bad}'
go list -tags embedui -deps ./server/... | awk '/\/artex\/api(\/|$)/ {print; bad=1} END {exit bad}'
```
