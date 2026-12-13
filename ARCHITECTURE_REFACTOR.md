# ARTEX 后端分层重构设计

状态：持续迁移中。更新：2026 年 12 月 13 日。

已完成模块仅记录最终职责和关键契约；仍有运行时适配或业务待迁移的模块保留边界说明。同一业务职责优先共用接口，也可直接复用所属运行模块的具体实现。分层、状态唯一所有权及生命周期约束继续适用。

任务事件、探索记录、独立会话和拦截执行详情共用 `component/activity` 将 `db.Activity` 转换为 `dto.Activity`。单条记录和列表保留相同的时间格式、来源任务、继承标记与可空字段，列表保持输入顺序，空列表编码为 `[]`。

独立会话的同步／异步启动和退出清理统一由 `internal/runtime/conversation.State.Run` / `Start` 管理，借用原应用 context 和运行模块发布的窄接口 `Admission`，复用既有忙碌状态、取消句柄及配套锁，不新增 Runner、注册表或共享状态。运行模块先登记取消句柄、再申请生命周期准入；拒绝时释放会话状态，接受后在执行及其延迟清理结束后清除状态，最后释放生命周期计数。`component/conversation` 承接单轮执行业务：复测状态读写、执行参数读取、活动与结果写入、会话 touch 均通过 Store 完成；会话执行适配通过 `internal/runtime/llm.Execution.ResolveChat` 解析模型并复用 ChatAgent 和限流状态。`internal/compat/conversation` 及 Server 的单轮执行函数已删除。触发子系统按职责拆分：`internal/runtime/trigger` 唯一持有每 agent 的队列、运行计数、行为快照及锁，并通过应用生命周期准入启动运行；`component/trigger` 负责触发条件、合并规则与消息组装，单次运行通过 `component.Conversation.RunNew` 完成建会话、写用户轮次和同步执行，`server/trigger_queue.go` / `trigger_merge.go` / `trigger_dispatch.go` 已删除。生命周期测试迁入运行模块，覆盖立即停止、同步等待、取消期间保持忙碌、退出等待最终清理、拒绝新运行及异常退出，不依赖完整 Server 或数据库；既有 Handler／Component 测试继续验证协议和发送顺序。

旁路问答的单条请求和历史查询已移入 `component/siderequest`，移除 `Server.sideRequest`、`Server.sideRequestHistory` 及兼容层的 `ReadRequest`、`ReadHistory` 回调。组件通过 `db.SideRequestStore` 读取持久化请求、历史和当前回答，负责 20 条分页、下一页游标及快照结果组装；保留空数组与 null、缺失记录、错误和请求 context 的传递。Store 借用已初始化的共享连接池并复用原查询。模型可用性由组件直接查询共享模型运行模块；提交、清除和取消的迁移见下文。

旁路请求准备已移入 `component/siderequest.Prepare`，删除 `Server.prepareSideRequest` 和兼容层的 `PrepareRequest`。组件通过现有会话、任务和探索 Store 完成父级校验，通过任务注册表按原始字符串 ID 精确读取探索 ID，并查询同一应用的删除屏障。快照先读取原共享状态中的最新内存版本，再经 `SideRequestStore.Snapshot` 回退到持久化版本；原 `Server.sideSnapshot`、`Server.latestSideSnapshot` 和兼容层的 `LatestSnapshot` 回调均已删除，组件直接读取共享旁路运行状态中的缓存。保留服务不可用优先、任务删除检查先于 Worker ID 校验、跨探索隔离、停止 Worker 的冲突响应及清除请求不读取快照。构造函数复用已有任务注册表和旁路状态，不新增 runtime、连接池或后台任务。

旁路提交、清除和取消已移入 `component/siderequest`，删除 `server/side_requests.go` 和兼容层的 `SubmitRequest`、`ClearHistory`、`CancelRequest` 回调。组件通过 `db.SideRequestStore` 完成幂等查询、快照保存、请求创建及历史清除，直接协作 `component/chatmentions` 解析引用。`internal/runtime/siderequest.State` 唯一持有运行登记、取消句柄、完成信号及命令锁，复用原应用 context 和 `lifecycle.Group`；快照刷新、任务归档及 Worker 取消共用这份状态。保留快照提交先于请求创建、登记先于启动、清除先取消再持久化、最终写入完成后发布退出信号的顺序，以及 4 路并发和 120 秒超时。快照缓存及配套锁由同一旁路运行状态管理；模型校验、回答执行、增量与最终落盘、摘要读写、快照刷新及归档前等待均已移入组件，组件构造只借用已初始化状态。已迁移用例删除完整 Server/HTTP/数据库跨层测试，Handler 使用 mock Component，Component 使用 `.mockery.yaml` 生成的数据库 Store mock，运行模块单测覆盖生命周期，数据库容器测试覆盖真实写入和清除竞态。


聊天状态、停止、上传准备和上传释放已移除 `Server` 业务回调。`component/chat` 通过任务查询接口处理任务校验，文件目录操作由 `builder/file/chat` 承接；工作目录作为值由 Router 传至组件。`internal/chatruntime` 唯一持有任务对话的忙碌状态、取消句柄、锁和上传操作令牌，上传仍通过现有任务运行模块进入删除屏障，建目录失败会释放操作。组件重复构造复用同一状态，取消后直到运行结束才清除忙碌标记。独立会话的状态由 `internal/runtime/conversation` 单独持有，任务状态不再写入该映射。取消原因类型移入 `common/errors`，Agent 保留别名与相同的停止原因实例。

任务聊天发送编排已迁入 `component/chat`：组件完成引用快照、任务存在性与删除屏障检查、忙碌准入、主 Agent/规则模式分支选择，以及人类轮次活动记录组装。`internal/chatruntime` 通过 `Execution` 窄接口取得应用生命周期准入、任务会话分段、活动写入、主 Agent 发送器和纯规则回退；Server 仅保留任务句柄、Agent 构造、引擎活动写入与 LLM 调用计数适配，`internal/compat/chat` 已删除。发送仍保持既有顺序：准入在首条活动写入前完成，实时步骤经 SSE 推送，后台轮次不绑定请求上下文。

聊天发送前的任务检查已移除 `Server.prepareChat` 和 `internal/compat/chat.PrepareTask` 回调。`component/chat` 通过现有 `internal/runtime/task.TaskReader` 解析明确任务 ID 或当前任务别名，并检查所选任务的删除屏障。保留检查先于 JSON 解码、固定解析后的任务 ID、缺失任务 404 和删除中任务 409 的行为；发送时的并发准入检查仍由原运行模块负责。组件测试使用 mock TaskReader，现有 Handler 协议测试与 Server 准入测试覆盖调用顺序和并发删除检查。

聊天附件保存已移除 `Server.saveChatUpload` 和 `internal/compat/chat.SaveFile` 回调。`component/chat` 通过 `builder/file/chat.Store` 保存文件并组装附件 DTO，保留顺序上传时的重名编号、原始大小字段及相对/绝对路径格式；上传准备与操作释放已迁入组件和聊天运行模块。文件复制和重名行为使用临时目录验证，组件测试无需 Server 或数据库。

任务目标 CRUD 已统一到 `component/tasks`，通过 `db.ExplorationStore` 和 `internal/runtime/task.Registry` 完成当前探索查询、跨任务校验及提交后通知；Server 目标回调已移除。列表保留 10000 条上限、ID 倒序、空数组及 RFC3339 时间。新增／编辑成功后通知原任务并尝试恢复，再回读；关联或恢复失败不影响已提交结果，回读失败不回滚。删除先读取原文本，提交后通知，不恢复任务。组件及隔离 PostgreSQL 测试覆盖跨任务隔离、删除屏障和通知／恢复顺序。

任务目标、约束、意图控制与重跑的写操作通过 `internal/runtime/task.TaskRegistry.BeginOperation` 进入删除屏障，与任务启动共用当前应用的 `Runner.BeginOperation`。引擎继续管理删除锁与在途计数。已删除 Server 和 `internal/compat/tasks` 的独立准入回调，保留各入口的校验顺序、冲突响应与释放时机。

单条意图重跑与批量重开 blocked 意图已移入 `component/tasks/control.go`。组件按精确任务 ID 通过 `taskExplorationStore` 取得探索 Store，先快照将被重开的意图，再调用 Store 的 `ReopenIntent` / `ReopenBlockedIntents`；有变化时通过 `TaskRegistry.Admit` 按 `resume` 模式申请调度。准入失败时按原顺序恢复意图状态与 blocked 原因，恢复失败仍拼接在原错误之后，未重开任何意图时不申请调度。`internal/compat/tasks` 的两个重跑回调及 Server 的 `rerunIntentCore`、`rerunBlockedCore`、`restoreRerunIntent` 已删除。保留意图 ID 解析先于删除屏障、400/409 响应、批量仅统计 blocked、日志时机和操作释放。Component 使用 mock Store 覆盖成功、不可重开、准入回滚和无变化路径。

会话、任务和 Agent 在绑定模型配置前共用 `component/internal/llmprofile.Ready`。它通过 Store 的 `ProfileByID` 检查配置是否存在、API Key 去除首尾空白后是否非空。读取失败仍按配置不可用处理，各组件保留原有错误消息。会话创建和切换配置通过 `db.LLMStore` 校验，清除绑定时跳过查询。已删除 Server 和 `internal/compat/conversation` 的 `ProfileReady` 回调。消息发送时的模型解析和会话执行仍由原运行模块负责。

独立会话发送前的引用解析由 `component/conversation` 直接调用 `component/chatmentions`，删除 `Server.composeChatMentionMessage` 及 `server/chat_mentions.go`。会话兼容层的 `PrepareMessage` 收敛为只检查模型可用性的 `CheckModel`；同一注册项同时提供原应用 context，保持引用解析不绑定请求取消。发送仍按引用解析、模型检查、忙碌准入、活动写入及启动的顺序执行，历史保留用户原文与附件，模型接收展开后的引用快照。测试按层隔离：Handler 使用 mock Component 验证发送响应；Component 使用已有 mock 验证引用快照、发送顺序、失败无写入、附件消息及 context；引用目录、分页和持久化记录读取由 `db` 的隔离 PostgreSQL 测试验证，Store 接口与实现统一在 `db/chat_mentions.go`，测试统一在 `db/chat_mentions_test.go`。移除 Server 中串联 HTTP、组件、数据库和模型执行的对应引用／会话测试；会话运行状态与取消在所有者包内单独验证。

任务创建和更新模型链共用 `component/tasks` 的配置校验。组件按请求顺序逐项检查 ID 是否为正数、是否重复及配置是否可用，空链无需查库。保留旧字段 `llm_profile_id` 的兼容处理、首个错误的优先级和原有错误响应。`Server.validateTaskProfileIDs` 和 `internal/compat/tasks` 的 `ValidateProfiles` 回调已删除。模型链替换经 `internal/runtime/task.TaskRegistry` 暴露，运行状态发布和调度仍由 Server 侧执行资源负责。

任务启动、创建和删除由 `internal/runtime/task.Registry` 实现，三个方法统一归入 `TaskRegistry` 接口。`component/tasks` 通过 `LookupExecution` 一次取得同一应用的 `TaskRegistry` 和 `TaskReader`。每个应用的注册表视图各自持有执行资源和引擎引用，底层任务集合、当前选择及配套锁由同一份 `registryState` 管理。释放一个应用的绑定不影响其他应用。`internal/compat/tasks` 中的 `RunTask`、`CreateTask`、`DeleteTask` 三个回调已删除。启动按精确 ID 重新获取任务，释放注册表读锁后使用应用 context 运行。创建时 `Registry.CommitCreation` 在关联企业时与企业删除共用锁，持久化成功后一起发布句柄和当前选择，解锁后启动。HTTP 与其他创建路径共用 `Admission.Launch`，先完成初始化并释放操作计数，再申请调度准入。

