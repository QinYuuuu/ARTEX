# ARTEX 后端分层重构

持续迁移中 · 2026 年 12 月 13 日

HTTP 入口已迁至 `api/`，原 `server.Manager` 和 `internal/compat/` 已移除。当前重点是迁移剩余宿主工具编排、收敛存储边界、补齐分层验证。保留单进程部署、现有 HTTP 技术栈、PostgreSQL、SQLite 和前端目录布局。

## 当前架构

请求沿 **Handler → Component → Store 或外部客户端** 处理。Router 创建 Handler，Handler 通过组件构造函数取得业务接口，组件内部创建 Store 或客户端。入口负责共享资源的生命周期。

| 位置 | 职责与边界 |
| --- | --- |
| [cmd/artex](cmd/artex/main.go) · [config](config/) | 入口加载一次配置、初始化资源、启动服务并处理退出。配置解析只产生值，不创建目录、连接或后台任务。 |
| [api](api/) | Router 注册路由，中间件建立身份，Handler 处理参数、请求体上限和响应。共享编码与错误映射放在 `httpbase`，静态资源放在 `webui`。Handler 只经组件执行业务。 |
| [component](component/interface.go) | 根包集中声明接口，业务子包实现校验、权限判断、用例编排和结果组装。组件可借用所属运行模块，不能依赖 API、HTTP 类型或完整 Server。 |
| [db](db/) · [builder](builder/) | 两者同属基础设施层。`db` 长期保留在根目录，管理 PostgreSQL、schema、记录和 Store。`builder` 封装外部协议、文件和 SQLite。两者均不得反向依赖上层。 |
| [internal](internal/) | 各运行模块拥有状态、保护锁及生命周期。注册表、缓存和取消句柄由所属模块管理，按需提供查询或操作接口。 |
| [server](server/) | `Server` 已拆为启动编排根，只负责构造与生命周期，不承载业务状态。`Runtime` 持有进程级资源和绑定，`TaskCoordinator` 负责准入、删除屏障和任务存储适配，`Orchestrator` 承载暂未迁出的宿主工具编排与播种，执行循环归 `Engine`。`server/startup` 承接启动恢复与播种，`server/cron` 统一管理应用级后台工作。 |
| [common/dto](common/dto/) · [common/errors](common/errors/) | 跨层共享稳定值和错误类别。HTTP 专用类型留在 Handler，数据库记录留在 `db`，运行句柄留在运行模块。语义相同的纯值可以复用。 |

接口按业务职责划分。权限、生命周期或替换需求独立时再拆分。公开构造函数只接收必要配置和值，不公开注入 Store、客户端或工厂。组件间协作显式声明，禁止新增全局服务容器。

## 已完成的迁移

按业务查找实现时，从 [路由注册](api/router/) 进入对应的 [Handler](api/handler/) 和 [组件](component/)。下表只列跨包协作和容易混淆的归属。

| 业务 | 当前归属 |
| --- | --- |
| 任务、分类、模板、归档 | `component/tasks` 负责任务用例及归类，`taskcategory` 管理分类本身，`tasktemplate` 和 `taskarchive` 分别管理模板和归档。查询、选中项和状态发布共用 [任务运行模块](internal/runtime/task/)。 |
| 聊天、独立会话、旁路问答 | `chat`、`conversation`、`siderequest` 分别编排业务。任务轮次归 `internal/chatruntime`，独立会话和旁路状态分别归 `internal/runtime/conversation`、`internal/runtime/siderequest`。活动结果共用 `component/activity`。 |
| 设置、模型、角色、触发器 | 设置变更由 `component/settings` 持久化并发布。`internal/runtime/{settings,llm,trigger}` 分管热更新状态、模型缓存与限流、触发队列。模型协议、调用记录和限流实现位于 `builder/llm`。 |
| 资产、企业、探索、证据 | 组件经对应 Store 查询和写入。任务范围由 `db.TaskScopeStore` 管理，证据和报告文件由 `builder/file/finding` 处理，清理任务归 cron。 |
| 拦截、工具、流量 | 策略归 `component/intercept`，共享状态归 `internal/interceptruntime`。工具与流量分别借用所属运行模块。`builder/store/traffic` 借用已有录制器的 SQLite 连接、文件操作和写锁。 |
| 技能、工作区、外部客户端 | `component/skillsync` 编排同步，`internal/skillsyncruntime` 管理快照与运行状态。Git、MCP、工作区文件分别由 `builder/gitclient`、`builder/mcpclient`、`builder/file/workspace` 适配。 |
| 认证、通知、日志、状态与更新 | 协议和业务已分层。通知投递、日志持久化与更新维护由生命周期所有者启动。版本查询与更新共用发布缓存，**更新功能待评估是否移除，暂不扩展**。 |