删除先取得原调度屏障，取消任务聊天，与归档共用 `Drain.Wait`，在请求 context 和 10 秒时限内依次等待引擎、聊天和旁路请求退出。存储提交前失败恢复原屏障，提交后即使清理失败也会通过 `Registry.Forget` 移除句柄、清除来源引用并回退当前选择，再停止引擎并清除缓存，响应保留计数和 `cleanup_warning`。归档仍先停止引擎、清除缓存，再移除句柄。运行模块不导入 Server、Component 或数据库包。任务 Agent 缓存由 `internal/runtime/llm.Runtime.EvictTask` 按任务 ID 清理，`server/task_lifecycle.go` 负责对接这些资源和现有存储操作。测试覆盖创建提交与发布顺序、操作释放、拒绝重复删除、请求取消、提交后的清理告警、隔离 PostgreSQL 的 HTTP 流程和文件／流量回滚。

任务列表、详情、元数据与分类写入后的快照、统计及探索页的任务状态已移出 Server 回调。应用通过 `internal/runtime/task.BindExecution` 一次发布原注册表、引擎及生命周期资源，只读组件通过 `LookupQueries` 获取同一份绑定。任务、探索和统计组件统一使用 `TaskReader` 读取任务快照和引擎状态。`Registry.Ordered` 为列表和 `Manager.List` 共用，复制成员后释放读锁，每个任务只读取一次置顶时间，按置顶时间及数字 ID 倒序排列。详情和分组状态使用精确 ID，统计允许空 ID 和 `active`，查询期间始终观察首次选中的任务。任务创建、列表和详情共用 `task.Snapshot`，保留终态、排队、暂停及已启动但模型链耗尽时的显示规则。引擎继续持有运行状态、心跳及删除屏障。已删除 `internal/compat/status`、`internal/compat/tasks` 的三个查询回调、`internal/compat/exploration` 的任务状态与删除状态回调。测试覆盖排序、精确 ID、切换选中项、状态优先级、快照隔离、绑定释放及隔离 PostgreSQL 上的写后读取。

任务存在性、审计、工作上下文与资产变更通知已移出 `internal/compat/tasks` 和 Server 回调。组件通过 `internal/runtime/task.Registry.Exists` 按精确 ID 检查任务，无需构造任务快照或推导引擎状态。`Registry.WorkContext` 返回任务 ID、探索 ID 和覆盖度开关，组件根据自身的 `db.AssetStore` 判断资产服务是否可用。资产注册、关联或解除关联成功后，`Registry.Notify` 按精确 ID 重新查找任务，释放注册表读锁再发送通知。写入失败或查找时任务已移除则不通知。

任务约束的查询、新增、编辑和删除已移入 `component/tasks/constraints.go`。组件通过 `internal/runtime/task.Registry.ExplorationID` 按精确任务 ID 读取探索 ID，释放注册表读锁后使用共享连接池上的 `db.ExplorationStore`，并负责校验和 DTO 转换。`internal/compat/tasks` 和 Server 中的四个约束回调已删除。写请求在解析正文前仍经通用 `BeginOperation` 进入删除屏障保护范围，执行时重新检查任务是否存在。保留空列表、字符串 ID、RFC3339 时间、新增时的 `human` 来源和原有错误映射，写操作不通知 planner。测试覆盖跨任务读写隔离、删除时的冲突和操作释放。

任务归类写操作进一步退出 Server：`component/tasks` 内部创建 `db.TaskCategoryStore`，单任务和批量归类直接调用 Store 并组装 DTO；`internal/runtime/task.Registry.CommitCategoryAssignment` 复用 `stateMu`，在数据库提交成功后查找已加载句柄，释放注册表读锁，再发布分类字段，保留原锁顺序与失败不发布语义。批量操作仅发布 Store 返回的成功任务 ID，继续保留缺失任务逐项报错、ID 规范化去重、清空分类的 null 响应和原 HTTP 契约。`Manager.SetTaskCategory` / `SetTasksCategory`、`taskCategories` 字段及 `internal/compat/tasks` 对应两个写回调已删除；任务执行控制等剩余操作随后也迁出兼容层（见下）。测试覆盖 mock Store、成功提交后的响应快照、批量部分成功、错误不发布、与分类改名的提交顺序，以及两个组件复用同一已发布注册表。

技能 Git 同步由 `component/skillsync` 编排 Git／文件用例，`internal/skillsyncruntime.State` 唯一持有快照、锁、取消和完成状态；`component/skill` 复用已发布实例，旧兼容包和 Server 业务回调已删除。`skillsync.New(root)` 内部创建客户端，检查点提交成功后才发布快照；`server/cron` 负责唯一轮询及停止等待。手动同步使用应用 context，推送使用请求 context，保留互斥、超时及磁盘格式。分层测试覆盖共享实例、失败不发布、并发准入和退出清理。

`api/httpbase` 统一提供 JSON 响应编码与业务错误到 HTTP 状态码的映射。已迁移 Handler 的重复错误映射改为调用 `WriteError`，通过错误类别参数保留各接口既有映射范围，未识别错误仍返回 500；特殊成功状态码、正文限制、流式响应和错误消息保持原样。

状态查询由 `api/handler/status` → `component/status` 负责，使用既有 Store 与 `internal/runtime/task.TaskReader`，无 Server 业务回调。保留 `/api/health` 免登录及版本字段、`/api/stats` 鉴权与任务选择、404／降级、null 和秒级心跳；`POST /api/gc` 保持鉴权及 `200 {"removed":0}` 占位响应。协议、组件和绑定生命周期测试覆盖这些契约。

静态资源统一在 `api/webui`：普通构建保留开发提示，`embedui` 从 `api/webui/dist` 嵌入，保持文件、目录页面、HTML 和 SPA 回退顺序。Router 内部创建 Handler，构建脚本、Docker 和 Release 使用同一路径；两种构建均有静态响应和鉴权测试。旧 `server/webui_*.go` 与 `internal/compat/legacyhttp` 已删除。

已清理无调用的 `Manager.Enrich` / `DequeueTask`、仅旧测试使用的 `SetTaskPaused` / `Engine.SetAgentResolver`，测试改用现行暂停／模型解析入口；Server 中的 Task／Goal／Constraint／Activity DTO 别名已收敛为 `common/dto` 类型，仍被调用的值转换函数和运行时适配保留。

`cmd/artex` 直接构造 Router 和 HTTP 服务。`server/routes.go` 已删除，应用资源绑定集中在 `server/runtime_bindings.go`。`model_runtime.go` 绑定模型运行资源，当前任务唤醒由任务注册表负责，约束注入开关由 `component/settings` 读取。删除屏障与等待退出归入 `task_lifecycle.go`，移除 `server_mgmt.go`。附件消息组装位于 `chat_attachments.go`，直接复用 `dto.ChatAttachment`。

任务相关路由定义统一集中在 `api/router/tasks.go`，涵盖任务管理、分类、模板、归档、任务聊天、任务拦截、活跃任务、报告和审计入口。按 Handler 保留分组注册函数，其他业务的路由入口转调相应任务注册函数，HTTP 路径不变。任务侧问路由保留在 `api/router/side_questions.go`。

`POST /api/active` 和 `GET /api/tasks` 共用 `internal/runtime/task.Registry` 中的活跃任务选择。`component/tasks` 通过 `SelectActive` 按精确 ID 切换，成功后用 `TaskQueued` 重新查找任务，在释放注册表读锁后读取排队状态。排队中或已移除的任务不请求运行。列表通过 `ActiveID` 读取当前仍存在的任务。`Manager.SetActive` 及 `internal/compat/tasks` 中选择、读取活跃 ID、读取排队状态三个回调已删除。启动任务仍通过 `RunTask` 交给 Engine，沿用应用生命周期 context。保留原鉴权、400/404、空 ID 不能清除选择及响应格式。

报告与审计分别由 `api/handler/tasks` → `component/tasks` 处理，注册表一次选择任务后返回值快照，Server 回调已删除。报告保留缺省／`active`／精确 ID、`404 no active task`、当前探索最多 1000 条 finding、六类资产各 100000 条上限、尽力生成及 Markdown 响应。审计保留缺失任务 `200 []`、无记录时的空 entries／attributions、条目顺序、秒级时间和可选字段；Guard 仍独占记录及锁。协议、组件与运行模块测试覆盖选择一致性、降级和快照隔离。

`GET /api/tasks`、`GET /api/tasks/{id}`、`PATCH /api/tasks/{id}` 三条任务查询与展示元数据路由已迁入 `api/router/tasks.go` → `api/handler/tasks` → `component/tasks`。`component.Tasks` 负责名称校验、列表聚合及归档阻塞标记；公开值类型位于 `common/dto/tasks.go`，统计通过 `db.TaskStore.TaskListMetricsAll` 复用原有批量查询，归档依赖复用 `db.TaskArchiveStore`。`component/tasks` 直接调用 `db.TaskStore.UpdateTask` 更新名称和置顶状态，`internal/runtime/task.Registry.CommitMetadata` 复用状态锁，先提交数据库，再按精确 ID 查找任务，释放注册表读锁后一次发布名称与置顶时间（Unix 秒）。写入失败、记录不存在或提交期间任务已移除时不发布。已删除 `Manager.UpdateTaskMetadata` 和 `internal/compat/tasks` 的元数据写回调。查询和写入响应仍通过现有快照读取引擎状态，写入响应不附加归档查询。保留列表排序、统计失败降级、空数组与 null、404 优先于正文解码、16 KiB 正文限制和部分更新语义。Handler 和 Component 分别使用 mock 测试协议与业务逻辑，注册表测试验证提交与发布顺序，Store 测试使用隔离 PostgreSQL 验证持久化行为。

其余 34 条 `/api/tasks` 子路由也已迁入同一分层：`api/router/tasks.go` 注册任务创建/删除、分类、执行控制、意图干预、资产/覆盖度/范围、目标、约束和任务 LLM 路由，同一文件注册任务级拦截规则路由。`api/handler/tasks` 按子域拆文件承载协议，`component/tasks` 的 `service` 实现扩展后的 `component.Tasks`，负责请求归一化、名称/ID/kind/message 校验、批量逐项结果与 DTO 转换；任务级拦截规则归入 `component/intercept`（`component.TaskAssetRules`、`NewTaskAssetRules`），复用 `NormalizeAssetRule` 与 `db.AssetStore`。公开值类型扩展于 `common/dto/tasks.go`、`common/dto/task_workspace.go`。任务及意图控制、工作消息、LLM 链替换与角色解析统一经 `internal/runtime/task.TaskRegistry` 执行。任务显示状态由 `internal/runtime/task` 统一推导。任务级拦截规则在 `component/intercept` 中调用 `db.AssetStore` 的 task 规则方法，Handler 在路径解析前执行 503 就绪检查。保留创建校验顺序与 201、删除的 ID 规范化/可选正文/409 屏障/提交后 cleanup_warning、分类 `category_id` 显式 null 与批量逐项结果、控制与意图的 400/404/409 顺序与回滚、覆盖度关闭 `{enabled:false,by_type:[]}`、资产 attach 的 scope/asset_ids 分支与 `scope` 显式 null、目标 `human` 来源与复活、约束不通知 planner、拦截规则的 `{"rules":[]}`/`{"deleted":bool}`/`{"ok":true}` 形状、LLM 链 400 与解析 500。全部旧 Server HTTP 方法、`legacyhttp` 任务字段及对应旧测试已删除；新 Handler/Component 测试使用 mock，Store 测试使用隔离 PostgreSQL，Server 运行时测试覆盖提交后发布、通知/复活顺序和删除/控制屏障。

任务执行控制、意图控制、工作消息、模型链替换与角色解析已退出 `internal/compat/tasks` 和 Server 业务回调。`internal/runtime/task` 以 `EngineControl`、`Scheduler` 等具名接口承接暂停编排、恢复准入、Worker 生命周期门禁、意图引擎控制、活动广播和实时 LLM 状态发布；`component/tasks` 负责动作/消息/配置校验、意图节点与状态转换、Worker 节点校验与消息编排、模型链提交/重开/切换事件及角色解析结果组装，直接使用 `db.TaskStore`、`db.ExplorationStore`、`db.LLMStore`、`db.AgentStore`。Server 仅保留引擎、调度锁、聊天/旁路、cron 等底层适配。模型配置可用性由任务组件通过已绑定的 `internal/runtime/llm.Runtime.ProfileAvailable` 直接检查，复用原 Provider 缓存和失效规则；`taskProfileResolver` 及独立的 ProfileResolver 注册表已删除，不再为可用性查询持有 Server。已删除 `server/task_control_core.go`、`server/tasks_llm.go`、`server/task_resolution.go`、`Manager.ReplaceTaskLLMProfiles`、`internal/compat/tasks`、`server/tasksRuntime` 及对应 mock；运行时/组件测试覆盖暂停补偿、准入结果、门禁顺序、LLM 状态发布、提交后重开和角色解析降级。保留暂停/恢复的回滚顺序、意图控制的 400/404/409 与通知时机、Worker 消息的生命周期门禁、模型链提交后的状态发布与并发协调，以及角色解析的降级顺序。

任务分类四条管理路由采用 `api/handler/taskcategory` → `component/taskcategory` → `db.TaskCategoryStore`，已删除旧 Server、Manager 和兼容层入口。组件负责 Unicode 长度与空白校验、冲突分类及 DTO；注册表的 `CommitCategoryChange` 与归类操作共用 `stateMu`，先提交数据库再发布已加载任务状态，失败不发布。保留 16 KiB 正文限制、大小写不敏感唯一性、排序、空数组及时间字段。验证位于对应 Handler、Component、`internal/runtime/task` 和 Store 测试。

任务模板四条管理路由采用 `api/handler/tasktemplate` → `component/tasktemplate` → `db.TaskTemplateStore`；无 Server 回调、额外运行状态或后台任务。组件负责校验及 DTO，Store 使用共享 Bun 连接和单语句 PATCH，仅修改显式列。保留 503 优先级、512 KiB 限制、大小写不敏感唯一性、文本 null 视为省略、分类／规则 null 清空、列表排序和字段格式。Handler／Component 使用 mock，`db/task_templates_test.go` 使用隔离 PostgreSQL 验证约束及原子更新。

`/api/task-archives` 及 `/api/tasks/{id}/archive`、`/api/tasks/archive/batch` 共 8 条归档管理路由已迁入 `api/router/tasks.go` → `api/handler/taskarchive` → `component/taskarchive`。`component.TaskArchives` 承接列表、详情、单条与批量入队、ID 校验、依赖排序和持久化记录到 `common/dto` 的转换，复用 `db.TaskArchiveStore`。`internal/taskid` 统一新旧任务入口的 ID 规范化与去重。批量归档通过 `internal/runtime/task.TaskRegistry` 读取共享注册表。注册表按精确 ID 查找任务，释放读锁后读取来源 ID 快照。组件先将依赖方入队，再将来源任务入队，未加载的任务仍交给 Store 判断能否归档。归档管理组件与后台处理器通过 `internal/runtime/task.LookupArchives` 共用当前应用的唤醒通道。单条入队成功、批量处理结束和后台作业成功后均发出非阻塞通知，重复通知合并。即使多个应用共享任务注册表，通知仍按应用隔离，绑定随应用生命周期释放。归档处理器通过 `internal/runtime/task.LookupArchiveWorker` 取得同一绑定的唤醒通道和执行资源。归档与删除共用屏障及退出等待，归档提交后按停止引擎、清除模型缓存、移除句柄的顺序清理。恢复使用应用上下文重新加载任务，保留暂停状态和截止时间。构造 Handler 和 Component 不启动后台工作。`server/cron` 仍在启动恢复成功后调度归档处理器，快照、文件暂存恢复流程及 Store 事务保持原有边界。保留 URL、状态码、空列表 `null`、批量部分失败、排序和唤醒时机，旧 HTTP 实现及 legacyhttp 字段已删除。Handler/Component 测试使用 mock。

Web 搜索测试由 settings Handler／Component 和 `builder/websearch` 负责，已删除 Server 实现。保留表单覆盖与已保存密钥回退、空请求体、空代理直连、失败 HTTP 200、普通后端 30 秒及 DeepSeek 120 秒超时；探测不保存设置或刷新状态。测试使用 fake、本地 HTTP 服务及隔离 PostgreSQL。

`/api/agents` 管理接口及配套 `/api/triggers/{id}` 编辑、删除接口已纵向拆分，共 19 条路由。`api/router/agents.go` 注册路由，`api/handler/agents/` 负责协议，`component/agentconfigs/` 负责 Agent 校验、提示词校验和预览、配置更新、触发器规则及结果组装；组件接口统一为 `component.AgentConfigs`，公开类型位于 `common/dto/agents.go`。已迁移的可见性接口继续使用原 `visibility` 组件。Agent 记录与持久化实现从 `db/config.go` 分离到 `db/agents.go`，由 `db.AgentStore` 和私有实现管理；旧 `DB` 方法仅转发同一实现。此轮保留既有 SQL、提示词版本事务、模型绑定锁顺序及 schema，不变更存储格式。配置更新保持逐项提交和失败时不刷新运行缓存的语义；创建后的提示词初始化、删除后的绑定及触发器清理仍为尽力执行。配置全部写入后，组件通过共享模型运行实例刷新任务 Agent 并按需重建默认 ChatAgent。指定模型绑定时先失效 Profile 缓存。旧 Agent HTTP 实现、触发器 HTTP 文件及无引用 DTO 已删除。Handler/Component 单测无需数据库；路由和 Store 集成测试使用 `common/tests` 隔离 PostgreSQL，覆盖 HTTP 契约、部分提交和事务回滚。

Token 三条只读路由由 `api/handler/tokens` → `component/tokens` → `db.TokenStore` 处理，旧 Server 绑定和重复查询已删除。Store 使用共享 Bun 连接并支持取消；组件负责默认值及 live + archive 汇总，工具统计统一在 `component/statistics`，漏洞汇总归 `component/exploration`。保留 daily 30 天／usage 365 天默认值、UTC 分桶与滚动窗口、仅累计 result、空数组、会话 profile null 和数据库时间字符串。Handler／Component 使用 mock，Store 测试验证聚合、边界与取消。

PostgreSQL 统一保留在根目录 `db/`，与 `builder/` 同属基础设施层。`db.DB` 的 Bun 执行器和兼容 SQL 入口共用 pgx 连接池，事务沿用当前执行器；schema／seed 位于 `db/schema.go`。分类 Store 已统一为接口、私有实现及 Bun 查询／事务，不另建连接或事务。

启动配置统一由 `cmd/artex` 调用 `config.LoadConfig(config.Options)` 加载一次。`config` 仅导出这一个函数及必要值类型，解析文件／环境变量／显式命令行覆盖、默认值和绝对路径，返回静态快照；不创建目录、连接数据库或启动后台工作。`db.InitDB(cfg)`、`app.NewManager(cfg)`、`server.New(ctx, mgr, cfg)` 接收同一快照并保存所需字段。`Server.RuntimeConfig()` 按值返回已发布的 RuntimeID、技能目录、配置文件路径和旁路输出上限，排除数据库凭据。读取副本不会重新绑定资源或读取环境和文件。保留原数据库优先级、缺失数据库配置报错、文件读取失败时的环境回退及命令行显式空值语义；目录创建和资源生命周期由入口负责。迁移期 `RuntimeID` 仍作为应用绑定标识，由原资源所有者生成，不属于文件配置。

运行期间更新的数据库设置继续归 `component/settings` 和共享运行状态管理，不进入启动配置。`SkillGitSource` 值类型迁至 `common/dto`，`builder/file/skills.SourceConfig` 只保存启动时选定的配置文件路径，按原调用时机重新读取 `skill_git_source`；同步、校验及状态发布继续由原组件／运行模块负责。删除 config 中的独立路径、数据库和 Skill Git 读取函数；删除数据库中隐式读取配置的 `DSN()`，原依赖该入口的测试改用隔离 PostgreSQL，避免读取业务配置。

数据库生命周期由 `cmd/artex` 管理：`InitDB(cfg)` → `MigrateDB` → 业务恢复，迁移成功后才发布 `GetDB`，失败清理并允许重试；退出先等待资源使用者，再 `CloseDB`。Manager 和 Store 借用共享连接，不关闭它；普通组件内部创建 Store，不隐式连接或触发恢复，数据库兼容绑定已删除。未初始化时保留原不可用／只读空结果语义。跨层测试使用 `common/tests.InitSharedTestDB` 在隔离 PostgreSQL 上显式初始化，禁止并行替换共享池；Store 使用独立连接，组件使用 mock/fake。启动测试覆盖发布、重试、关闭所有权和恢复只执行一次。

应用启动按执行方式拆分：`server/startup` 承接复测的重启恢复、默认提示词与 Python 配置播种，以及归档恢复步骤的顺序和失败门禁；归档文件打包、解包、暂存日志、回滚、提交及中断恢复已迁至 `builder/file/taskarchive`；Server 暂保留跨数据库、证据、流量与文件的业务编排。`server/cron.Manager` 管理应用级后台任务，按名称防止重复启动，统一取消并等待退出；技能同步、调度与通知轮询、旁路快照、归档、MCP 发现、证据清理和日志持久化接入同一生命周期。具体后台任务的启动、频率和取消／等待入口统一位于 `server/cron`：调度、通知、归档、快照、技能轮询、证据清理、MCP 发现、日志持久化、代理监听及更新维护各有命名入口。通知的单次投递已迁至 `component/notify`，通过 `db.NotificationDeliveryStore` 复用原有领取和状态转换查询；`internal/notifyruntime` 持有按应用身份共享的渠道限流桶及锁，组件构造只获取已发布状态，退出时随资源绑定释放。`cron.StartNotifier` 构造投递组件并串行调用 `DeliverPending`。触发器业务已迁入 `component/trigger`：条件评估（定时／finding／目标／超时／工具调用／任务创建）、水位推进、合并规则和消息组装由该组件承担；建会话、写用户轮次和同步跑完单轮统一调用 `component.Conversation.RunNew`，不在此组件重复会话持久化。cron 只按既有五秒节奏调用 `Init` / `Tick`，Server 的 `tick` 包装保留并发协调。每个 agent 的待运行队列、运行计数、行为快照及保护锁统一由 `internal/runtime/trigger.State` 持有，`Submit` 在锁外读取行为快照、锁内入队并按并发上限启动；运行通过应用 `lifecycle.Group` 准入，完成释放槽位并继续泵送，panic 只终止当次运行而不阻塞队列，退出等待沿用同一生命周期组。`StartTriggeredRun`、`Scheduler` 及 Server 上的队列字段已删除。`cron.Manager.Submit` 跟踪每次临时后台操作，按需并发协调由 cron 跟踪，模型健康状态写入由模型运行时自身的工作组跟踪；关闭时拒绝新提交并等待已接收操作完成。技能组件提供单次 `Poll` 和 `Stop`，轮询退出会取消并等待已准入的 Git 同步。代理监听先停止并等待，录制存储随后由资源所有者关闭。日志和更新运行模块继续唯一持有各自队列、状态和工作句柄，cron 接管其启动和停止；聊天、单任务执行及请求内协程继续跟随相应业务运行生命周期。`cmd/artex` 创建并持有 `server.Lifetime`，Manager 借用同一份业务工作组和 cron 管理器。入口在启动失败或 HTTP 退出时先停止独立的更新维护，再取消应用上下文并调用 `Lifetime.Shutdown`，最后关闭共享数据库。Shutdown 在锁内封闭绑定注册，在锁外取消业务工作、停止并等待 cron、等待业务工作退出，然后依次关闭模型运行时、刷盘旁路快照、解除 Server 绑定、关闭流量存储并解除启动绑定。任务注册表由独立运行模块管理；业务编排和任务级执行句柄继续逐步收敛至组件及其运行模块，不由 cron 承担。

任务删除时的工作目录与 transcript 暂存、提交和回滚已迁至 `builder/file/task`；`component/tasks.NewDeletion` 维持文件暂存、流量准备、数据库提交、最终清理及失败逆序恢复的既有顺序。文件边界测试随实现迁移，跨数据库与流量回滚测试继续留在 Server。重复的资产 Store、MCP 连接／启动和证据预览转发已清除；通知和 MCP 后台入口复用同一配置身份。