可参考任务分类这条完整链路：[Handler](api/handler/taskcategory/handler.go) → [组件](component/taskcategory/service.go) → [Store](db/task_categories.go)。名称校验归组件，并发唯一性由数据库保证。批量归类在同一事务提交后才更新已加载的任务。

## 运行时与一致性

### 启动和退出

1. `cmd/artex` 加载配置，执行 `db.InitDB`、`db.MigrateDB` 和业务恢复。schema 与 seed 成功后才发布连接。`GetDB` 只读已发布实例，同配置复用，异配置拒绝替换。初始化失败可重试。
2. [server.New](server/server.go) 只组装 `Runtime`、`TaskCoordinator`、`Orchestrator` 和 `Engine`；[Runtime](server/runtime.go) 承接资源共享与绑定，[TaskCoordinator](server/task_coordinator.go) 承接任务执行适配，[Orchestrator](server/orchestrator.go) 承接宿主工具编排。数据库未就绪时返回 `db.ErrDBUninitialized`。资源所有权检查和清理回调登记共用 `Lifetime.mu`。同一生命周期只允许一个初始化者成功，部分失败按注册逆序释放。
3. [运行时绑定](server/runtime_bindings.go) 按应用身份发布。`RuntimeConfig()` 返回配置副本，不包含数据库凭据。重复构造 Handler 和组件不能重置状态或重复启动工作。模型客户端、限流和健康状态按配置 ID 隔离。
4. 退出时停止接收 HTTP 请求，停止更新维护，取消应用上下文。[Lifetime.Shutdown](server/lifetime.go) 在锁内封闭注册，锁外取消并等待 cron 和业务使用者，再关闭模型运行时、刷盘旁路快照、解除绑定和释放存储。最后由入口关闭共享数据库。启动失败也沿用此清理顺序。

请求内操作遵循请求 context。已准入的后台轮次、周期工作和同步任务遵循各自的生命周期。客户端断开不能意外取消已交给后台的工作。

独立会话的模型执行适配归 [模型运行模块](internal/runtime/llm/conversation.go)，借用应用准入与已有模型执行槽，保留先绑定、后发布模型的启动顺序及缓存共享；`server/conversation_runtime.go` 已移除。任务聊天与独立会话共用 [agent 附件消息拼接](agent/attachments.go)，`server/chat_attachments.go` 已移除，保留附件路径、消息格式和活动事件字段。

### 任务与存储

- [Registry](internal/runtime/task/registry.go) 持有任务索引、当前选择及配套锁。精确 ID 查询与当前任务别名分开处理。一次请求固定首次选中的任务，组件读取独立快照。展示状态和持久化状态分开推导。
- [生命周期写入](internal/runtime/task/writes.go) 按既有顺序取得状态锁、持久化、成功后发布内存状态。[taskStorage](server/task_storage.go) 负责存储适配和加载，启动与归档恢复复用同一加载逻辑。冲突可用 `errors.Is` 判断，保留原响应文案。
- [任务运行状态](internal/runtime/task/state.go) 唯一持有每个任务的模型链、生命周期及原生命周期锁保护的元数据和继承范围，并管理两组配套锁。`server.Task` 直接使用运行模块的快照和更新方法，不保留字段副本或旧状态类型别名；[句柄适配](server/task_registry.go) 负责必要的接口转发和执行资源适配，展示状态由运行查询统一推导，[加载适配](server/task_storage.go) 集中转换持久化记录。保留模型链版本检查、指针和切片深拷贝，以及纳秒级排队时间和秒级生命周期时间；状态提交、发布及外层锁顺序沿用既有流程。
- [任务通知与触发状态](internal/runtime/task/notifications.go) 同样由 `State` 唯一持有通知通道、触发队列及配套锁，零值可用，通道只初始化一次且仅暴露接收端。`server.Task` 仅保留 `taskruntime.Handle` 所需的通知转发，其余通知及事件取出直接使用 `State`，触发详情使用 `common/dto.TaskTriggerEvent`。保留非阻塞唤醒、批量事件及通过运行状态检查后才取出事件的顺序；目标和提示切片入队时复制。通知通道不关闭，消费者仍由执行上下文取消退出，重复加载不重置现有句柄的待消费通知。
- [任务基础信息](common/dto/task_info.go) 将身份、描述和创建时配置封装为纯值 `TaskInfo`，与 `server.Task` 的 Store、Guard 和运行状态分离。[运行快照](internal/runtime/task/snapshot.go) 返回基础信息、生命周期、模型链及解析后的状态；创建、列表和详情均由 [任务组件](component/tasks/snapshot.go) 组装最终 `dto.Task`，`server/task_snapshot.go` 已删除。`Handle` 只提供值读取与运行操作，不再要求任务响应、报告来源和探索结果的组装方法；报告与探索读取不再调用 Store。保留活动任务选择、展示状态优先级、时间单位、指针与切片隔离，以及 `source_task_ids` / `llm_profile_ids` 的空数组和 `company_ids` 的空值语义。 `SourceIDs`、`IsQueued` 和 `DisplayState` 的句柄方法已删除，查询直接复用快照、生命周期与模型状态。
- 删除和归档共用准入屏障和 [Drain.Wait](internal/runtime/task/lifecycle.go)，等待受请求取消和 10 秒上限约束。提交前失败恢复屏障。删除提交后先移除句柄、来源引用和选中项，再停止执行并清缓存，清理失败通过 `cleanup_warning` 返回。[归档](internal/runtime/task/archive.go) 提交后先停止执行并清缓存，再移除句柄。
- 组件定义原子性要求，Store 在 `db` 内完成事务和持久化错误转换。Bun 与 pgx 共用连接池，迁移查询优先使用 Bun，事务内复用当前执行器。跨 Store 的单库事务由 `db` 协调。
- 数据库、内存和文件分别有自己的提交边界。保留文件暂存、失败逆序恢复、提交后清理和中断恢复顺序。目录迁移不同时改 schema、存储格式或调度策略。