内存任务注册表已迁入 `internal/runtime/task.Registry`，统一拥有任务索引、当前选中任务、注册表读写锁、状态提交顺序锁和企业关联变更顺序锁。生产 `NewManager` 借用 `taskruntime.Get()` 的进程级实例；重复获取不清空任务或改变选中项，测试使用独立 Registry，不替换共享实例。旧 `Task` 暂通过提供任务 ID 和企业关联字段同步更新的窄 `Handle` 接口登记，`server/task_registry.go` 仅承接类型与锁内字段更新适配；运行模块不导入 server、Component、Store 或 HTTP。读写回调封装注册表的临界区，保留数据库提交后发布内存状态、批量分类更新、企业解绑、删除后的来源清理和选中项回退语义。应用绑定注册与关闭共用 `Lifetime.mu`，设置状态由设置运行模块独立保护。Task 内部业务字段与锁、通知通道，以及 Engine 的执行句柄和取消机制仍在原模块，后续单独拆分。

任务持久化由 `db.TaskStore`／私有实现承接，查询、创建、状态更新、模型链和删除使用共享 Bun 连接与 `RunInTx`，保留批量加载、事务及锁顺序。Manager 的准入、暂停、入队 SQL 已归 Store，业务校验及提交后内存同步仍待迁出 Manager。

任务创建的来源关联、企业关联、模型链和拦截规则插入函数统一位于 `db/tasks.go`，级联删除位于 `db/task_delete.go`。TaskStore 负责事务编排，内部函数接收当前事务执行器，保留锁顺序、企业资产触发器执行顺序和删除准备回调的位置。`db/task_scope.go` 集中定义 `TaskScope` 模型、`TaskScopeStore` 接口与私有 `taskScopeStoreImpl`，通过 `NewTaskScopeStore` / `NewTaskScopeStoreWithDB` 借用连接，负责范围记录的幂等插入、列表、直接来源列表和按任务删除；任务创建时的企业范围批量插入也由该实现承接。AssetStore 原有范围入口、输入归一化及事务适配集中于 `db/asset_scope.go`，范围读写转交此 Store；覆盖度及未测资产查询位于 `db/task_coverage.go`，覆盖图数据组装位于 `db/task_coverage_graph.go`，直接来源上下文查询继续保留在 `db/task_assets_context.go`。此轮仅按文件职责拆分，范围输入处理仍由 AssetStore 承接，尚未迁入业务组件。内部查询兼容 Bun 事务及旧资产写入使用的 `*sql.Tx`，不另开事务。任务创建辅助函数、范围 Store 的读写和级联资产删除使用 Bun 查询构造器，保留集合操作及事务锁语义；表锁和其他尚未迁移的资产查询仍保留原生 SQL。

资产持久化统一为 `db.AssetStore` 和 `db/assets.go` 中的私有实现，构造及 `DB.Assets()` 借用已有连接。调用方使用接口；资产／范围写入继续共用当前事务，现有 SQL、锁顺序、schema 和公开方法保持兼容。

`/api/exploration` 的 10 个核心只读接口已纵向拆分：`frontier`、`intents`、`graph`、`nodes`、`activity`、`activity/history`、`activity/stream`、`activity/{seq}`、`tokens`、`main-sessions`。路由位于 `api/router/exploration.go`，协议处理位于 `api/handler/exploration/`，业务查询、关联任务历史过滤和 DTO 组装位于 `component/exploration/`，公开接口统一为 `component.Exploration`，纯值类型位于 `common/dto/exploration.go`。`db.ExplorationStore` 统一查询、图写入与会话存储接口，私有 `explorationStore` 是唯一实现；`DB.Exploration` 和 `NewExplorationStoreWithDB` 均借用共享连接池，不改变 SQL、schema 或持久化格式。`DirectSources()` 每次从数据库解析来源关系，只返回 `[]TaskSource`；需要读取来源数据时，使用其 `ExplorationID` 调用 `ForExploration` 获取同池句柄。不再保留来源信息与 Store 的组合结构、单独的查询接口或会话包装。`component/exploration` 通过 `internal/runtime/task.TaskRegistry` 直接读取已绑定的任务注册表。空 ID 和 `active` 解析为当前任务，其他 ID 精确匹配。每次查询只选取一次任务句柄，释放注册表读锁后读取包含来源任务 ID 副本的快照。`internal/explorationruntime.Broadcaster` 持有每个任务的订阅通道和配套锁。应用通过 `explorationruntime.Bind` 一次发布应用 context、同一广播器和模型可用性；组件只借用 `Runtime`，通过 `Stream` 接口订阅并广播已提交的活动，停止状态读取同一份 context。`Server.explorationRuntime`、`TaskWork` 与订阅／停止回调均已删除。SSE 保持先订阅后补读、重连游标优先和事件去重。`findings` 的列表、分组、资产树、统计、详情、血缘、编辑删除、导出、复测历史及流量证据接口也已归入同一 `exploration` 包。`component.ExplorationFindings` 定义记录管理契约，`db.FindingStore` 复用原有数据库原子操作；PATCH 仍按原字段顺序校验和提交。ZIP 构建和正文预览统一由 `builder/file/finding.Store` 承担；`internal/explorationruntime` 管理可寻址下载句柄、请求取消和临时目录清理，保留 Range 下载。`server` 中对应 HTTP 实现、ZIP 实现及无引用 DTO 转换已移除。深化探测（`POST /api/exploration/findings/{id}/deepen`）和启动复测（`POST .../retests`）已迁入同一 Handler → Component 路径：校验、审计内容、admission 失败回滚与复测配置检查位于 `component/exploration`，`component.ExplorationFindingActions` 定义入口；`db.FindingRetestStore` 承接查找记录、Agent/工具配置和原子复测创建。任务图写入与执行门由组件通过 `TaskRegistry.ExplorationID` / `BeginOperation` / `Admit` / `Touch` 和 `db.ExplorationStore` 完成，准入失败仍先丢弃已提交意图；组件只向已绑定的 `Stream` 广播事务提交的同一审计行；应用停止与模型可用性分别读取运行绑定的 context 和 `ChatAvailability`；复测会话交由 `component/conversation.StartTurn` 启动。`internal/compat/exploration` 及对应回调已删除。新建主会话接口 `POST /api/exploration/main-session/new` 也已归入同一 Handler → Component 路径，通过统一 Store 创建会话；删除中状态由 `TaskReader.IsDeleting` 读取，保留响应和时间格式。

`findings`、`finding_retests`、`finding_traffic_bindings` 分别由同名表文件中的 `FindingStore`、`FindingRetestStore`、`FindingTrafficBindingStore` 接口和私有实现承接；记录类型、查询、事务辅助函数及对应测试按表归并。组件分别调用各表 Store，旧 `DB` 方法仅转发至唯一实现。Server 的工具目录升级查询已移入 `ToolStore`，复测 Agent 的一次性初始化事务移入 `AgentStore`，保留用户修改、并发锁、迁移标记和失败重试语义。

根目录 `evidence/` 已拆除。正文哈希、校验、持久写入、复制、安装、文件清理及报告文件打包统一由 `builder/file/finding.Store` 承担；`builder/store/traffic` 继续承接既有 SQLite／文件混合存储适配。`component/exploration` 统一证据记录、绑定、导出冻结及归档恢复编排，公开共享接口为 `component.FindingEvidence`，跨组件使用 `common/dto` 值类型；PostgreSQL 元数据、事务、约束及 advisory lock 仍由 `db.EvidenceStore` 管理。Agent 和归档直接使用证据组件，启动时为 Agent 与证据清理任务提供同一个实例。证据输入、结果、引用、快照和绑定复用 `common/dto` 值类型，`db` 保留类型别名及持久化相关的文本规范化逻辑。证据清理任务已从 `internal/evidenceruntime` 迁入 `server/cron/evidence.go`，由 `cron.Manager.StartEvidenceGC` 启动去重，关闭时取消并等待后再释放共享资源；构造组件不启动 GC。证据数据目录、哈希、归档格式、锁顺序、提交顺序和 24 小时清理宽限期保持兼容。


ARTEX 的后端采用 `api → component → builder` 三层结构：API 层处理请求和响应，Component 层承载业务规则，Builder 层封装数据库及外部依赖。各层构造函数内部创建下一层对象，不通过公开构造参数注入 Store 或客户端。进程启动、共享资源初始化和关闭由 `cmd/artex` 负责，共享资源由所属包以单例管理。

本次重构的目标是让业务功能可以独立修改和测试，减少对整个 `Server`、`Manager` 和真实数据库的依赖。保持现有 HTTP 契约、数据格式和运行行为，按业务功能逐步迁移。继续使用单进程部署、`net/http`、PostgreSQL 和现有 SQLite 存储；微服务拆分、HTTP 框架替换、ORM 替换及业务能力扩展均不在本次范围内。

## 1 分层设计原则

### 1.1 三层职责

ARTEX 的请求处理依赖方向统一为 `handler → component → builder`。Handler 处理传输协议，Component 处理业务规则，Builder 实现数据库、Git、RPC 等基础设施；Component 不依赖 Handler，Builder 不反向依赖上层。

以 ARTEX 任务分类功能的目标结构为例：

| 目标位置 | 职责 | 依赖边界 |
| --- | --- | --- |
| `api/handler/taskcategory/` | 解析分类请求，调用组件，转换 HTTP 响应 | 只依赖分类组件接口 |
| `component/interface.go` | 声明分类业务接口 | 只引用业务契约 |
| `component/taskcategory/` | 实现分类名称规则，协调存储与状态更新 | 依赖 Store 和必要的协作接口 |
| `db/task_category.go` | 定义分类 Store，执行 SQL | 隐藏连接、事务和记录扫描 |
| `cmd/artex/` | 初始化共享资源，启动 HTTP 服务并在退出时关闭资源 | 不负责逐个连接业务组件和 Store |

### 1.2 分层测试

分类 Handler 测试注入 mock Component，通过 `httptest` 检查请求体超限、参数错误和响应结构；Component 测试注入 mock Store，检查名称规范化、长度限制和冲突处理；Store 测试单独验证数据库唯一约束及批量归类的原子性。

普通单测使用进程内 mock、fake 或本地测试服务。真实 PostgreSQL 测试作为独立集成测试任务运行，验证 SQL、事务、约束和锁语义。HTTP 参数测试无需启动完整业务系统。任务相关数据库测试统一使用 testcontainers 启动独立 PostgreSQL，包内外测试共用 `common/tests/testcontainer` 的容器启动逻辑，不读取应用数据库配置；并发测试的额外连接也使用该容器的 DSN。`-short` 跳过容器测试，容器启动失败则报错。旧测试的共享数据库锁仅在调用 `testDSN` 时获取。

### 1.3 内部构造与类型边界

ARTEX 新代码统一采用以下约束：

- Handler 在构造函数中创建 Component，Component 内部创建 Store 或客户端；公开构造函数不接收下层服务对象。
- Component 的公开接口返回组件 DTO 或稳定业务类型，HTTP 层不接收数据库记录结构。
- 按业务建立子包，避免将现在的大 `server` 包整体变成大 `component` 包。
- 普通对象按需新建；数据库连接池、任务注册表及配套锁、模型限流和健康状态采用单例。

## 2 重构背景与初始问题

以下规模为重构开始时的统计，包含注释和空行，仅用于说明原始耦合；迁移现状以文首和第 6 节为准。

| 模块 | 初始规模 | 职责与耦合 |
| --- | --- | --- |
| `server` | 56 个文件，约 2.5 万行 | HTTP、业务处理、运行状态、资源管理和依赖组装集中在同一包 |
| `db` | 49 个文件，约 2 万行 | 连接、schema、SQL、业务规则和大量业务类型集中在同一包 |
| `agent` | 28 个文件，约 7400 行 | 执行模块直接引用数据库等具体依赖 |
| `traffic` | 3 个文件，约 2500 行 | 代理、SQLite、正文存储和归档共享包边界 |
| `component/skillsync` | Git 用例与快照校验，内部构造客户端 | 运行状态及同步生命周期已由 `internal/skillsyncruntime` 管理 |

### 2.1 Server 承担多个层次的职责

`server/server.go` 原先同时包含路由、处理函数、依赖初始化及多类运行状态；HTTP 已迁至 API 层。`Server` 持有 `Manager`、`Engine`、配置和会话状态等对象。初始化一个 HTTP 测试往往同时引入数据库及其他服务。

[`server/manager.go`](server/manager.go) 的 `Manager` 同时持有 PostgreSQL、资产 Store、流量服务和任务注册表。`Task` 同时包含 JSON 字段、数据库 Store、锁和通知通道，导致 API 数据与运行对象共用一个类型。

### 2.2 业务规则跨层分散

分类曾在 Server 和数据库包中混合协议、校验及 SQL；该模块现已按职责拆分，后续模块应沿用这一边界。

`db` 还引用 `notify` 和 `sidequestion` 中的类型。将这些包直接搬到不同层会产生反向依赖；需要先抽出稳定契约，再移动实现。

### 2.3 测试边界依赖完整系统

部分 server 测试需要真实 PostgreSQL，数据库不可用时直接跳过。`db`、`agent`、`server` 的测试入口还尝试使用共享 advisory lock，缓解共享数据库的清理冲突。这说明当前测试隔离主要依靠执行环境，尚未充分依靠组件边界。[数据库测试入口](db/testmain_test.go)、[接口集成测试](server/core_test.go)

### 2.4 接续工作区已有改动

当前工作区已出现 [`builder/gitclient`](builder/gitclient/interface.go)、[`component.SkillSync`](component/interface.go)、[`skillsync.New`](component/skillsync/service.go)、[`common/dto/skill_sync.go`](common/dto/skill_sync.go)、[`.mockery.yaml`](.mockery.yaml) 和根目录 `_mocks`。这些是重构起点，不代表所有模块已完成分层。跨层传递的数据结构统一放在 `common/dto`；生成代码继续放在 `_mocks`。

## 3 目标目录

以下是逐步迁移完成后的职责布局。目录按功能迁入时建立，不预先创建空包。根目录 `db` 作为数据库基础设施包长期保留；`server` 在过渡期保留，最终移除其兼容职责。

```text
cmd/artex/                    程序入口、参数、退出码、共享资源初始化与关闭
internal/
  compat/                     迁移期适配器，迁移完成后删除
  taskruntime/                任务注册表和配套锁的单例管理
  updateruntime/              更新互斥、进度订阅、后台任务与重启信号
  testutil/                   测试专用构造器和隔离设施
api/
  router/                     注册路由和中间件
  middleware/                 认证、请求标识等 HTTP 关注点
  httpbase/                   JSON 编解码、错误到 HTTP 的映射
  handler/
    taskcategory/             分类 API
    task/                     任务管理 API
    settings/                 设置 API
    update/                   版本检查、更新、回滚与进度流 API
    skill/                    技能管理 API
    notification/             通知 API
    ...                       其他业务 API
  webui/                      静态资源及 embedui 构建变体
component/
  interface.go                统一定义组件公开接口
  taskcategory/               分类业务用例
  task/                       任务管理用例
  settings/                   配置读取和变更规则
  skill/                      技能管理与快照业务
  skillsync/                  已有技能同步组件实现
  release/                    版本查询与进程级共享缓存
  update/                     更新校验与安装、回滚编排
  notification/              通知策略和投递用例
  auth/                      认证业务
  report/                    报告组织和生成用例
  ...                        其他业务组件
db/                           PostgreSQL Store、记录结构、连接和 schema
builder/
  file/                       按业务封装文件存储
    finding/                  证据正文、预览和报告导出的统一 Store 接口
    workspace/                工作目录文件访问
  store/
    traffic/                  SQLite 流量索引及配套文件适配
  gitclient/                  已有 Git 客户端
  llmclient/                  外部模型协议适配
  mcpclient/                  MCP 客户端、HTTP/SSE 传输及 ScopeSentry 协议适配
  notifyclient/               通知渠道传输
  configstore/                配置文件持久化
  updateclient/               发布元数据查询与 selfupdate 安装协议适配
config/                       保留启动配置结构及解析
common/
  dto/                        跨层传递的请求、状态和结果结构
  errors/                     跨层可识别的错误类别，按需建立
_mocks/                       沿用现有 mockery 生成目录
agent/                        保留现有执行模块，逐步收窄依赖
guard/                        工具调用钩子适配，通过组件接口执行拦截检查
web/                          Next.js 前端，本轮保持目录布局
tests/
  integration/                跨模块集成测试
scripts/                      分层检查及测试入口
```

`builder` 在这里表示基础设施实现层，不是 Builder 设计模式；根目录 `db` 同属这一层。`common/dto` 保存跨层传递的请求、状态和结果结构。`common` 只接受确实跨层共享、无运行副作用的定义；日志、工具函数和业务实现不能因为难以归类而放入其中。

根 `component` 包只放接口，统一定义在 `interface.go`，不导入 `component/skillsync` 等实现子包。实现子包可以导入根接口包，构造函数返回对应接口，由上层构造函数直接调用；业务实现始终保留子包边界。

## 4 依赖规则

```mermaid
flowchart TD
    CMD[cmd/artex] --> API[api/router 与 handler]
    CMD --> BUILD[builder 与 db 基础设施]
    CMD --> RUN[internal/runtime/task 与现有运行模块]
    API --> COMP[component 业务组件]
    COMP --> BUILD
    RUN --> BUILD
    API --> COMMON[common/dto 与 config 及公共错误]
    COMP --> COMMON
    BUILD --> COMMON
    RUN --> COMMON
```

图中实线表示 Go 包的 `import` 依赖，不是每次请求的执行顺序。`cmd/artex → builder/db` 用于启动时初始化连接池等共享资源；请求沿 `Handler → Component → Store` 处理。Router 内部创建 Handler，Handler 内部创建 Component，Component 内部创建 Store，Store 从 `db` 包获取同一连接池。业务组件通过运行模块的单例入口访问必要状态，不接收整个 `Engine` 或 `Manager`，运行模块不引用 HTTP 类型。

| 包 | 允许的依赖 | 禁止的依赖和行为 |
| --- | --- | --- |
| `api/handler` | 组件接口、公共契约、HTTP 辅助代码 | 直接使用 Store、执行 SQL、启动后台循环 |
| `api/router` | Handler、中间件、静态资源 | 构造数据库客户端、编写业务规则 |
| `component` | Builder 构造函数与接口、公共契约、运行模块的单例入口或具体实现 | 依赖 API、HTTP 类型或可任意获取所有服务的全局容器 |
| `builder`、`db` | 标准库、外部 SDK、公共契约及必要的底层实现 | 引用 Component、API 或运行管理模块 |
| `common`、`config` | 标准库及少量必要的基础依赖 | 引用上层业务实现；公共类型和契约不能打开连接或启动 goroutine |
| `cmd/artex` | 共享资源初始化入口、Router、HTTP 服务及生命周期入口 | 承载业务规则、逐层传递 Store 和客户端 |
| `_mocks`、`internal/testutil` | 测试所需接口与辅助设施 | 被生产代码导入 |

同层组件协作必须显式声明，避免双向引用。一个用例确实跨越多个业务域时，由拥有该用例的组件协调相关组件或运行模块；不能新增一个包含所有依赖的 `Manager` 替代品。

`component` 导入 Builder 的接口和构造函数是本方案允许的普通三层依赖。单例按资源职责分别管理，不建立任意字符串查找服务的全局容器。运行模块不得反向导入调用它的组件；共享值类型放到 `common/dto`，以免形成循环。

### 4.1 共享资源的单例边界

| 资源 | 单例范围 | 获取与生命周期 |
| --- | --- | --- |
| PostgreSQL 连接池 | 进程级 | 启动时 `InitDB`，Store 内部 `GetDB`，停服后统一 `CloseDB` |
| 任务注册表及配套锁 | 进程级 | 同一个单例同时拥有状态和锁；组件不能复制注册表或另建保护锁 |
| 模型限流与健康状态 | 进程级管理器，内部按配置 ID 隔离 | 同配置共用状态；不同配置不混用配额或健康记录 |
| 版本查询缓存 | 进程级 | 组件构造入口返回同一实例；检查和更新共用缓存 |
| 普通 Handler 和无状态组件 | 无须单例 | 构造函数内部按需新建下层对象 |

数据库先完成连接、schema 和 seed，再发布共享实例。重复初始化同一配置应复用实例；不同配置应报错，不静默更换运行中的连接。初始化失败应允许后续重试，不能用会记住首次失败的 `sync.Once` 永久封死重试。`GetDB` 不创建连接池；Store 和业务组件不关闭共享池。应用停止接收请求并等待使用者退出后，由初始化入口统一关闭。

模型配置变更时按配置 ID 更新或失效相关客户端和限流配置；健康记录按既有策略保留或清理，不能因为重新构造 Handler 就重置。任务注册表和锁作为一个整体初始化，保持数据库提交与内存状态发布的现有顺序。

单例限于单个进程。多个 ARTEX 进程仍各自拥有实例，不把进程内锁当成跨进程协调机制。测试使用独立实例或串行管理专用初始化生命周期，不能并行替换生产单例。

## 5 各层实现约定

### 5.1 API 层

Handler 负责请求大小限制、JSON 和路径参数解析、获取认证身份、调用组件，以及输出兼容现有契约的响应。业务权限由 Component 校验；中间件负责认证身份的建立。

例如，JSON 格式错误、请求体超限属于 API 层；“分类名称规范化后不能为空”“名称最多 80 个字符”“名称不能重复”属于分类业务。数据库仍通过唯一约束防止并发重复。

现有接口路径、方法、状态码、JSON 字段、空数组与 `null` 的区别、时间单位和流式响应约定都作为迁移契约。分层期间不统一改写现有响应 envelope。

### 5.2 Component 层

每个组件围绕业务能力提供接口，在构造函数内部调用下层构造函数。公开参数仅用于必要配置和值，不接收 Store、客户端、工厂函数等依赖对象。数据库连接、加载历史状态等 I/O 使用明确的初始化阶段，普通构造函数不重复连接数据库或启动后台循环。

以分类功能为例，根 `component` 包声明分类接口，`component/taskcategory` 实现分类查询、创建、改名、删除和归类规则；`api/handler/taskcategory` 只持有它需要的组件接口。接口按业务职责划分，调用方只使用部分方法时可以直接复用已有接口。涉及独立实现、权限隔离或不同生命周期时再考虑拆分。

组件可组合底层操作，但不接收 `*sql.DB`、`*sql.Tx` 或完整 `*db.DB`。返回业务结果和可识别的错误，不能返回 SQL 错误字符串或 HTTP 状态码。

### 5.3 Builder 层

`db` 按业务提供 `TaskCategoryStore`、`SettingsStore` 等接口；各 Store 的构造函数内部通过 `GetDB()` 获取已初始化的共享连接池。第一阶段允许这些 Store 位于同一 Go 包的不同文件，避免在表关系尚未理清时过度拆包。

Store 负责 SQL、记录扫描、约束和持久化错误转换。基础设施错误以包装错误保留原因为日志提供信息；上层使用 `errors.Is` 或类型判断识别不存在、冲突、不可用等语义。

Git、HTTP、邮件、文件等适配器遵循相同原则。已有 `gitclient.Client` 接口可以延续；技能同步的历史 `NewWithGitClient` 已收敛为包内私有测试入口，生产构造内部创建客户端，新模块不增加同类注入入口。文件或 SQLite 测试可使用真实临时目录；外部网络使用本地测试服务。

### 5.4 类型与接口归属

| 类型 | 归属 | 约束 |
| --- | --- | --- |
| HTTP 请求和响应 DTO | 对应 Handler 包 | 保持现有 JSON 契约 |
| Component 公开入参和结果 | `common/dto`，按业务拆文件 | 不包含 SQL、HTTP、锁、通道或客户端；实现内部类型留在实现包 |
| 跨层标识和值对象 | `common/dto` | 仅提取实际需要共享的稳定类型 |
| 数据库记录 | `db` | 不直接成为 Component 的公开返回类型 |
| 运行状态、锁和取消函数 | 对应运行模块 | 不作为 API DTO 序列化 |
| Store 和客户端接口 | 对应 Builder 包 | 不接收上层 Component 类型 |