## 剩余工作与验收条件

| 工作 | 完成条件 |
| --- | --- |
| 拆分 [server.Task](server/task.go) | 基础信息、运行快照和任务响应组装已分离；继续收敛执行侧对具体任务句柄及 Store、Guard 的依赖。运行锁、通知通道和取消函数只由所属模块操作。保留状态发布、执行准入及退出语义。 |
| 迁移剩余编排 | `Server` 已无业务字段，剩余工作是把 `Orchestrator` 的跨任务、平台和证据工具按用例迁入组件或运行模块，逐步消除其中的直接数据库调用。启动、绑定、执行已有明确所有者；现有 `agent`、`guard` 等包先解耦再按需迁移。 |
| 收敛存储边界 | 处理 `db` 对 `notify`、`sidequestion` 类型的依赖。逐步迁移剩余原生查询和资产范围规则，保留事务、约束、锁顺序及并发语义。 |
| 完善自动验证 | 在 CI 中区分短测试、容器集成、竞态检测、依赖方向和 mock 一致性检查。前端、Docker 与发布构建纳入统一验证。 |

每次只迁移一个业务功能，每条路由和写操作保留一个权威实现。临时适配器只转发和转换类型，切换完成即删除。回退以该功能的路由和装配为单位，避免双写。保持路径、方法、权限、状态码、错误、JSON 字段、空数组与 `null`、时间单位、SSE、配置和归档格式兼容。

## 验证入口

- Handler 使用 `httptest` 与 mock 组件，组件使用 fake 或 mock Store。同包测试可构造私有实现。按 [.mockery.yaml](.mockery.yaml) 生成到 `_mocks/`，不手改生成文件，生产包不导入测试设施。
- 文件测试使用临时目录，协议测试使用本地服务。PostgreSQL 使用 [common/tests](common/tests/database.go) 和 testcontainers。Store 用 `InitTestDB`，跨层测试用 `InitSharedTestDB`，禁止读取业务数据库配置或并行替换共享实例。`-short` 可跳过容器测试，集成模式下容器或迁移失败必须报错。
- 移动嵌入资源时，同时检查 `db/schema.sql`、`api/webui/dist`、普通与 `embedui` 构建、[build.sh](build.sh)、[Dockerfile](Dockerfile) 和 [Release 工作流](.github/workflows/release.yml)。

在仓库根目录按改动范围选择验证命令。

```bash
# 分层单测与运行时并发
go test -short ./api/handler/taskcategory ./component/taskcategory
go test -race -short ./internal/lifecycle ./internal/runtime/task ./server/... ./cmd/artex

# 隔离 PostgreSQL，需可用的容器环境
go test ./db -run 'TaskCategory|TasksCategory|MissingCategory'
go test -race ./server -run 'RuntimeBorrowsSharedDatabase|TaskCategoryBatchRoute|InitializationFailureLeavesBorrowedDatabaseOpen'

# 检查普通与嵌入构建的依赖，server 的生产依赖中应无 api 包
set -o pipefail
go list -deps ./server/... | awk '/\/artex\/api(\/|$)/ {print; bad=1} END {exit bad}'
go list -tags embedui -deps ./server/... | awk '/\/artex\/api(\/|$)/ {print; bad=1} END {exit bad}'
```