组件将业务输入转换为 Store 参数，将记录转换为业务结果；Handler 根据需要转换为响应 DTO。字段和语义完全一致的纯值类型可以复用，不为每层强制建立重复结构。`db` 对 `notify`、`sidequestion` 类型的依赖，应先通过稳定值对象或 Store 专属记录解开。

## 6 拆分 Server 和 Manager

不能只把 `Server` 改名为 `Service`，或把 `Manager` 整体移动到 `component`。按状态的唯一所有者拆分，业务迁移完成后再移走兼容入口。

路由和 API／前端分流已统一到 `api/router`，CORS／鉴权归 `api/middleware`，静态资源归 `api/webui`。Router 内部创建 Handler，旧 `NewLegacy` 和 `internal/compat/legacyhttp` 已删除。`cmd/artex` 在启动 Server 前加载并校验 32 字节 JWT 密钥。运行资源发布成功后，入口将运行配置副本、绝对数据目录、版本号和密钥交给 `router.New`。构造失败时入口记录错误，按原顺序释放资源并返回退出码 1。健康检查与更新接口共用版本号，默认 `dev` 与 Release 的 `main.version` 链接参数保持不变。

`Server.Handler` 和 Server 中的 JWT 密钥字段已删除。普通和 `embedui` 构建下，`go list -deps ./server/...` 的生产依赖中均不应出现仓库的 `api` 包。跨层测试在 `server/router_fixture_test.go` 中独立构造 Router 并持有测试密钥。

认证四条路由由 `api/handler/auth` → `component/auth` → `db.AuthStore` 处理；JWT 和密钥文件归 `builder/jwt`，请求鉴权归 middleware。密钥启动时加载一次，按值传递。保留初始化检查先于解码、`ON CONFLICT DO NOTHING` 防并发初始化、读取失败 503、token 来源优先级和有效期；旧 Server 实现已删除。

旁问整组 HTTP 处理已提取到 `api/handler/siderequest`，Router 内部创建 Handler 并逐条注册路由。Handler 使用 `siderequest.New(cfg *config.Config)`，内部调用 `component/siderequest.New(cfg)`；两层构造函数均只接收配置，不注入 Component、context 或工厂。Handler 通过 `component.SideRequest` 调用用例，只负责路径与查询参数、32 KiB 请求体限制、JSON 和 SSE；共享纯值类型位于 `common/dto`，原 `sidequestion` 类型使用别名保持调用及存储格式兼容。

旁路请求的准备、提交、查询、清除、取消、模型校验和回答执行均由 `component/siderequest` 承接，`server/side_questions.go` 与 `internal/compat/siderequest` 已删除。`db.SideRequestStore` 补齐回答更新、摘要读取与保存、历史游标分页及重启中断恢复；摘要纯值类型归 `common/dto`，保留原 JSON 格式。组件直接借用 `internal/runtime/llm` 的配置和 Provider，先检查持久化配置，再检查缓存身份；全局具体 Provider 及其配置由该运行模块原子发布，旁路不经过故障转移池。

`internal/runtime/siderequest` 唯一持有运行登记、取消、命令锁、快照缓存及锁，并按 `Config.RuntimeID` 发布应用状态和 SSE 生命周期。普通构造只查找已发布资源。应用启动显式创建并绑定状态、安装快照发布器、调用 `SideRequestMaintenance.Recover`，然后由既有 cron 启动 250 ms 刷新；恢复失败保持告警语义。退出先取消并等待用户与后台循环，最后刷新一次快照，再释放绑定和共享资源。任务归档关闭准入后调用组件 `DrainTask`，等待最终回答／用量写入和子协程退出，再刷新并检查待保存快照；Worker 取消直接调用运行模块。旁路测试按层验收：Handler 使用 mock Component；组件使用 mock Store 验证失败重试、超时、取消、摘要持久化、恢复调用与归档等待；运行模块和 cron 单测验证上下文、取消、完成信号与退出刷新；PostgreSQL 集成测试仅在 `db` 层经 Store 验证查询、约束、清除竞态及恢复。删除 `server/side_questions_test.go`，不再通过完整 Server、真实组件和数据库串联验证旁路业务。

旁路快照读取直接使用同一 `State.LatestSnapshot`，不再回调 Server。快照发布按父级键和 RunID／Version 去重，刷新在原命令锁内取走待写批次，写成功或父级已删除时仅清除同版本缓存；写失败时保留重试，期间发布的新版本不被覆盖。去重记录在落盘后继续保留，归档前仍检查未落盘快照。组件测试覆盖内存优先、持久化回退、请求 context 和重复构造；运行模块测试覆盖版本顺序、父级隔离、刷新期间的新发布及并发重试。

会话聊天的 10 条 `/api/conversations` 路由已迁入 `api/handler/conversation`，Router 内部构造 Handler，Handler 内部构造 `component/conversation`。组件负责会话校验、批量删除编排、消息分页结果和发送前持久化，通过 `db.ConversationStore` 复用已有事务及查询，不变更 schema。公开类型位于 `common/dto`；原 HTTP 绑定及旧测试转发方法已删除，相关测试直接调用新 Handler。

会话单条和批量删除的旁路取消已移除 `internal/compat/conversation.CancelSide` 及 Server 回调。`component/conversation` 直接从旁路运行模块借用同一份 `internal/runtime/siderequest.State`，按会话 ID 取消关联请求；保留先取消会话、再取消旁路、最后删除记录的顺序，不等待旁路执行退出，存储失败不撤销已发出的取消。旁路状态不可用时取消为空操作，重复构造不创建或重置状态。组件测试覆盖取消顺序、会话／任务隔离、批量去重、存储失败及状态复用。

独立会话的忙碌标记、取消句柄及配套锁已统一由 `internal/runtime/conversation.State` 持有，HTTP 发送、后台会话和触发队列共用同一实例。组件直接完成运行状态查询、发送准入及停止／删除时的取消，`internal/compat/conversation` 的 `Running`、`Acquire`、`Cancel` 回调及 `Server.cancelConversation` 已删除。取消句柄仍在后台启动前登记，停止只发出取消信号，运行清理完成后才释放忙碌标记；生命周期拒绝启动时同步清理。状态按应用身份绑定，组件重复构造不重置状态，释放绑定不清空运行记录。任务聊天继续使用独立的 `internal/chatruntime`，触发队列的调度规则保持不变。组件与运行模块测试覆盖停止响应、并发准入、取消隔离、快照复制、状态复用及绑定释放；Server 测试仅验证执行上下文登记与生命周期拒绝后的清理。

`internal/compat/conversation` 已删除：运行绑定由 Server 在 `bindRuntime` 中注册，随应用生命周期释放，数据库连接由应用入口独立管理。`internal/runtime/conversation` 通过 `Execution` 窄接口取得模型解析和模型调用，`Admission` 负责应用生命周期准入；Server 适配借用模型运行模块解析 ChatAgent 并组装附件消息，不持有会话业务。触发队列的同步执行调用 `component.Conversation.RunNew`，复测创建的后台启动调用 `StartTurn`，保持只有一份会话创建与单轮执行实现。组件通过 `db.NewConversationStore()` 和 `db.NewFindingRetestStore()` 创建 Store，由 Store 内部获取已初始化的共享连接，不再依赖数据库兼容绑定。

`/api/llm` 的 17 条路由已迁入 `api/handler/llm`，在 `api/router/llm.go` 集中注册：当前配置读写、连接测试、模型列表、Profile 管理、重试策略、轮询状态与重置、调用记录查询和删除。Handler 内部创建 `component/llm`，组件负责配置规范化、密钥来源优先级、业务错误分类、结果组装和写入后的状态发布；公开入参及结果位于 `common/dto`。旧 Server HTTP 方法、Profile 响应转换和 `legacyhttp` 绑定已删除。

`db.LLMStore` 使用既有共享连接，复用已有 Profile 删除事务、引用锁及调用记录查询，不修改 schema 或存储格式。`builder/llm/client` 负责配置解析、Provider 创建、限流参数、配额错误识别、会话头及原始报文捕获传输、模型列表 HTTP 协议和连接探测。原 `agent/provider.go` 的协议实现及测试已迁入，Builder 不再依赖 `agent`；Agent 仅保留会话压缩配置组装。Provider 缓存、共享限流器与熔断 Registry 由 `internal/runtime/llm.Runtime` 持有。`component/llm` 按应用身份直接获取同一个实例，查询／重置健康状态及删除 Profile 后的健康清理由它执行；对应 Server 回调已删除，绑定释放不关闭或重建状态。轮询开关查询直接使用组件内部创建的 `db.SettingsStore`，默认值均为 false，配置列表查询失败仍返回开关与空链；Server 回调及 Manager 的两个开关读取方法已删除。重试策略保存成功后，组件直接调用同一模型运行实例的 `ApplyRetryPolicy`，再失效缓存和重载，最后读取持久化后的策略返回；存储失败不发布状态。对应兼容回调和 Server 转发方法已删除，启动时仍向同一实例应用初始策略。删除 Profile 提交后，`component/llm` 依次失效缓存、重置健康状态、同步任务、重载激活配置。任务注册表按原顺序提供 ID，发布时校验任务仍在注册表中，按实时版本判断模型可用性。只重开非终态任务中因额度耗尽而阻塞的意图，保留暂停状态。

`internal/runtime/llm.Runtime` 统一持有当前配置及名称、全局与旁路直连 Provider、默认 ChatAgent、各 Profile 的 ChatAgent、任务 Agent 缓存及配套锁。热加载成功后一次发布当前模型快照，再清空任务缓存并唤醒当前任务。构造失败保留原快照。按 Profile 获取的 ChatAgent 与对应 Provider 共用缓存条目，锁外构造结束后校验条目身份，防止失效前的构造覆盖新条目。任务 Agent 按任务 ID 延迟构造，删除与归档只清除对应条目。`llmruntime.TaskExecution.AgentsForTask` 在同一把任务缓存锁下完成查找和构造，不再接收 Server 的构造回调。

`component/agentoptions` 为每个角色读取一次配置，组装轮次、超时和搜索选项。未找到配置时 Worker 超时回退为 1200 秒，显式配置 0 保持不限时。`component/settings` 借用已发布的设置状态，约束和压缩开关在每次运行时读取。`internal/trafficruntime.AgentProxy` 从同一份设置快照取得代理地址和证书路径。`internal/runtime/task.Registry.NotifyActive` 选中当前任务后释放注册表锁，再通知任务。

`server/model_runtime.go` 在设置状态发布后绑定模型资源。任务执行额外借用证据记录器和引擎实现的 `task.AgentControl`。聊天和任务 Agent 的构造均位于 `internal/runtime/llm`。角色路由直接借用模型实例、任务注册表和引擎控制接口，已移除 Server 的角色 Provider 工厂及 `server/task_llm.go`。

`component/agentoptions` 通过 `component.AgentOptions` 统一提供全局设置、角色配置和每次运行的提示词与收尾配置。全局设置的读取逻辑与设置组件共用 `component/settings.Reader`。缓存的 Agent 只保留读取接口，每次调用按当前角色取得一份 `dto.AgentPrompts`，同一次调用内复用这份值。模板查询失败仍保留已读取的收尾设置，正文和轮次按原规则回退到内置默认值。独立会话共用模型时仍按会话的 Agent key 读取。Server 启动时不再写入五个进程级提示词回调。

`internal/runtime/llm/task_router.go` 每次调用按角色绑定、任务配置链、全局模型的顺序选择 Provider。显式链耗尽时未绑定的角色停止调用。只有任务链上的额度错误会触发切换。`task_stream.go` 和 `task_retry.go` 保留流式与非流式重试行为，流式输出交付后禁止重放该请求。`task_failover.go` 按选中时的版本提交额度状态，再回读并同步注册表。旧版本的结果不产生切换活动。已交付输出后即使写入失败，引擎也能识别路由已处理的错误，避免重复执行。

手动修改、删除配置后的恢复与自动切换共用 `llmruntime.TaskState` 映射持久化记录。手动和自动切换共用 `task_audit.go` 组装事件及 `llm_transition` 元数据。自动切换只向选中 Provider 时的原任务句柄发送活动，引擎负责持久化与广播。

`llmruntime.BindExecution` 在现有 RuntimeID 绑定中发布模型实例和聊天环境。LLM、Agent、任务与设置组件共享同一实例，构造组件不会清空缓存或启动后台任务。已移除 `internal/compat/llm`、`internal/compat/agents` 和 Settings 兼容层的模型回调。

该组路由保留字符串查询 ID／数字写入 ID、空密钥更新、缺省流式模式、连接测试失败返回 HTTP 200、调用记录列表空数组和任务筛选列表 `null` 等契约。Handler 和组件测试无需 PostgreSQL 或完整 Server；模型客户端使用本地 HTTP 服务；Store 契约及删除并发测试使用 `common/tests` 的隔离 PostgreSQL 容器。Mock 配置沿用 `.mockery.yaml`，本次使用 mockery v3.8.0 生成。

调用录制和常开用量计量由根目录 `llmrec` 迁入 `builder/llm/record`，原始报文捕获随录制包迁移，协议和记录格式保持不变；相关数据库测试改用隔离容器，原 Server 中的原始报文集成测试迁入客户端包，不再构造 Manager。模型轮询适配器由根目录 `llmpool` 迁到 `builder/llm/pool`。`Pool` 按绑定及配置构建，不是全局单例；应用启动时由运行所有者创建并共享一份 `Registry`，其中的熔断状态按 Profile ID 隔离，多个 Pool 和重建后的 Pool 复用它。Builder 不新增隐式全局 Registry，测试及独立运行所有者仍能隔离。Provider 缓存和限流器继续由原运行所有者管理，本次不改变轮询、重试和任务调度行为。

资产四条路由由 `api/handler/asset` → `component/asset` → `db.AssetStore` 处理，Server 实现和绑定已删除。组件负责分页、筛选优先级、DSL、批量编排及 DTO，复用既有逐项事务；保留部分成功、来源标记尽力写入和空值契约。协议／组件测试使用 mock，构造不连接数据库或启动任务。

企业六条路由由 `api/handler/company` → `component/company` → `db.CompanyStore` 处理，旧 Server／Manager 业务回调已删除。删除通过 `Registry.CommitCompanyDeletion` 与任务创建共用企业关联锁，先提交数据库再清理已加载任务关联，失败不发布。保留 2 MiB 限制、可选正文、错误优先级、原子写入、advisory lock 及空值契约。范围规范化仍复用 DB 实现，后续随调用方迁移；测试使用 mock 和隔离 PostgreSQL 验证约束、归属及并发。

MCP 五条路由由 `api/handler/mcp` → `component/mcp` → `db.MCPStore`／`builder/mcpclient` 处理，持久化使用共享 Bun 事务。Factory 按配置建立 stdio／HTTP／SSE Client，用完或失败均关闭。新增且启用时自动发现，更新不自动重连；手动刷新 45 秒、失败 502，启动串行补全每项 90 秒。缓存替换、删除事务、空数组／null 和退出先取消发现再关库保持兼容。各层测试覆盖本地协议、持久化及资源释放。

ScopeSentry 五条路由由 `api/handler/assetsync` → `component/assetsync` → Store／`builder/mcpclient` 处理，旧 Server 实现已删除。一次同步的项目和分页共用客户端，完成或失败均关闭；启用配置保存后复用 MCP 发现，30 秒超时且失败不影响保存。保留状态 12 秒、列表 60 秒、同步 10 分钟超时、每目标每类型 5000 条上限、逐项写入和部分成功。mock、本地 MCP 和隔离 PostgreSQL 测试覆盖缓存、归属与连接释放。

工作区七条路由由 `api/handler/workspace` → `component/workspace` → `builder/file/workspace` 处理，不依赖数据库或 Server。工作目录按值传入；组件负责路径及根目录限制，Handler 管理 multipart 临时文件和下载传输。保留目录优先、毫秒时间、2 MiB 内联读取、512 MiB 上传上限、顺序覆盖及部分成功；`http.ServeFile` 保留 Range／HEAD／条件请求。mock、临时目录及 HTTP 测试覆盖契约与清理。

可见性六条路由统一到 `api/handler/visibility` → `component/visibility` → `db.VisibilityStore`，使用固定 MCP／Skill 路径及共享 Bun 原子替换。保留 Agent 校验、标识类型、资源查询空数组、Agent 查询的 mcp null／skill 空数组、可用性与 Agent 检查先于解码、先提交 MCP 再提交 Skill 的部分成功语义及 Git 管理 Skill 的可见性配置，旧 Server 实现已删除。协议／组件 mock 与 PostgreSQL 集成测试覆盖响应和原子性。

日志三条路由由 `api/handler/logs` → `component/logs` → `db.LogStore`／`internal/logruntime` 处理。运行模块唯一持有日志环、订阅及游标，广播／关闭共用锁；入口启动捕获，cron 启动唯一持久化任务并在关库前等待退出。保留近期 null、历史空数组、分页、RFC3339、SSE 回放和 20 秒心跳；退出释放订阅。测试覆盖协议、并发关闭、取消和存储。

`/api/traffic` 的列表、主机统计、三种删除、详情和正文下载七条路由已迁入 `api/handler/traffic`，由 `api/router/traffic.go` 注册。`component/traffic` 负责参数校验、结果组装和错误分类，`builder/store/traffic` 借用现有录制器的 SQLite 连接、文件操作与写锁，不再打开代理或数据库。录制器恢复完成后，启动和服务两个 RuntimeID 通过 `internal/trafficruntime` 分别绑定同一录制器和设置状态。任务删除、归档、证据、统计及流量查询直接借用已有资源，解绑不关闭录制器。保留查询错误尽力返回、分页回显、禁用与空列表的不同响应、子串删除／批量精确删除、暂存文件后提交数据库再清理的原有顺序及空间回收行为。下载先打开文件，再由 `internal/trafficruntime` 持有句柄并以固定上限分块读取；Handler 只处理头部和传输，完成、断连或取消均释放文件。临时 SQLite／文件集成测试覆盖全部路由以及正文文件删除后已打开的下载仍可读完，原存储删除回滚和并发录制测试继续验证共享实现。

`component` 根包的公开接口统一收敛到 `component/interface.go`，业务实现保留在各自子包，根包不导入实现子包。

`GET/PUT /api/settings` 已迁入 `api/handler/settings` 和 `component/settings`。Handler 负责 JSON 与 HTTP 错误映射，动态设置的解析、默认值、业务校验、部分更新、密钥存在标志及写入编排均由设置模块负责。`db.SettingsStore` 的接口、私有实现和旧 DB 方法的兼容转发统一放在 `db/settings.go`，使用共享 Bun 连接池，不修改 schema。保留逐项写入及部分失败、每次持久化后发布对应缓存、轮询配置更新后失效模型缓存、最后重载模型的顺序；任务并发配置写入后仍由运行时异步协调。

Web 搜索、流量捕获开关及全局代理的状态和配套锁统一由 `internal/runtime/settings.State` 持有，`component/settings` 借用按应用身份发布的实例完成读取与发布。Manager 仅持有该运行句柄；原 `trafficOn`、`globalProxy` 字段及 Server 的快照、状态发布回调已删除。`server/startup.InitializeSettings` 通过 `db.SettingsStore` 读取持久化值，在接受请求前发布启动状态；组件接口不再提供启动专用读取。保留搜索开关与后端均落库后一起发布、密钥与代理逐项落库后发布、失败保留已提交部分且不重载的顺序，以及默认后端、空值清除和密钥存在标志。流量与全局代理也由组件先持久化、再发布共享状态、最后调用资源所有者执行副作用；代理应用失败仍保留已发布值。重复构造不重置状态，释放绑定不清空已借用状态；组件用 fake 验证写入及副作用顺序，运行模块独立验证并发快照、应用隔离和释放。

Manager 的配置读取与设置变更统一使用 `component/settings.New(cfg)` 和 `component.Settings`，由同一个私有实现借用 `db.SettingsStore`；动态设置解析与默认值位于 `component/settings/parse.go`，不放入启动配置包。删除 `Manager.Workers`、`ConcurrencyLimit`、`NoaCompactionEnabled`、`WebSearch`、`WebSearchOpts` 和 `deepSeekSearchCreds`；设置页与运行调用方通过统一组件复用读取方法和私有解析逻辑；普通存储布尔值保留 SettingsStore 的既有格式，通知汇总周期及搜索后端的读取／更新规范化归设置组件。Worker 数量、并发配置和压缩开关仍按原调用时机读取，不新增缓存；搜索选项由已发布的纯值快照组装，仅 DeepSeek 凭据即时查询激活配置，Server 只转换为旧 Agent 值类型。保留缺失／错误默认值、并发开关与普通布尔设置不同的解析语义、密钥原值及未配置密钥时关闭对应搜索选项的行为。组件构造不读取配置、不初始化状态或启动后台任务；仅需数据库的读取方法可在运行时发布前调用，完整设置读取与更新在操作开始时查找已发布资源，缺失时在任何写入前返回不可用错误；成功借用的资源引用在锁内保存，操作使用独立副本，不缓存失败；释放绑定不会清空已借用资源。Manager 暂保留启动发布，应用生命周期统一释放绑定，流量／代理资源及副作用随生命周期迁移继续处理；启动专用读取及发布由 `server/startup` 负责。

LLM 录制开关由 `component/settings` 直接读取和更新已绑定的 `internal/runtime/llm.Runtime`，与录制器共用同一原子状态。写入仍先持久化，成功后发布；组件在首次需要时查找并借用绑定，重复构造不重置开关。Settings 兼容快照中的录制字段、`PublishRecording` 回调及 `Manager.LLMRecordEnabled` 已删除。定时任务仍由 `server/cron` 管理。

`component/settings` 在并发配置提交后调用已绑定任务注册表的 `Reconcile`，沿用原调度锁与后台工作组。启动和运行期间的浏览器代理同步共用 `db.MCPStore` 读写路径。全局代理先落库，再发布设置并更新录制器。更新录制器失败时保留已发布值，跳过浏览器同步和模型重建。

`internal/runtime/tool` 按应用身份保存只读的工具默认值目录和测试执行接口。启动时只提取工具元数据，同名定义保留首次匹配结果。重置读取独立副本，保留空数组与 null 的区别。测试执行与现有自定义工具共用 `customToolRunner`，只借用工作目录和实时代理状态，无需持有 Server 或 Manager。

`/api/intercept` 的 17 条路由及原根目录 `intercept/` 的规则匹配、模型兜底、审查输入、人工审批与审计策略已统一到 `component/intercept`。HTTP 入口在 `api/handler/intercept`；`guard` 仅通过 `component.InterceptPolicy.Check` 执行检查并适配工具钩子的阻止响应。共享 DTO 位于 `common/dto/intercept.go`；数据库记录、查询和原子审批更新通过 `db/intercept.go` 内的 `InterceptStore` 访问，保持原 schema、状态码、JSON 和配置格式。

全局资产拦截五条路由复用 `api/handler/intercept` → `component/intercept` → `db.AssetInterceptStore`，旧 Server 实现已删除。任务规则共用 `NormalizeAssetRule`；保留内置规则排序／可编辑性、空列表、缺失响应和时间字段。Store 使用共享 Bun 执行器，测试覆盖校验、事务回滚及取消；不新增缓存或后台任务。

`internal/interceptruntime` 唯一持有规则／工具缓存及锁、待审批通道，以及每轮调用的关联追踪状态。组件只获取已发布的运行实例，构造不重置状态或启动后台任务。Manager 负责启动发布，应用生命周期负责退出释放，Server 运行绑定复用同一份状态；数据库提交后再失效缓存／通知等待者，保留插入与通道注册之间的回读，以及取消、超时竞争与结果关联语义。裁判模型选择、裁决解析和失败策略由 Component 负责；Component 通过 `builder/llm/client.ReviewClient` 发起单次模型请求，Builder 负责请求序列化、流式文本收集及 `judge` 用量标记。Server 只发布按配置 ID 查找已有 Provider 的入口，保留原有缓存、限流和健康状态；Builder 不反向引用 Server 或运行模块。旧 `intercept/` 与 `internal/compat/intercept` 转发层已移除。测试按层隔离：Handler 使用 mock Component，裁判业务使用 mock Store 和 mock ReviewClient，Builder 使用 fake Provider；不启动完整 Server 或串联跨层调用。数据库查询、约束和事务单独使用隔离 PostgreSQL 容器验证。

| 当前职责 | 目标归属 | 拆分要求 |
| --- | --- | --- |
| 路由和 HTTP 处理 | `api/router`、`api/handler` | 每个 Handler 内部创建需要的组件 |
| 初始化共享资源、启动和关闭 | `cmd/artex` | 明确所有权，部分启动失败也能清理资源 |
| 配置管理和管理类用例 | 对应 Component | 同一个业务规则可供不同入口调用 |
| 数据库持久化 | 各 Store | 组件与运行模块不再访问原始数据库连接 |
| 内存注册表、锁及生命周期状态 | `internal/runtime/task` 等对应模块 | 每份可变状态只由一个模块管理 |
| 运行模块的内部构造 | 各运行模块的初始化入口 | Handler 不直接创建运行对象，重复获取不启动第二份后台任务 |
| 静态资源服务 | `api/webui` | 同步迁移嵌入路径和打包脚本 |

`Task` 逐步拆为业务结果、持久化记录和内部运行句柄三类。迁移过程保留现有生命周期、并发控制和状态发布语义；相关设计仅调整所有权与依赖边界，不变更调度或执行策略。

所有长期任务的启动、取消和等待退出都由明确的生命周期所有者负责。HTTP 请求 context 和应用生命周期 context 的既有区别必须保留，不能在搬迁时让客户端断开意外取消后台工作。

## 7 数据一致性与存储迁移

### 7.1 事务边界

业务组件决定一次操作应满足哪些原子性要求，Store 提供完整的原子操作。例如分类批量归类应由一个 Store 操作完成，其内部事务不能因拆成多个 Store 方法而丢失。

若出现确实跨多个 Store 的单库事务，再在 `db` 包提供事务协调入口。事务对象不暴露到 API 或 Component；不预先引入覆盖所有模块的通用 Unit of Work。

数据库提交、内存状态发布和文件操作分别属于不同一致性边界。重构必须保留已有的顺序约束、失败处理和清理行为，不能把跨存储操作描述成一个 PostgreSQL 事务就能解决。

### 7.2 初始化与 schema

生产启动已使用 `InitDB`／`MigrateDB` 分阶段初始化并发布共享连接；`db.Open` 保留连接、schema 和 seed 的独立打开入口。继续保持初始化失败清理与可重试语义。

第一轮继续使用现有 `schema.sql`、迁移锁和 seed 逻辑。拆包不同时变更表结构或更换迁移框架，以便通过原有集成测试比较迁移前后的结果。

### 7.3 文件与构建兼容

数据目录、正文位置、归档格式、配置字段和环境变量保持兼容。尤其需要检查 `go:embed schema.sql`、`embedui` 及前端产物复制路径。静态资源已位于 `api/webui`；后续调整时同步检查 `build.sh`、Docker 构建和 Release workflow，避免普通编译通过而发布构建失败。

## 8 分层测试方案

### 8.1 测试职责

| 测试层 | 真实依赖 | 替换依赖 | 核心断言 |
| --- | --- | --- | --- |
| Handler 单测 | `httptest`、真实编解码 | Component mock | 请求解析、状态码、字段、认证入口 |
| Component 单测 | 真实业务规则 | Store、客户端及协作接口的 mock 或 fake | 业务结果、校验、错误传播和必要副作用 |
| Builder 契约测试 | 临时文件、本地 HTTP 服务 | 外部服务端点 | 请求和响应协议、I/O 错误及资源关闭 |
| PostgreSQL 集成测试 | 专用 PostgreSQL、真实 schema | 不 mock SQL 执行 | 约束、事务、并发、迁移及查询语义 |
| API 集成测试 | Router、Component、Store | 外部网络依赖 | 关键管理功能的跨层行为 |
| 前端逻辑测试 | Node 测试运行器 | 必要的输入数据 | 保留现有消息合并与引用解析测试 |

不把每个内部方法调用都写成 mock 期望。优先断言可观察结果，只在提交、写入等关键副作用上检查是否调用和调用次数。并发、SQL 和真实文件语义不能全部交给 mock 验证。

### 8.2 Mock 生成

沿用 `.mockery.yaml` 和根目录 `_mocks`，按迁入的 Component、Store 和客户端接口逐项增加配置。固定生成器版本，生成文件不手工修改。

需要替换依赖的测试使用同包测试，在测试文件中构造私有实现并给接口字段设置 mock，不改变生产构造函数，也不替换全局单例。生成 mock 引用根接口包和 `common/dto`；生产代码不导入 mock。单例并发获取与共享状态另设测试，避免测试之间修改同一全局对象。

任务、任务分类和企业组件的单测使用 mockery v3.8.0 在 `_mocks/runtime` 生成的 `mock_runtime` 包。`component/tasks`、`component/taskarchive` 和 `component/exploration` 共用 `internal/runtime/task` 定义的 `TaskRegistry` 接口，`MockTaskRegistry` 由同一接口生成。组件测试验证提交回调的结果、错误及必要的调用顺序。注册表的锁、状态发布和并发行为由 `internal/runtime/task` 的真实实现测试及跨层集成测试验证。

### 8.3 数据库测试隔离

新增明确的 `integration` build tag，将依赖 PostgreSQL 的测试与普通单测分开。含混合测试的文件应先按依赖拆开；对应 `TestMain` 的数据库初始化也必须受同一 tag 约束，否则普通测试仍会连接数据库。

集成测试使用专用 DSN，不回退到开发配置。建议新增测试专用 `ARTEX_TEST_PG_DSN`，由测试设施显式注入；名称和测试入口在阶段 0 固定。集成模式下未配置 DSN、连接失败、迁移失败均应报错，不能 `Skip`。

每个可并行执行的测试套件使用独立数据库；确实共享数据库的用例必须串行并按自身创建的 ID 清理，不能依赖宽泛的范围删除。数据库隔离与迁移锁行为需要一起验证，再移除旧的跨包测试锁。

当前部分测试通过 `*sql.DB` 获取会话级 advisory lock，且在 `os.Exit(m.Run())` 前安排 `defer`。过渡期如继续使用这条路径，应改为固定 `*sql.Conn`，在返回退出码的辅助函数内执行测试和清理，最后由 `TestMain` 调用 `os.Exit`；连接池不能保证会话锁始终落在同一连接上。

### 8.4 CI 入口

以下为待实现的目标命令，当前仓库尚未具备对应 Makefile 和完整测试 tag 划分：

| 命令 | 行为 |
| --- | --- |
| `make test-unit` | 执行无外部服务依赖的 Go 单测，数据库不可用不影响执行 |
| `make test-integration` | 校验专用 DSN，执行带 `integration` tag 的测试并报告结果 |
| `make test-race` | 对已隔离的组件及有并发状态的模块运行 race 检查 |
| `make test-web` | 执行现有 Node 逻辑测试 |
| `make test-docker` | 执行现有 Python 启动脚本测试 |
| `make mock-check` | 用固定版本重新生成 mock，检查差异和新增未跟踪文件 |
| `make check-layers` | 检查生产包依赖方向及迁移期例外 |

PR CI 分别执行单测、集成测试和适用的构建检查；发布流程依赖这些检查成功。普通构建和 `embedui` 构建均需验证。覆盖率分别统计各层，先记录基线，再按已迁移模块设阈值，不用整体数字掩盖关键失败分支缺测。

## 9 已完成样板与验证入口

分类管理已完成 `api/handler/taskcategory` → `component/taskcategory` → `db.TaskCategoryStore` 的纵向迁移。任务归类归 `component/tasks`，两者经共享注册表协调提交后发布。原 Server／Manager 入口及分类兼容层已删除，具体职责与兼容约束见文首；不再保留迁移前代码示例。

版本查询及自动更新四条路由已完成 `api/handler/update` → `component/update` → `builder/updateclient` 分层。`component/release` 共享发布缓存，`internal/updateruntime` 唯一管理互斥、进度、订阅、后台任务与重启信号。`cmd/artex` 经 `cron.StartMaintenance` 初始化并负责退出等待；代理直接读取共享 settings 状态。保留下载校验、回滚、缓存、取消和 SSE 契约。功能仍按待评估删除项管理，暂不扩展。

分类和更新单测无需完整 Server 或真实数据库：

```bash
go test -short ./api/handler/taskcategory ./component/taskcategory ./internal/runtime/task
go test -race ./api/handler/update ./component/update ./internal/updateruntime ./component/release ./builder/updateclient ./selfupdate
```

分类存储、事务和并发验证通过 `go test ./db -run 'TaskCategory|TasksCategory'` 在 testcontainers 的隔离 PostgreSQL 上执行；容器不可用时报错。

## 10 迁移顺序与交付

每个阶段形成可独立评审的变更，目录移动、规则调整和数据变更分开提交。完成一个业务功能的纵向迁移后再扩大范围。

| 阶段 | 工作 | 完成条件 |
| --- | --- | --- |
| 0 基线与测试设施 | 记录路由契约、配置及存储格式；区分单测与集成测试；固定 mock 生成方式 | 专用测试库可重复初始化；集成依赖失败不会被跳过；基线结果可比较 |
| 1 版本查询样板 | 已完成首轮分层；功能待评估删除，暂时保留并暂停扩展 | 保留已有测试；删除范围确定后再处理，不作为后续迁移的前置条件 |
| 2 分类样板 | 已完成共享数据库、内部构造和注册表状态协调 | 保持数据库与内存状态一致，沿用分层及并发回归测试 |
| 3 管理功能 | 按依赖逐步迁移设置、分类相关管理、通知配置等功能；接续 Git 客户端接口化 | 已迁移 Handler 不再直连数据库或持有 Manager |
| 4 初始化与状态边界 | 将共享资源初始化和关闭集中到 `cmd/artex`，明确原 Server 和 Manager 各状态的所有者 | 每个资源只有一个关闭责任方；状态和取消行为通过既有回归测试 |
| 5 存储职责 | 迁移其余 Store，解开 `db` 对业务包的类型依赖，分离文件与 SQLite 持久化 | Builder 无反向依赖；事务及格式兼容性验证通过 |
| 6 移除兼容层 | 删除旧入口及临时适配器，更新构建和开发说明，收紧依赖检查 | 新代码不再依赖旧 server 或 db 的兼容入口；发布构建和全部测试任务通过 |

既有 `agent`、`guard` 等模块的移动以依赖解耦为前提；不要求为统一目录树一次性重写。运行行为的变更使用单独设计和评审，不夹带在结构迁移中。

迁移期间，每条路由和写操作只能有一个权威实现。允许保留可回退的旧入口包装，但不能同时双写新旧路径。单个功能切换失败时回退该功能的路由和装配；第一轮保持 schema 和存储格式不变，使旧二进制仍可读取数据。涉及后续格式变化时另行定义兼容窗口与回滚步骤。

## 11 完成标准

- 已迁移 API 只处理协议，通过 Component 完成业务操作。
- Component 的公开接口不泄露数据库记录、连接或运行句柄。
- Builder 不依赖 API、Component 或运行管理模块。
- `Server` 和 `Manager` 的原有职责都有明确的新所有者，没有新的全能管理对象。
- 组件和 Handler 单测在无 PostgreSQL、无外部网络的环境中可执行。
- 集成测试显式使用专用数据库，依赖缺失或迁移失败导致 CI 失败。
- 路由、JSON、权限、错误语义、配置、数据格式和构建产物保持兼容。
- 原有事务、并发和资源释放约束有对应的回归验证。
- 临时依赖例外有删除条件；迁移完成后移除 `internal/compat` 和旧包入口。
- 前端与 Docker 的现有测试进入统一验证入口，Release 依赖验证成功。

任务分类管理接口已完成迁移，后续继续收敛共享资源的兼容绑定；版本查询及关联自动更新功能按待评估删除项管理。每个迁移功能同时验证内部构造、共享状态唯一性、接口兼容与测试隔离，然后推广到其他模块。
