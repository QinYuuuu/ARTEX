# ARTEX 后端分层重构设计

状态：设计草案。日期：2026 年 12 月 10 日。

聊天状态、停止、上传准备和上传释放已移除 `Server` 业务回调。`component/chat` 通过任务查询接口处理任务校验，文件目录操作由 `builder/file/chat` 承接；工作目录作为值由 Router 传至组件。`internal/chatruntime` 唯一持有任务对话的忙碌状态、取消句柄、锁和上传操作令牌，上传仍通过现有任务运行模块进入删除屏障，建目录失败会释放操作。组件重复构造复用同一状态，取消后直到运行结束才清除忙碌标记。独立会话的状态继续由原模块持有，任务状态不再写入该映射。取消原因类型移入 `common/errors`，Agent 保留别名与相同的停止原因实例。

任务聊天发送编排已迁入 `component/chat`：组件完成引用快照、任务存在性与删除屏障检查、忙碌准入、主 Agent/规则模式分支选择，以及人类轮次活动记录组装。`internal/chatruntime` 通过 `Execution` 窄接口取得应用生命周期准入、任务会话分段、活动写入、主 Agent 发送器和纯规则回退；Server 仅保留任务句柄、Agent 构造、引擎活动写入与 LLM 调用计数适配，`internal/compat/chat` 已删除。发送仍保持既有顺序：准入在首条活动写入前完成，实时步骤经 SSE 推送，后台轮次不绑定请求上下文。

聊天发送前的任务检查已移除 `Server.prepareChat` 和 `internal/compat/chat.PrepareTask` 回调。`component/chat` 通过现有 `internal/runtime/task.TaskReader` 解析明确任务 ID 或当前任务别名，并检查所选任务的删除屏障。保留检查先于 JSON 解码、固定解析后的任务 ID、缺失任务 404 和删除中任务 409 的行为；发送时的并发准入检查仍由原运行模块负责。组件测试使用 mock TaskReader，现有 Handler 协议测试与 Server 准入测试覆盖调用顺序和并发删除检查。

聊天附件保存已移除 `Server.saveChatUpload` 和 `internal/compat/chat.SaveFile` 回调。`component/chat` 通过 `builder/file/chat.Store` 保存文件并组装附件 DTO，保留顺序上传时的重名编号、原始大小字段及相对/绝对路径格式；上传准备与操作释放已迁入组件和聊天运行模块。文件复制和重名行为使用临时目录验证，组件测试无需 Server 或数据库。

`POST /api/tasks/{id}/goals` 的新增逻辑已迁入 `component/tasks`。组件以 `human` 来源写入目标，尽力关联起点事实，成功写入后通过 `Registry.GoalAdditionTarget` 取得的发布函数通知原任务并尝试恢复，再回读目标。关联或恢复失败不影响回读，回读失败保留已提交的目标和通知。目标管理的四个操作均已移除 Server 业务回调，旧目标绑定文件与兼容层 DTO 转换文件已删除。测试覆盖提交顺序、删除屏障、来源关联和跨任务隔离。

`PATCH /api/tasks/{id}/goals/{gid}` 已移除 Server 和 `internal/compat/tasks` 的编辑回调。`component/tasks` 与删除操作共用目标读取和类型校验。写入成功后，`Registry.GoalEditTarget` 返回的发布函数先通知原任务，再通过 `Admission.Revive` 按 `resume` 模式申请调度，最后由组件回读目标。保留恢复失败仅记录日志、回读失败不回滚的行为。隔离 PostgreSQL 测试覆盖跨任务拒绝、通知内容、终态任务恢复和排队模式。

`DELETE /api/tasks/{id}/goals/{gid}` 的目标校验、删除和通知顺序已移入 `component/tasks`，移除 Server 和 `internal/compat/tasks` 的删除回调。`Registry.GoalDeletionTarget` 按精确 ID 一次取得同一任务的探索 ID 和通知方法。注册表读锁在访问 Store 前释放，组件读取原目标文本，删除成功后再通知该任务，不触发任务复活。操作期间仍受任务删除屏障保护。隔离 PostgreSQL 测试覆盖跨任务拒绝、冲突优先级、重复删除、通知归属和操作释放。

`GET /api/tasks/{id}/goals` 已移除 Server 和 `internal/compat/tasks` 的列表回调。`component/tasks` 与约束查询共用 `taskExplorationStore`，按精确任务 ID 获取探索 ID，只查询当前探索的目标，保留最多 10000 条、按 ID 倒序、空数组和 RFC3339 时间格式。目标读写共用组件内的 `goalDTO` 做类型转换。隔离 PostgreSQL 测试覆盖跨任务读取和空列表。

任务目标、约束、意图控制与重跑的写操作通过 `internal/runtime/task.TaskRegistry.BeginOperation` 进入删除屏障，与任务启动共用当前应用的 `Runner.BeginOperation`。引擎继续管理删除锁与在途计数。已删除 Server 和 `internal/compat/tasks` 的独立准入回调，保留各入口的校验顺序、冲突响应与释放时机。

单条意图重跑与批量重开 blocked 意图已移入 `component/tasks/control.go`。组件按精确任务 ID 通过 `taskExplorationStore` 取得探索 Store，先快照将被重开的意图，再调用 Store 的 `ReopenIntent` / `ReopenBlockedIntents`；有变化时通过 `TaskRegistry.Admit` 按 `resume` 模式申请调度。准入失败时按原顺序恢复意图状态与 blocked 原因，恢复失败仍拼接在原错误之后，未重开任何意图时不申请调度。`internal/compat/tasks` 的两个重跑回调及 Server 的 `rerunIntentCore`、`rerunBlockedCore`、`restoreRerunIntent` 已删除。保留意图 ID 解析先于删除屏障、400/409 响应、批量仅统计 blocked、日志时机和操作释放。Component 使用 mock Store 覆盖成功、不可重开、准入回滚和无变化路径。

会话、任务和 Agent 在绑定模型配置前共用 `component/internal/llmprofile.Ready`。它通过 Store 的 `ProfileByID` 检查配置是否存在、API Key 去除首尾空白后是否非空。读取失败仍按配置不可用处理，各组件保留原有错误消息。会话创建和切换配置通过 `db.LLMStore` 校验，清除绑定时跳过查询。已删除 Server 和 `internal/compat/conversation` 的 `ProfileReady` 回调。消息发送时的模型解析和会话执行仍由原运行模块负责。

任务创建和更新模型链共用 `component/tasks` 的配置校验。组件按请求顺序逐项检查 ID 是否为正数、是否重复及配置是否可用，空链无需查库。保留旧字段 `llm_profile_id` 的兼容处理、首个错误的优先级和原有错误响应。`Server.validateTaskProfileIDs` 和 `internal/compat/tasks` 的 `ValidateProfiles` 回调已删除。模型链替换经 `internal/runtime/task.TaskRegistry` 暴露，运行状态发布和调度仍由 Server 侧执行资源负责。

任务启动、创建和删除由 `internal/runtime/task.Registry` 实现，三个方法统一归入 `TaskRegistry` 接口。`component/tasks` 通过 `LookupExecution` 一次取得同一应用的 `TaskRegistry` 和 `TaskReader`。每个应用的注册表视图各自持有执行资源和引擎引用，底层任务集合、当前选择及配套锁由同一份 `registryState` 管理。释放一个应用的绑定不影响其他应用。`internal/compat/tasks` 中的 `RunTask`、`CreateTask`、`DeleteTask` 三个回调已删除。启动按精确 ID 重新获取任务，释放注册表读锁后使用应用 context 运行。创建时 `Registry.CommitCreation` 在关联企业时与企业删除共用锁，持久化成功后一起发布句柄和当前选择，解锁后启动。HTTP 与其他创建路径共用 `Admission.Launch`，先完成初始化并释放操作计数，再申请调度准入。

删除先取得原调度屏障，取消任务聊天，与归档共用 `Drain.Wait`，在请求 context 和 10 秒时限内依次等待引擎、聊天和旁路请求退出。存储提交前失败恢复原屏障，提交后即使清理失败也会通过 `Registry.Forget` 移除句柄、清除来源引用并回退当前选择，再停止引擎并清除缓存，响应保留计数和 `cleanup_warning`。归档仍先停止引擎、清除缓存，再移除句柄。运行模块不导入 Server、Component 或数据库包。原引擎、调度锁、任务句柄、聊天与缓存仍由原所有者维护，`server/task_lifecycle.go` 负责对接这些资源和现有存储操作。测试覆盖创建提交与发布顺序、操作释放、拒绝重复删除、请求取消、提交后的清理告警、隔离 PostgreSQL 的 HTTP 流程和文件／流量回滚。

任务列表、详情、元数据与分类写入后的快照、统计及探索页的任务状态已移出 Server 回调。应用通过 `internal/runtime/task.BindExecution` 一次发布原注册表、引擎及生命周期资源，只读组件通过 `LookupQueries` 获取同一份绑定。任务、探索和统计组件统一使用 `TaskReader` 读取任务快照和引擎状态。`Registry.Ordered` 为列表和 `Manager.List` 共用，复制成员后释放读锁，每个任务只读取一次置顶时间，按置顶时间及数字 ID 倒序排列。详情和分组状态使用精确 ID，统计允许空 ID 和 `active`，查询期间始终观察首次选中的任务。任务创建、列表和详情共用 `task.Snapshot`，保留终态、排队、暂停及已启动但模型链耗尽时的显示规则。引擎继续持有运行状态、心跳及删除屏障。已删除 `internal/compat/status`、`internal/compat/tasks` 的三个查询回调、`internal/compat/exploration` 的任务状态与删除状态回调。测试覆盖排序、精确 ID、切换选中项、状态优先级、快照隔离、绑定释放及隔离 PostgreSQL 上的写后读取。

任务存在性、审计、工作上下文与资产变更通知已移出 `internal/compat/tasks` 和 Server 回调。组件通过 `internal/runtime/task.Registry.Exists` 按精确 ID 检查任务，无需构造任务快照或推导引擎状态。`Registry.WorkContext` 返回任务 ID、探索 ID 和覆盖度开关，组件根据自身的 `db.AssetStore` 判断资产服务是否可用。资产注册、关联或解除关联成功后，`Registry.Notify` 按精确 ID 重新查找任务，释放注册表读锁再发送通知。写入失败或查找时任务已移除则不通知。

任务约束的查询、新增、编辑和删除已移入 `component/tasks/constraints.go`。组件通过 `internal/runtime/task.Registry.ExplorationID` 按精确任务 ID 读取探索 ID，释放注册表读锁后使用共享连接池上的 `db.ExplorationStore`，并负责校验和 DTO 转换。`internal/compat/tasks` 和 Server 中的四个约束回调已删除。写请求在解析正文前仍经通用 `BeginOperation` 进入删除屏障保护范围，执行时重新检查任务是否存在。保留空列表、字符串 ID、RFC3339 时间、新增时的 `human` 来源和原有错误映射，写操作不通知 planner。测试覆盖跨任务读写隔离、删除时的冲突和操作释放。

任务归类写操作进一步退出 Server：`component/tasks` 内部创建 `db.TaskCategoryStore`，单任务和批量归类直接调用 Store 并组装 DTO；`internal/runtime/task.Registry.CommitCategoryAssignment` 复用 `stateMu`，在数据库提交成功后查找已加载句柄，释放注册表读锁，再发布分类字段，保留原锁顺序与失败不发布语义。批量操作仅发布 Store 返回的成功任务 ID，继续保留缺失任务逐项报错、ID 规范化去重、清空分类的 null 响应和原 HTTP 契约。`Manager.SetTaskCategory` / `SetTasksCategory`、`taskCategories` 字段及 `internal/compat/tasks` 对应两个写回调已删除；任务执行控制等剩余操作随后也迁出兼容层（见下）。测试覆盖 mock Store、成功提交后的响应快照、批量部分成功、错误不发布、与分类改名的提交顺序，以及两个组件复用同一已发布注册表。

任务分类管理已消除对旧 Server 的运行时回调依赖：`component/taskcategory` 通过 `internal/runtime/task.Lookup` 获取现有共享注册表，调用窄接口 `CommitCategoryChange` 完成提交顺序协调和内存发布；`internal/compat/taskcategory`、`Manager.commitTaskCategoryChange` 及独立分类绑定已删除。注册表复用原 `stateMu`，保持数据库提交、注册表读锁、任务状态锁的顺序，与任务重新归类和其他元数据写入继续串行。旧 Task 仅通过 `UpdateCategory` 提供锁内字段适配。校验、Store 调用及错误映射仍归组件；失败不发布，改名保留分类 ID，删除清空 ID 和名称。测试覆盖无 Server 的运行模块、失败保持原状态、并发归类顺序、重复构造及绑定释放，HTTP 和存储格式不变。

技能 Git 同步完成一轮以旧依赖退出为验收标准的迁移：`component/skill` 不再经 `internal/compat/skill` 回调 Server，改为通过 `component.SkillSource` 访问 `internal/skillsyncruntime` 发布的同一个同步服务；旧兼容包及 Server 的三项转发回调已删除。`internal/skillsyncruntime.State` 唯一管理当前快照、同步状态、最近配置、同步／推送互斥锁、取消函数及完成通道；`component/skillsync` 保留配置与内容校验、Git 用例及文件提交，通过运行模块在检查点提交成功后发布快照。生产构造改为 `skillsync.New(root)`，Git 客户端与配置读取内部创建，测试替换入口收为包内私有函数。应用启动仍创建一份同步服务，Server 仅发布该实例，`server/cron` 唯一负责轮询并在退出时停止、等待；重复创建管理组件或 Handler 不重新恢复快照、不启动任务。手动同步继续使用应用 context，显式推送继续使用请求 context，保留同步与推送各自的互斥范围、超时、HTTP 状态码和磁盘格式。验证覆盖共享实例、独立应用、重复获取、失败不发布、快照值隔离、并发准入、取消等待，以及 Manager 关闭后绑定释放。

`api/httpbase` 统一提供 JSON 响应编码与业务错误到 HTTP 状态码的映射。已迁移 Handler 的重复错误映射改为调用 `WriteError`，通过错误类别参数保留各接口既有映射范围，未识别错误仍返回 500；特殊成功状态码、正文限制、流式响应和错误消息保持原样。

`GET /api/health`、`GET /api/stats` 已统一迁入 `api/router/status.go` → `api/handler/status` → `component/status`。组件复用现有资产、探索和流量 Store，负责统计汇总与引擎状态判断；公开值类型位于 `common/dto/status.go`。`internal/runtime/task.TaskReader` 提供引擎就绪状态和单次查询的任务观察接口，绑定随 Manager 释放。保留健康检查免登录、版本字段、统计鉴权、默认活跃任务与显式任务选择、404、查询失败降级、字段省略与 null 及秒级心跳；旧 Server HTTP 方法及 legacyhttp 字段已删除。Handler/Component 使用 mock 测试，运行时绑定测试覆盖重复注册与释放。

`POST /api/gc` 已归入 `api/router/status.go` 和 `api/handler/status/gc.go`，保持鉴权及固定 `200 {"removed":0}` 的占位行为。当前没有清理业务，不新增组件方法或后台任务。旧 Server 方法及 `legacyhttp.Gc` 字段已删除。

静态页面服务已迁入 `api/webui`，普通构建保留开发提示，`embedui` 构建从 `api/webui/dist` 嵌入资源并保留文件、目录页面、HTML 页面和 SPA 回退顺序。`api/router.New` 内部创建前端 Handler，`internal/compat/legacyhttp` 和旧 `server/webui_*.go` 已删除；`Server.Handler` 仅调用 Router，`httpConfig` 继续管理尚未完成迁移的资源绑定。`build.sh`、安装／更新脚本、Docker、Release、README 和忽略文件统一使用新产物路径。静态响应和鉴权边界测试覆盖两种构建变体。

已清理无调用的 `Manager.Enrich` / `DequeueTask`、仅旧测试使用的 `SetTaskPaused` / `Engine.SetAgentResolver`，测试改用现行暂停／模型解析入口；Server 中的 Task／Goal／Constraint／Activity DTO 别名已收敛为 `common/dto` 类型，仍被调用的值转换函数和运行时适配保留。

任务相关路由定义统一集中在 `api/router/tasks.go`，涵盖任务管理、分类、模板、归档、任务聊天、任务拦截、活跃任务、报告和审计入口。按 Handler 保留分组注册函数，其他业务的路由入口转调相应任务注册函数，HTTP 路径不变。任务侧问路由保留在 `api/router/side_questions.go`。

`POST /api/active` 和 `GET /api/tasks` 共用 `internal/runtime/task.Registry` 中的活跃任务选择。`component/tasks` 通过 `SelectActive` 按精确 ID 切换，成功后用 `TaskQueued` 重新查找任务，在释放注册表读锁后读取排队状态。排队中或已移除的任务不请求运行。列表通过 `ActiveID` 读取当前仍存在的任务。`Manager.SetActive` 及 `internal/compat/tasks` 中选择、读取活跃 ID、读取排队状态三个回调已删除。启动任务仍通过 `RunTask` 交给 Engine，沿用应用生命周期 context。保留原鉴权、400/404、空 ID 不能清除选择及响应格式。

`GET /api/report` 已迁入 `api/handler/tasks/report.go` → `component/tasks/report.go`。组件通过 `internal/runtime/task.Registry.ReportSource` 取得 `dto.TaskReportSource` 值快照。注册表与 `Manager.ResolveTask` 共用同一套选择逻辑，在一次读锁内确定任务，释放锁后读取快照。切换活跃任务不会改变已选中的报告来源。Server 和 `internal/compat/tasks` 中的报告回调已删除。组件使用共享数据库上的 ExplorationStore / AssetStore 查询并复用现有 Markdown 渲染器。保留缺省／`active` 任务选择、精确 ID、找不到任务时的 `404 no active task`、仅当前探索的最多 1000 条 finding、六类全局资产每类最多 100000 条计数、查询失败尽力生成及 `text/markdown; charset=utf-8` 响应。旧 Server HTTP 方法及 `legacyhttp.GetReport` 字段已删除；协议和组件单测覆盖响应与失败降级，运行时测试覆盖共享选择及值快照。

`GET /api/audit` 已迁入 `api/handler/tasks/audit.go` → `component/tasks/audit.go`。组件通过 `TaskRegistry.AuditSnapshot` 获取 `dto.TaskAudit`。注册表一次选定任务，释放读锁后由任务句柄按顺序读取同一 Guard 的两份副本。Guard 复用 `dto.TaskAuditEntry`，继续独占记录、归因计数及锁。保留缺省／`active` 及精确 ID 选择、缺失任务时 `200 []`、存在但无记录时 `{"entries":[],"attributions":{}}`、条目顺序、秒级时间戳、可选 reason/command 字段及先读取 entries 再读取 attributions 的顺序。旧 Server HTTP 方法及 `legacyhttp.GetAudit` 字段已删除；测试覆盖协议、鉴权、共享任务选择、快照隔离和空结果，无需数据库。

`GET /api/tasks`、`GET /api/tasks/{id}`、`PATCH /api/tasks/{id}` 三条任务查询与展示元数据路由已迁入 `api/router/tasks.go` → `api/handler/tasks` → `component/tasks`。`component.Tasks` 负责名称校验、列表聚合及归档阻塞标记；公开值类型位于 `common/dto/tasks.go`，统计通过 `db.TaskStore.TaskListMetricsAll` 复用原有批量查询，归档依赖复用 `db.TaskArchiveStore`。`component/tasks` 直接调用 `db.TaskStore.UpdateTask` 更新名称和置顶状态，`internal/runtime/task.Registry.CommitMetadata` 复用状态锁，先提交数据库，再按精确 ID 查找任务，释放注册表读锁后一次发布名称与置顶时间（Unix 秒）。写入失败、记录不存在或提交期间任务已移除时不发布。已删除 `Manager.UpdateTaskMetadata` 和 `internal/compat/tasks` 的元数据写回调。查询和写入响应仍通过现有快照读取引擎状态，写入响应不附加归档查询。保留列表排序、统计失败降级、空数组与 null、404 优先于正文解码、16 KiB 正文限制和部分更新语义。Handler 和 Component 分别使用 mock 测试协议与业务逻辑，注册表测试验证提交与发布顺序，Store 测试使用隔离 PostgreSQL 验证持久化行为。

其余 34 条 `/api/tasks` 子路由也已迁入同一分层：`api/router/tasks.go` 注册任务创建/删除、分类、执行控制、意图干预、资产/覆盖度/范围、目标、约束和任务 LLM 路由，同一文件注册任务级拦截规则路由。`api/handler/tasks` 按子域拆文件承载协议，`component/tasks` 的 `service` 实现扩展后的 `component.Tasks`，负责请求归一化、名称/ID/kind/message 校验、批量逐项结果与 DTO 转换；任务级拦截规则归入 `component/intercept`（`component.TaskAssetRules`、`NewTaskAssetRules`），复用 `NormalizeAssetRule` 与 `db.AssetStore`。公开值类型扩展于 `common/dto/tasks.go`、`common/dto/task_workspace.go`。任务及意图控制、工作消息、LLM 链替换与角色解析统一经 `internal/runtime/task.TaskRegistry` 执行。任务显示状态由 `internal/runtime/task` 统一推导。任务级拦截规则在 `component/intercept` 中调用 `db.AssetStore` 的 task 规则方法，Handler 在路径解析前执行 503 就绪检查。保留创建校验顺序与 201、删除的 ID 规范化/可选正文/409 屏障/提交后 cleanup_warning、分类 `category_id` 显式 null 与批量逐项结果、控制与意图的 400/404/409 顺序与回滚、覆盖度关闭 `{enabled:false,by_type:[]}`、资产 attach 的 scope/asset_ids 分支与 `scope` 显式 null、目标 `human` 来源与复活、约束不通知 planner、拦截规则的 `{"rules":[]}`/`{"deleted":bool}`/`{"ok":true}` 形状、LLM 链 400 与解析 500。全部旧 Server HTTP 方法、`legacyhttp` 任务字段及对应旧测试已删除；新 Handler/Component 测试使用 mock，Store 测试使用隔离 PostgreSQL，Server 运行时测试覆盖提交后发布、通知/复活顺序和删除/控制屏障。

任务执行控制、意图控制、工作消息、模型链替换与角色解析已退出 `internal/compat/tasks` 和 Server 业务回调。`internal/runtime/task` 以 `EngineControl`、`Scheduler` 等具名接口承接暂停编排、恢复准入、Worker 生命周期门禁、意图引擎控制、活动广播和实时 LLM 状态发布；`component/tasks` 负责动作/消息/配置校验、意图节点与状态转换、Worker 节点校验与消息编排、模型链提交/重开/切换事件及角色解析结果组装，直接使用 `db.TaskStore`、`db.ExplorationStore`、`db.LLMStore`、`db.AgentStore`。Server 仅保留引擎、调度锁、聊天/旁路、cron、profile 可用性等底层适配。已删除 `server/task_control_core.go`、`server/tasks_llm.go`、`server/task_resolution.go`、`Manager.ReplaceTaskLLMProfiles`、`internal/compat/tasks`、`server/tasksRuntime` 及对应 mock；运行时/组件测试覆盖暂停补偿、准入结果、门禁顺序、LLM 状态发布、提交后重开和角色解析降级。保留暂停/恢复的回滚顺序、意图控制的 400/404/409 与通知时机、Worker 消息的生命周期门禁、模型链提交后的状态发布与并发协调，以及角色解析的降级顺序。

`/api/task-categories` 的查询、创建、改名和删除四条路由已迁入 `api/router/tasks.go` → `api/handler/taskcategory` → `component/taskcategory`。`component.TaskCategories` 负责名称校验、空白归一化、持久化错误分类和 `dto.TaskCategory` 组装，复用现有 `db.TaskCategoryStore`，不变更 schema 或存储格式。`component/taskcategory` 直接使用 `internal/runtime/task.Registry.CommitCategoryChange`；组件在锁内调用 Store，成功后由注册表通过任务窄接口同步已加载状态，复用注册表的 `stateMu` 保持与归类操作的顺序，失败不发布内存状态。旧 `internal/compat/taskcategory` 已删除。绑定随 Manager 释放，重复构造不重置任务状态或启动后台工作。保留 16 KiB 正文限制、先校验修剪后的 Unicode 长度再合并空白、大小写不敏感冲突、列表排序与 `[]`、原状态码和时间字段。旧 Server HTTP 方法、Manager 分类 CRUD 入口及 legacyhttp 字段已删除；Handler/Component 使用 mock 测试，运行时测试覆盖提交顺序、失败不发布和生命周期。

`/api/task-templates` 的查询、创建、更新和删除四条路由已迁入 `api/router/tasks.go` → `api/handler/tasktemplate` → `component/tasktemplate`。`component.TaskTemplates` 使用 `common/dto/task_templates.go` 中的纯值契约，负责文本归一化、长度与必填校验、拦截规则校验、错误分类和结果转换；规则继续复用 `component/intercept.NormalizeTaskAssetRule`。组件通过 `db.NewTaskTemplateStore()` 创建 Store，由 Store 内部获取已初始化的共享连接，没有新增运行态或后台任务，Manager 的模板 Store 字段与旧 HTTP/规则适配实现已移除。保留数据库不可用时优先返回 503、512 KiB 正文限制、校验顺序、名称大小写不敏感唯一性、文本 null 视为省略、分类与规则显式 null 清空、空数组与时间字段、列表按更新时间和 ID 倒序排列。PATCH 继续通过 Store 单条语句仅更新给定列，保持并发不同字段修改不会互相覆盖；schema 与存储格式不变。Handler/Component 使用 mock 测试。

`/api/task-archives` 及 `/api/tasks/{id}/archive`、`/api/tasks/archive/batch` 共 8 条归档管理路由已迁入 `api/router/tasks.go` → `api/handler/taskarchive` → `component/taskarchive`。`component.TaskArchives` 承接列表、详情、单条与批量入队、ID 校验、依赖排序和持久化记录到 `common/dto` 的转换，复用 `db.TaskArchiveStore`。`internal/taskid` 统一新旧任务入口的 ID 规范化与去重。批量归档通过 `internal/runtime/task.TaskRegistry` 读取共享注册表。注册表按精确 ID 查找任务，释放读锁后读取来源 ID 快照。组件先将依赖方入队，再将来源任务入队，未加载的任务仍交给 Store 判断能否归档。归档管理组件与后台处理器通过 `internal/runtime/task.LookupArchives` 共用当前应用的唤醒通道。单条入队成功、批量处理结束和后台作业成功后均发出非阻塞通知，重复通知合并。即使多个应用共享任务注册表，通知仍按应用隔离，绑定随 Manager 释放。`internal/compat/taskarchive` 仅保留归档屏障、等待退出及任务移除和恢复发布。构造 Handler 和 Component 不启动后台工作。`server/cron` 仍在启动恢复成功后调度归档处理器，快照、文件暂存恢复流程及 Store 事务保持原有边界。保留 URL、状态码、空列表 `null`、批量部分失败、排序和唤醒时机，旧 HTTP 实现及 legacyhttp 字段已删除。Handler/Component 测试使用 mock。

`POST /api/settings/web-search/test` 已归入 settings 路由与 Handler，`component.Settings.TestWebSearch` 负责表单覆盖、已保存密钥回退、默认模型凭据读取和探测结果组装；`builder/websearch` 适配既有搜索探测协议。空请求体、空代理直连、失败返回 HTTP 200、普通后端 30 秒及 DeepSeek 120 秒超时保持兼容，探测不保存设置或刷新运行状态。原 Server 方法与 legacyhttp 字段已删除；分层测试使用 fake、本地 HTTP 服务及隔离 PostgreSQL。

`/api/agents` 管理接口及配套 `/api/triggers/{id}` 编辑、删除接口已纵向拆分，共 19 条路由。`api/router/agents.go` 注册路由，`api/handler/agents/` 负责协议，`component/agents/` 负责 Agent 校验、提示词校验和预览、配置更新、触发器规则及结果组装；组件接口统一为 `component.Agents`，公开类型位于 `common/dto/agents.go`。已迁移的可见性接口继续使用原 `visibility` 组件。Agent 记录与持久化实现从 `db/config.go` 分离到 `db/agents.go`，由 `db.AgentStore` 和私有实现管理；旧 `DB` 方法仅转发同一实现。此轮保留既有 SQL、提示词版本事务、模型绑定锁顺序及 schema，不变更存储格式。配置更新保持逐项提交和失败时不刷新运行缓存的语义；创建后的提示词初始化、删除后的绑定及触发器清理仍为尽力执行。`internal/compat/agents` 按配置 ID 转发缓存失效与重建调用，缓存和锁仍由原 Server 唯一持有，绑定随其生命周期释放。旧 Agent HTTP 实现、触发器 HTTP 文件及无引用 DTO 已删除。Handler/Component 单测无需数据库；路由和 Store 集成测试使用 `common/tests` 隔离 PostgreSQL，覆盖 HTTP 契约、部分提交和事务回滚。

`/api/tokens/daily`、`/api/tokens/conversations`、`/api/tokens/usage` 三条只读路由已统一迁入 `api/router/tokens.go` → `api/handler/tokens` → `component/tokens`。`component.Tokens` 使用 `common/dto/tokens.go` 的纯值契约，负责默认天数和结果组装；`db.TokenStore` 通过私有实现和 Bun 查询构造器读取任务日统计与会话汇总，借用已初始化的共享连接池，支持请求取消。`component/statisticsquery` 已合并到 `component/statistics`，统一提供命令历史查询和工具调用统计。Token 用量与漏洞的 live + archive 汇总分别由 `component/tokens` 和 `component/exploration` 负责，直接使用 `db.StatisticsStore`、`db.TaskArchiveStore`；组件之间不再依赖 statistics，公开结果使用 `common/dto`。保留 daily 默认 30 天、usage 默认 365 天、UTC 分桶和滚动时间窗口、仅累计 result 记录、空数组、会话 profile 显式 null 与 PostgreSQL 时间字符串；不变更 schema 或归档格式。旧 Server 方法和 legacyhttp 绑定已移除，原数据库查询归并为唯一 TokenStore 实现。Handler/Component 使用生成 mock，数据库集成测试使用隔离 PostgreSQL 验证聚合、时间边界、无结果会话和请求取消。

数据库目录约定：PostgreSQL 连接与 Store 统一保留在根目录 `db/`，属于基础设施层。原 `builder/database/` 已合并回 `db/`。`db/db.go` 统一管理数据库连接：统一 `DB` 内嵌 `Operator{Core bun.IDB}`，持有 Bun 与 pgx 连接池，并提供 `NewDB`、`InitDB`、`GetDB`、`RunInTx` 和 `CloseDB`。保留 `*sql.DB` 访问入口兼容现有 SQL；两种访问方式共享同一个 pgx 池。`Open`、schema 和 seed 位于 `db/schema.go`，`Open` 调用 `NewDB` 后执行原有初始化。证据 Store 直接借用同一 `DB`，不再建立 Bun 适配包装。任务分类已按同一模式迁移为 `db.TaskCategoryStore`：接口 + `taskCategoryStoreImpl` + `NewTaskCategoryStoreWithDB`，查询与事务统一通过 Bun 构造器（`NewSelect`/`NewInsert`/`NewUpdate`/`NewDelete`/`RunInTx`）实现，不再直接拼接 SQL。

数据库生命周期已从 `Manager` 移交给 `cmd/artex`，采用连接初始化、数据库迁移、业务恢复分阶段启动：入口调用无参 `db.InitDB()`，由数据库包内部解析 DSN、使用 `slog` 记录配置来源并创建连接，再显式调用 `db.MigrateDB` 执行现有 schema、seed 及录制／用量表的尽力初始化；迁移成功后 `GetDB` 才能获取共享实例，失败关闭待发布连接并允许重试，同配置重复初始化和迁移直接复用。入口随后调用 `server/startup.RecoverInterruptedRetests`，通过 `db.NewFindingRetestStore` 借用共享连接完成原有重启恢复；启动调用归应用生命周期，原子更新归 Store，普通组件和 Store 构造不触发恢复。`NewManager` 仅调用 `GetDB`，未初始化或未完成迁移时返回 `ErrDBUninitialized`；构造失败和 `Manager.Close` 均不关闭共享池。入口在更新任务和 Manager 资源清理后调用 `CloseDB`，未完成迁移的连接也由它释放。组件现已统一调用 `db.NewXxxStore()` 构造 Store，由 Store 内部通过 `db.GetDB()` 借用已发布的连接；组件不获取或传递 `*db.DB`，`internal/compat/database` 及 Server 的数据库注册／释放逻辑已删除；数据库获取不再需要 `Config.RuntimeID`，其余业务运行状态仍沿用各自绑定。未初始化或未完成迁移时，组件保留既有不可用响应及只读空结果，不隐式初始化连接。任务持久化与内存发布的顺序保持原有语义。跨层集成测试通过 `common/tests.InitSharedTestDB` 在独立 PostgreSQL 容器上显式初始化、迁移共享连接，使用 `Setenv` 禁止并行测试或并行父测试调用，不替换已有共享池，清理时先退出运行资源再关闭连接；Store 测试继续使用独立连接，组件单元测试继续使用同包 mock/fake Store。启动测试覆盖分阶段发布、失败重试、连接所有权，以及数据库初始化和重复 Store 构造不会执行业务恢复。

应用启动按执行方式拆分：`server/startup` 承接复测与旁路请求的重启恢复、默认提示词与 Python 配置播种，以及归档恢复步骤的顺序和失败门禁；归档文件打包、解包、暂存日志、回滚、提交及中断恢复已迁至 `builder/file/taskarchive`；Server 暂保留跨数据库、证据、流量与文件的业务编排。`server/cron.Manager` 管理应用级后台任务，按名称防止重复启动，统一取消并等待退出；技能同步、调度与通知轮询、旁路快照、归档、MCP 发现、证据清理和日志持久化接入同一生命周期。具体后台任务的启动、频率和取消／等待入口统一位于 `server/cron`：调度、通知、归档、快照、技能轮询、证据清理、MCP 发现、日志持久化、代理监听及更新维护各有命名入口。通知的单次投递已迁至 `component/notify`，通过 `db.NotificationDeliveryStore` 复用原有领取和状态转换查询；`internal/notifyruntime` 持有按应用身份共享的渠道限流桶及锁，组件构造只获取已发布状态，退出时随资源绑定释放。`cron.StartNotifier` 构造投递组件并串行调用 `DeliverPending`。触发器单次业务处理暂留 `server/trigger_dispatch.go`，通过回调接入 cron，不再自行运行循环。`cron.Manager.Submit` 跟踪每次临时后台操作，模型健康状态写入与按需并发协调不再裸起 goroutine；关闭时拒绝新提交并等待已接收操作完成。技能组件提供单次 `Poll` 和 `Stop`，轮询退出会取消并等待已准入的 Git 同步。代理监听先停止并等待，录制存储随后由资源所有者关闭。日志和更新运行模块继续唯一持有各自队列、状态和工作句柄，cron 接管其启动和停止；聊天、单任务执行及请求内协程继续跟随相应业务运行生命周期。迁移期间由 `server.Manager` 持有 cron 管理器，`Close` 先释放自身锁，再停止后台任务和释放绑定，最后由入口关闭共享数据库。任务注册表由独立运行模块管理；业务编排和任务级执行句柄继续逐步收敛至组件及其运行模块，不由 cron 承担。

任务删除时的工作目录与 transcript 暂存、提交和回滚已迁至 `builder/file/task`；`component/tasks.NewDeletion` 维持文件暂存、流量准备、数据库提交、最终清理及失败逆序恢复的既有顺序。文件边界测试随实现迁移，跨数据库与流量回滚测试继续留在 Server。重复的资产 Store、MCP 连接／启动和证据预览转发已清除；通知和 MCP 后台入口复用同一配置身份。Manager 的资源释放列表统一命名为 `resourceReleases`，关闭标记为 `closed`，不再沿用仅描述旁路请求的字段名。

内存任务注册表已迁入 `internal/runtime/task.Registry`，统一拥有任务索引、当前选中任务、注册表读写锁、状态提交顺序锁和企业关联变更顺序锁。生产 `NewManager` 借用 `taskruntime.Get()` 的进程级实例；重复获取不清空任务或改变选中项，测试使用独立 Registry，不替换共享实例。旧 `Task` 暂通过提供任务 ID 和企业关联字段同步更新的窄 `Handle` 接口登记，`server/task_registry.go` 仅承接类型与锁内字段更新适配；运行模块不导入 server、Component、Store 或 HTTP。读写回调封装注册表的临界区，保留数据库提交后发布内存状态、批量分类更新、企业解绑、删除后的来源清理和选中项回退语义。Manager 的原 `mu` 只保护设置和资源绑定，不再保护任务集合。Task 内部业务字段与锁、通知通道，以及 Engine 的执行句柄和取消机制仍在原模块，后续单独拆分。

任务持久化已拆为 `db.TaskStore` 接口与私有 `taskStoreImpl`，定义集中于 `db/tasks.go`，通过 `NewTaskStoreWithDB` 借用连接。接口仅保留业务使用的 17 个方法，来源任务 ID 和公司 ID 查询作为私有方法；测试使用实际业务入口，不再保留仅供测试使用的兼容接口。任务查询和更新通过 Bun 模型映射，列表保持批量加载；创建、状态更新、模型链和删除统一通过 Bun 执行，事务复用 `DB.RunInTx`，回调内统一使用 `op.Core`，保留事务边界与锁顺序，共用 PostgreSQL 连接池。Manager 原有的准入、暂停和入队 SQL 也归 Store，Manager 暂保留业务校验和提交后的内存同步，通过 taskruntime 的顺序锁完成串行发布。不涉及物理分库或数据迁移，分类、模板、归档和资产持久化保持各自边界。

任务创建的来源关联、企业关联、模型链和拦截规则插入函数统一位于 `db/tasks.go`，级联删除位于 `db/task_delete.go`。TaskStore 负责事务编排，内部函数接收当前事务执行器，保留锁顺序、企业资产触发器执行顺序和删除准备回调的位置。`db/task_scope.go` 集中定义 `TaskScope` 模型、`TaskScopeStore` 接口与私有 `taskScopeStoreImpl`，通过 `NewTaskScopeStore` / `NewTaskScopeStoreWithDB` 借用连接，负责范围记录的幂等插入、列表、直接来源列表和按任务删除；任务创建时的企业范围批量插入也由该实现承接。AssetStore 原有范围入口、输入归一化及事务适配集中于 `db/asset_scope.go`，范围读写转交此 Store；覆盖度及未测资产查询位于 `db/task_coverage.go`，覆盖图数据组装位于 `db/task_coverage_graph.go`，直接来源上下文查询继续保留在 `db/task_assets_context.go`。此轮仅按文件职责拆分，范围输入处理仍由 AssetStore 承接，尚未迁入业务组件。内部查询兼容 Bun 事务及旧资产写入使用的 `*sql.Tx`，不另开事务。任务创建辅助函数、范围 Store 的读写和级联资产删除使用 Bun 查询构造器，保留集合操作及事务锁语义；表锁和其他尚未迁移的资产查询仍保留原生 SQL。

资产持久化采用 `db.AssetStore` 接口与私有 `assetStoreImpl`，接口、实现结构及构造函数集中于 `db/assets.go`，各职责文件的方法统一由私有实现承接。`NewAssetStore` / `NewAssetStoreWithDB` 借用共享或指定连接，既有 `DB.Assets()` 也返回接口；Manager、agent、enrich 和 server 调用方持有接口，不依赖实现类型。现有公开方法保持可用，事务内部的资产写入和范围写入继续复用同一个 `*sql.Tx`，锁顺序、SQL 和表结构保持不变。

任务模板通过 `db.TaskTemplateStore` 接口与私有 `taskTemplateStoreImpl` 管理，定义和实现集中于 `db/task_templates.go`，测试对应 `db/task_templates_test.go`。`NewTaskTemplateStore` / `NewTaskTemplateStoreWithDB` 借用连接，`component/tasktemplate` 内部创建模板 Store，模板接口通过组件完成读写。继续使用 `task_templates` 表，通过 Bun 模型与查询构造器完成 CRUD，保留名称唯一性、字段校验和原子 PATCH 行为；PATCH 仅更新显式提供的列，JSONB 规则由 Bun 编解码。模板 Store 测试使用 `db_test` 包及 `common/tests.InitTestDB(t)`，由 testcontainers 创建独立 PostgreSQL 并初始化 schema，不调用 `testDSN` 或读取业务数据库配置；连接层测试使用不初始化业务表的 `InitRawTestDB(t)`。

`/api/exploration` 的 10 个核心只读接口已纵向拆分：`frontier`、`intents`、`graph`、`nodes`、`activity`、`activity/history`、`activity/stream`、`activity/{seq}`、`tokens`、`main-sessions`。路由位于 `api/router/exploration.go`，协议处理位于 `api/handler/exploration/`，业务查询、关联任务历史过滤和 DTO 组装位于 `component/exploration/`，公开接口统一为 `component.Exploration`，纯值类型位于 `common/dto/exploration.go`。`db.ExplorationStore` 统一查询、图写入与会话存储接口，私有 `explorationStore` 是唯一实现；`DB.Exploration` 和 `NewExplorationStoreWithDB` 均借用共享连接池，不改变 SQL、schema 或持久化格式。`DirectSources()` 每次从数据库解析来源关系，只返回 `[]TaskSource`；需要读取来源数据时，使用其 `ExplorationID` 调用 `ForExploration` 获取同池句柄。不再保留来源信息与 Store 的组合结构、单独的查询接口或会话包装。`component/exploration` 通过 `internal/runtime/task.TaskRegistry` 直接读取已绑定的任务注册表。空 ID 和 `active` 解析为当前任务，其他 ID 精确匹配。每次查询只选取一次任务句柄，释放注册表读锁后读取包含来源任务 ID 副本的快照。迁移期 `internal/compat/exploration` 仍转发 Broadcaster 订阅、finding 后续任务操作及复测会话启动，绑定随 Manager 生命周期释放。SSE 保持先订阅后补读、重连游标优先和事件去重。`findings` 的列表、分组、资产树、统计、详情、血缘、编辑删除、导出、复测历史及流量证据接口也已归入同一 `exploration` 包。`component.ExplorationFindings` 定义记录管理契约，`db.FindingStore` 复用原有数据库原子操作；PATCH 仍按原字段顺序校验和提交。ZIP 构建和正文预览统一由 `builder/file/finding.Store` 承担；`internal/explorationruntime` 管理可寻址下载句柄、请求取消和临时目录清理，保留 Range 下载。`server` 中对应 HTTP 实现、ZIP 实现及无引用 DTO 转换已移除。深化探测（`POST /api/exploration/findings/{id}/deepen`）和启动复测（`POST .../retests`）已迁入同一 Handler → Component 路径：校验、审计内容、admission 失败回滚与复测配置检查位于 `component/exploration`，`component.ExplorationFindingActions` 定义入口；`db.FindingRetestStore` 承接查找记录、Agent/工具配置和原子复测创建；任务图写入、执行门、准入、广播与会话启动仍由 `internal/compat/exploration` 的 `TaskWork` / 运行时绑定转发，未复制业务规则。新建主会话接口 `POST /api/exploration/main-session/new` 也已归入同一 Handler → Component 路径，通过统一 Store 创建会话；删除中状态由 `TaskReader.IsDeleting` 读取，保留响应和时间格式。

根目录 `evidence/` 已拆除。正文哈希、校验、持久写入、复制、安装、文件清理及报告文件打包统一由 `builder/file/finding.Store` 承担；`builder/store/traffic` 继续承接既有 SQLite／文件混合存储适配。`component/exploration` 统一证据记录、绑定、导出冻结及归档恢复编排，公开共享接口为 `component.FindingEvidence`，跨组件使用 `common/dto` 值类型；PostgreSQL 元数据、事务、约束及 advisory lock 仍由 `db.EvidenceStore` 管理。旧 Agent／归档调用暂经 `internal/compat/findingevidence` 转发与类型转换，无重复业务实现。证据清理任务已从 `internal/evidenceruntime` 迁入 `server/cron/evidence.go`，由 `cron.Manager.StartEvidenceGC` 启动去重，关闭时取消并等待后再释放共享资源；构造组件不启动 GC。证据数据目录、哈希、归档格式、锁顺序、提交顺序和 24 小时清理宽限期保持兼容。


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

## 2 ARTEX 当前结构与问题

以下规模以当前工作区 Go 非测试文件统计，包含注释和空行，用于识别拆分重点。

| 模块 | 当前规模 | 职责与耦合 |
| --- | --- | --- |
| `server` | 56 个文件，约 2.5 万行 | HTTP、业务处理、运行状态、资源管理和依赖组装集中在同一包 |
| `db` | 49 个文件，约 2 万行 | 连接、schema、SQL、业务规则和大量业务类型集中在同一包 |
| `agent` | 28 个文件，约 7400 行 | 执行模块直接引用数据库等具体依赖 |
| `traffic` | 3 个文件，约 2500 行 | 代理、SQLite、正文存储和归档共享包边界 |
| `component/skillsync` | Git 用例与快照校验，内部构造客户端 | 运行状态及同步生命周期已由 `internal/skillsyncruntime` 管理 |

### 2.1 Server 承担多个层次的职责

[`server/server.go`](server/server.go) 同时包含路由、处理函数、依赖初始化及多类运行状态。`Server` 持有 `Manager`、`Engine`、配置、模型客户端缓存和会话状态等对象。初始化一个 HTTP 测试往往同时引入数据库及其他服务。

[`server/manager.go`](server/manager.go) 的 `Manager` 同时持有 PostgreSQL、资产 Store、流量服务和任务注册表。`Task` 同时包含 JSON 字段、数据库 Store、锁和通知通道，导致 API 数据与运行对象共用一个类型。

### 2.2 业务规则跨层分散

[`server/task_categories.go`](server/task_categories.go) 既解析 JSON，又校验分类名称规则，并直接调用数据库或 Manager。对应的 [`db/task_categories.go`](db/task_categories.go) 又执行名称规范化、业务校验和 SQL 操作。规则归属不清，其他入口复用时容易重复实现。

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
| `component` | Builder 构造函数与接口、公共契约、运行模块的窄单例入口 | 依赖 API、HTTP 类型或可任意获取所有服务的全局容器 |
| `builder`、`db` | 标准库、外部 SDK、公共契约及必要的底层实现 | 引用 Component、API 或运行管理模块 |
| `common`、`config` | 标准库及少量必要的基础依赖 | 引用上层业务实现；公共类型和契约不能打开连接或启动 goroutine |
| `cmd/artex` | 共享资源初始化入口、Router、HTTP 服务及生命周期入口 | 承载业务规则、逐层传递 Store 和客户端 |
| `_mocks`、`internal/testutil` | 测试所需接口与辅助设施 | 被生产代码导入 |

同层组件协作必须显式声明，避免双向引用。一个用例确实跨越多个业务域时，由拥有该用例的组件协调多个窄接口；不能新增一个包含所有依赖的 `Manager` 替代品。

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

以分类功能为例，根 `component` 包声明分类接口，`component/taskcategory` 实现分类查询、创建、改名、删除和归类规则；`api/handler/taskcategory` 只持有它需要的组件接口。复杂功能可以拆分读写接口，不要求每个类型都机械地配一个接口。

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

路由注册已提取到 `api/router`，包括旁问和流量证据子路由、API 与前端分流；CORS 位于 `api/middleware`。迁移期保留 `Server.Handler()` 入口，通过 `internal/compat/legacyhttp.Handlers` 将旧 HTTP 方法绑定给 `router.NewLegacy`，不向路由包暴露完整 Server / Manager。静态资源暂留原处，资源初始化和后台生命周期保持原样。后续按业务迁移时，由 Router 内部创建对应 Handler，并删除相应兼容字段；全部迁移后删除 `NewLegacy` 和兼容入口。新 Handler 不沿用这套临时注入方式。

认证的四条 `/api/auth/` 路由已迁入 `api/handler/auth`，由 Router 构造 Handler，再由 Handler 构造 `component/auth`。组件通过 `db.AuthStore` 处理密码读取、首次初始化和修改；Store 复用 settings 的 Bun 查询与唯一键约束，不变更 schema。初始化保留读检查先于 JSON 解码的顺序，最终写入使用 `ON CONFLICT DO NOTHING`，读取失败仍返回 503。JWT 签发、校验和密钥文件迁移位于 `builder/jwt`，token 提取与请求鉴权位于 `api/middleware`。签名密钥仍由现有启动入口加载一次，以纯值传入 Router、Handler 和 Component；重复构造不会读写密钥文件或新建连接池。原 Server 认证方法与兼容 Handler 字段已删除，HTTP 路径、错误消息、token 来源优先级和会话有效期保持不变。

旁问整组 HTTP 处理已提取到 `api/handler/siderequest`，Router 内部创建 Handler 并逐条注册路由。Handler 使用 `siderequest.New(cfg *config.Config)`，内部调用 `component/siderequest.New(cfg)`；两层构造函数均只接收配置，不注入 Component、context 或工厂。Handler 通过 `component.SideRequest` 调用用例，只负责路径与查询参数、32 KiB 请求体限制、JSON 和 SSE；共享纯值类型位于 `common/dto`，原 `sidequestion` 类型使用别名保持调用及存储格式兼容。

业务用例暂留 `server/side_requests.go`，状态、锁与后台生命周期仍由原 Server 管理。启动组装 HTTP 入口时，Server 一次性向 `internal/compat/siderequest` 发布专用绑定；纯值 `Config.RuntimeID` 标识该运行实例，不写入配置文件，也不承载服务或函数。Component 构造函数内部获取这份已发布的用例，Handler 内部获取对应的 SSE 生命周期 context。重复构造不重新初始化共享状态或启动后台任务，未发布的实例会返回构造错误；Manager 关闭数据库前移除其绑定。不同实例互不覆盖，测试无需替换全局单例。后续迁移用例与运行模块时替换 Component 构造函数内部的兼容获取逻辑，并删除这份专用绑定；Handler 的配置式构造入口不再变化。

会话聊天的 10 条 `/api/conversations` 路由已迁入 `api/handler/conversation`，Router 内部构造 Handler，Handler 内部构造 `component/conversation`。组件负责会话校验、批量删除编排、消息分页结果和发送前持久化，通过 `db.ConversationStore` 复用已有事务及查询，不变更 schema。公开类型位于 `common/dto`；原 HTTP 绑定及旧测试转发方法已删除，相关测试直接调用新 Handler。

会话执行器仍与任务聊天、触发队列共用 Server 的锁、运行标记和取消函数。`internal/compat/conversation` 仅发布状态快照、运行准入、取消、模型及引用解析、启动执行等窄操作，不保存第二份状态；运行绑定由 Manager 注册和释放，数据库连接则由应用入口独立管理。完成聊天执行器迁移后删除该适配器；不迁移触发队列或修改调度规则。组件通过 `db.NewConversationStore()` 创建 Store，由 Store 内部获取已初始化的共享连接，不再依赖数据库兼容绑定。

`/api/llm` 的 17 条路由已迁入 `api/handler/llm`，在 `api/router/llm.go` 集中注册：当前配置读写、连接测试、模型列表、Profile 管理、重试策略、轮询状态与重置、调用记录查询和删除。Handler 内部创建 `component/llm`，组件负责配置规范化、密钥来源优先级、业务错误分类、结果组装和写入后的状态发布；公开入参及结果位于 `common/dto`。旧 Server HTTP 方法、Profile 响应转换和 `legacyhttp` 绑定已删除。

`db.LLMStore` 使用既有共享连接，复用已有 Profile 删除事务、引用锁及调用记录查询，不修改 schema 或存储格式。`builder/llm/client` 负责配置解析、Provider 创建、限流参数、配额错误识别、会话头及原始报文捕获传输、模型列表 HTTP 协议和连接探测。原 `agent/provider.go` 的协议实现及测试已迁入，Builder 不再依赖 `agent`；Agent 仅保留会话压缩配置组装。Provider 缓存、共享限流器、熔断 Registry 和任务运行状态仍由原运行模块持有；`internal/compat/llm` 只转发状态快照、缓存失效、热加载、熔断重置和任务同步等窄操作，不保存第二份状态，不启动后台任务。绑定按 RuntimeID 注册一次，在连接池关闭前释放；运行模块迁移后删除此适配器。保留持久化成功后再发布内存状态的顺序，以及 Profile 删除时先同步任务、再重载激活配置的顺序。

该组路由保留字符串查询 ID／数字写入 ID、空密钥更新、缺省流式模式、连接测试失败返回 HTTP 200、调用记录列表空数组和任务筛选列表 `null` 等契约。Handler 和组件测试无需 PostgreSQL 或完整 Server；模型客户端使用本地 HTTP 服务；Store 契约及删除并发测试使用 `common/tests` 的隔离 PostgreSQL 容器。Mock 配置沿用 `.mockery.yaml`，本次使用 mockery v3.8.0 生成。

调用录制和常开用量计量由根目录 `llmrec` 迁入 `builder/llm/record`，原始报文捕获随录制包迁移，协议和记录格式保持不变；相关数据库测试改用隔离容器，原 Server 中的原始报文集成测试迁入客户端包，不再构造 Manager。模型轮询适配器由根目录 `llmpool` 迁到 `builder/llm/pool`。`Pool` 按绑定及配置构建，不是全局单例；应用启动时由运行所有者创建并共享一份 `Registry`，其中的熔断状态按 Profile ID 隔离，多个 Pool 和重建后的 Pool 复用它。Builder 不新增隐式全局 Registry，测试及独立运行所有者仍能隔离。Provider 缓存和限流器继续由原运行所有者管理，本次不改变轮询、重试和任务调度行为。

`/api/assets` 的查询、分类统计、批量写入和删除四条路由已迁入 `api/handler/asset`，在 `api/router/assets.go` 注册。Handler 仅处理查询参数、JSON 和错误到 HTTP 的映射；`component/asset` 负责分页、筛选优先级、DSL 校验、批量写入编排及结果转换，复用 `db.AssetStore` 的既有查询和逐项事务。保留部分成功、来源标记的尽力写入、空数组与 `null` 等契约，不变更 schema 或存储格式。通过 `db.NewAssetStore()` 创建 Store，内部获取已初始化的共享连接，构造不连接数据库或启动后台任务。旧 Server HTTP 实现和兼容绑定已删除，协议和业务测试使用 mock，无需完整 Server 或业务数据库。

`/api/companies` 的列表、创建、详情、删除、范围更新和重新归属六条路由已迁入 `api/handler/company`，由 `api/router/companies.go` 注册。`component.Company` 统一业务接口，`component/company` 负责名称校验、范围输入长度检查、结果 DTO 转换、错误分类和提交后的警告组装；`db.CompanyStore` 改为接口、私有实现及借用共享连接的构造函数，保留现有原子写入、归属查询和 advisory lock。范围分类、规范化及部分有效规则的存储处理仍复用既有 DB 实现，后续按调用方逐步迁移。兼容字符串／结构化范围输入的 JSON 解码按当前约定先放在 `common/dto.CompanyScopeInputs`，企业与任务资产登记共用。

企业删除由组件调用 Store，通过 `internal/runtime/task.Registry.CommitCompanyDeletion` 持有注册表自身的企业关联锁，先提交数据库，再清理实时任务的企业关联；与任务创建共用同一临界区，提交失败不发布内存状态。`component/company` 通过应用身份获取共享任务状态的注册表视图，不再经 Server / Manager 回调，`internal/compat/company` 和 `Manager.commitCompanyDeletion` 已删除。Server 只绑定现有 Registry，绑定随 Manager 释放；重复获取不清空任务，旧释放函数不能删除后来重新建立的绑定。Task 的窄适配仅在其原生命周期锁内更新企业 ID 字段，不承载删除编排。旧 Server 企业 HTTP 实现和路由绑定已删除；保留 2 MiB 创建／范围请求限制、删除可选正文、错误优先级、状态码、空数组与 `null`。协议及组件测试使用 mock，企业 Store 和 HTTP 集成测试使用隔离 PostgreSQL 容器，覆盖唯一约束、回滚、归属和并发锁。

`/api/mcp` 的列表、保存、删除、缓存工具查询和刷新五条路由已迁入 `api/handler/mcp`，由 `api/router/mcp.go` 注册。`component.MCP` 使用 `common/dto` 值类型，`component/mcp` 负责保存后发现、手动刷新、启动补全和缓存编排。`db.MCPStore` 集中在 `db/mcp.go`，采用接口、私有实现和共享连接构造函数，以 Bun 构造器执行配置查询及事务；原 DB 方法只转发。缓存替换与删除可见性／服务记录分别保持原有原子事务，schema、缓存格式和数据库错误状态不变。

`builder/mcpclient` 使用工厂模式：统一的 `Factory` 由 `NewFactory` 创建，`Factory.Connect(ctx, 配置)` 按 stdio、HTTP 或 SSE 创建通用 `Client`（提供 `Tools` 和 `Close`），`Factory.ConnectScopeSentry(ctx, 配置)` 创建带有项目、任务和资产查询接口的 `ScopeSentryClient`。组件在工具列表持久化后关闭客户端，失败路径也释放连接；不另设 Session 或 Connection 包装。新增且启用的服务才在保存后自动发现，失败仅记日志；更新不自动重连，手动刷新保留 45 秒超时及 502 错误。工具查询的空数组和刷新后尽力读取的 `null` 行为均保留。启动补全仍由 Server 生命周期入口调用一次并串行执行，每个服务限时 90 秒；退出时取消并等待发现结束后再关闭数据库。Handler／组件使用 mock，工厂使用本地 HTTP、SSE 和 stdio 服务测试，Store 及 HTTP／退出清理集成测试使用隔离 PostgreSQL 容器。

`/api/sync/scopesentry` 的状态、数据源配置、项目列表、任务列表和同步五条路由已迁入 `api/handler/assetsync`，由 `api/router/sync.go` 注册。`component.AssetSync` 使用 `common/dto` 值类型；`component/assetsync` 负责配置、同步校验、分页上限、资产映射、公司范围及导入后的归属重算，复用现有 `MCPStore`、`AssetStore` 和 `CompanyStore`，不修改 schema 或存储格式。启用的数据源配置保存后复用 MCP 组件的 `Discover` 方法缓存工具，保留 30 秒超时及失败不影响保存的行为。

`builder/mcpclient/scopesentry.go` 封装 ScopeSentry HTTP MCP 参数和响应解析，与通用 MCP 客户端共用包内 HTTP/SSE 传输实现（原根目录 `mcphttp` 已合入）。组件初始化时创建同一个 `Factory` 类型，请求读取最新数据源配置后通过 `Factory.ConnectScopeSentry` 创建独立 `ScopeSentryClient`；一次同步的项目及分页共用该客户端，结束或失败时关闭。重复构造不建立连接或启动后台任务。保留状态探测 12 秒、列表查询 60 秒、同步 10 分钟超时、每目标每类型 5000 条上限、逐项写入及部分成功、空数组与 `null` 契约。旧 Server 同步实现和路由绑定已删除；协议和业务测试使用 mock，客户端测试使用本地 MCP 服务，HTTP 集成测试使用隔离 PostgreSQL 容器验证缓存、入库、归属和连接释放。

`/api/workspace` 的目录列表、文件读取、文本写入、创建目录、删除、下载和上传七条路由已迁入 `api/handler/workspace`，由 `api/router/workspace.go` 注册。`component.Workspace` 使用 `common/dto` 纯值类型，`component/workspace` 负责路径规范化、根目录操作限制、目录优先排序、文本识别及结果组装，`builder/file/workspace` 封装本地文件访问，不依赖数据库。Router 接收原 Manager 已解析的工作目录值，内部创建 Handler、组件和 Store；重复构造不修改目录或启动后台任务。旧 `server/workspace.go` 及 legacy HTTP 绑定已删除。

该组路由保留认证、状态码和错误消息、空目录 `entries: []`、毫秒时间戳、2 MiB 内联读取阈值、512 MiB 上传请求限制及顺序覆盖和部分成功语义。下载仍使用 `http.ServeFile`，保留 Range、HEAD、条件请求和附件文件名编码。上传的 multipart 解码及请求临时文件由 Handler 管理，经临时文件路径值交给组件保存，并在成功或失败后清理。Handler／组件使用生成 mock，文件 Store 和跨层 HTTP 测试使用临时目录，无需 PostgreSQL 或完整 Server。

可见性六条路由已迁入 `api/handler/visibility`，由 `api/router/visibility.go` 注册：`GET/PUT /api/agents/{key}/visibility`、`GET /api/visibility/mcp/{id}`、`POST /api/visibility/mcp/toggle`、`GET /api/visibility/skill/{name}` 和 `POST /api/visibility/skill/toggle`。当前版本固定 MCP 和 Skill 路径，不使用通用 `{kind}`；前端 MCP 写请求移到固定路径并移除正文中的 `kind`。Handler 负责路径与 JSON 解码，`component.Visibility`／`component/visibility` 负责 Agent 存在性检查、业务结果组装和批量写入编排，公开值类型放在 `common/dto/visibility.go`。

`db.VisibilityStore` 在 `db/visibility.go` 中使用共享 Bun 连接池执行查询和原子替换，原 DB 方法只转发；旧 Server 可见性 HTTP 方法、字符串 ID 转换函数和 legacy HTTP 绑定已删除。保留两个关联表及约束、字符串 Agent ID／数字 MCP ID／字符串 Skill 名称、资源查询空数组与 Agent 查询的 `mcp: null`／`skill: []`、可用性和 Agent 检查先于请求解码、Agent 侧尽力读取、先提交 MCP 再提交 Skill 的部分成功语义，以及 Git 管理的 Skill 仍可配置可见性。构造不启动后台任务或重置共享状态。Handler／组件使用生成 mock；Store 和跨层 HTTP 测试使用隔离 PostgreSQL 容器，覆盖并发幂等授权、失败回滚、取消、约束和共享池复用。

`/api/logs` 的近期查询、历史分页和 SSE 三条路由已迁入 `api/handler/logs`，由 `api/router/logs.go` 注册。`component/logs` 通过 `db.LogStore` 读取历史，通过 `internal/logruntime` 访问进程级日志环、订阅和游标；公开接口只传值类型，通道及锁由运行模块共同持有。标准日志捕获由 `cmd/artex` 显式启动，异步持久化由 `cron.Manager.StartLogPersistence` 启用一次，应用关闭数据库前由 cron 取消并等待写入者退出。订阅广播与关闭使用同一把锁，避免并发取消时向已关闭通道发送。保留近期空结果 `null`、历史空数组、分页边界、RFC3339 时间、SSE 回放和 20 秒心跳；流式退出释放订阅。协议、组件和运行模块测试覆盖取消、关闭及并发，Store 测试使用隔离 PostgreSQL 容器。

`/api/traffic` 的列表、主机统计、三种删除、详情和正文下载七条路由已迁入 `api/handler/traffic`，由 `api/router/traffic.go` 注册。`component/traffic` 负责参数校验、结果组装和错误分类，`builder/store/traffic` 借用现有录制器的 SQLite 连接、文件操作与写锁，不再打开代理或数据库。`internal/compat/traffic` 仅转发原资源和捕获开关／代理状态，绑定随原 HTTP runtime 释放；录制器整体生命周期迁移后删除此适配。保留查询错误尽力返回、分页回显、禁用与空列表的不同响应、子串删除／批量精确删除、暂存文件后提交数据库再清理的原有顺序及空间回收行为。下载先打开文件，再由 `internal/trafficruntime` 持有句柄并以固定上限分块读取；Handler 只处理头部和传输，完成、断连或取消均释放文件。临时 SQLite／文件集成测试覆盖全部路由以及正文文件删除后已打开的下载仍可读完，原存储删除回滚和并发录制测试继续验证共享实现。

`component` 根包的公开接口统一收敛到 `component/interface.go`，业务实现保留在各自子包，根包不导入实现子包。

`GET/PUT /api/settings` 已迁入 `api/handler/settings` 和 `component/settings`。Handler 负责 JSON 与 HTTP 错误映射，组件负责默认值、校验、部分更新、密钥存在标志及配置写入编排。`db.SettingsStore` 的接口、私有实现和旧 DB 方法的兼容转发统一放在 `db/settings.go`，使用共享 Bun 连接池，不修改 schema。保留逐项写入及部分失败、每次持久化后发布对应缓存、轮询配置更新后失效模型缓存、最后重载模型的顺序；任务并发配置写入后仍由运行时异步协调。

旧 Settings HTTP 方法、响应组装、辅助函数和 Manager 中九个配置写入方法已删除。`internal/compat/settings` 仅转发缓存快照、状态发布及运行时副作用，`server/settings_runtime.go` 保留现有状态和锁的所有权，不保存第二份状态。绑定随 HTTP 运行实例注册，并在数据库关闭前释放。Handler 与组件使用 mock/fake 测试；SettingsStore 的读写、并发 upsert、部分提交和重复构造使用隔离 PostgreSQL 容器验证。

`/api/intercept` 的 17 条路由及原根目录 `intercept/` 的规则匹配、模型兜底、审查输入、人工审批与审计策略已统一到 `component/intercept`。HTTP 入口在 `api/handler/intercept`；`guard` 仅通过 `component.InterceptPolicy.Check` 执行检查并适配工具钩子的阻止响应。共享 DTO 位于 `common/dto/intercept.go`；数据库记录、查询和原子审批更新通过 `db/intercept.go` 内的 `InterceptStore` 访问，保持原 schema、状态码、JSON 和配置格式。

`/api/asset-intercept` 的五条全局资产规则路由也统一由 `api/handler/intercept` 承接，在 `asset_rules.go` 中实现。Handler 内部构造 `component/intercept.NewAssetRules`，通过 `component.AssetIntercept` 窄接口调用；组件负责规则校验与 DTO 转换，`db.AssetInterceptStore` 使用共享 Bun 执行器完成持久化。旧 `server/asset_intercept.go` 与 HTTP 转发字段已删除；既有规则读取入口只转发至同一 Store。任务级规则继续复用组件中的 `NormalizeAssetRule`，匹配与执行判定保持不变。保留空列表、内置规则排序及可编辑性、缺失记录的原有响应和数据库时间戳，不修改 schema，也不新增缓存或后台任务。Handler／Component 使用生成 mock 测试，Store 使用隔离 PostgreSQL 容器验证查询、约束、事务回滚与取消语义。

`internal/interceptruntime` 唯一持有规则／工具缓存及锁、待审批通道，以及每轮调用的关联追踪状态。组件只获取已发布的运行实例，构造不重置状态或启动后台任务。现有 Manager 暂时负责启动发布和退出释放，HTTP 绑定复用同一份状态；数据库提交后再失效缓存／通知等待者，保留插入与通道注册之间的回读，以及取消、超时竞争与结果关联语义。裁判模型选择、裁决解析和失败策略由 Component 负责；Component 通过 `builder/llm/client.ReviewClient` 发起单次模型请求，Builder 负责请求序列化、流式文本收集及 `judge` 用量标记。Server 只发布按配置 ID 查找已有 Provider 的入口，保留原有缓存、限流和健康状态；Builder 不反向引用 Server 或运行模块。旧 `intercept/` 与 `internal/compat/intercept` 转发层已移除。测试按层隔离：Handler 使用 mock Component，裁判业务使用 mock Store 和 mock ReviewClient，Builder 使用 fake Provider；不启动完整 Server 或串联跨层调用。数据库查询、约束和事务单独使用隔离 PostgreSQL 容器验证。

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

若出现确实跨多个 Store 的单库事务，再在 `db` 包提供窄的事务协调接口。事务对象不暴露到 API 或 Component；不预先引入覆盖所有模块的通用 Unit of Work。

数据库提交、内存状态发布和文件操作分别属于不同一致性边界。重构必须保留已有的顺序约束、失败处理和清理行为，不能把跨存储操作描述成一个 PostgreSQL 事务就能解决。

### 7.2 初始化与 schema

当前 `db.Open` 同时负责连接、schema 应用和初始化数据。目标将连接、迁移、seed 分为显式步骤，由 `cmd/artex` 的启动流程按序执行；初始化失败应返回错误并清理已创建资源。

第一轮继续使用现有 `schema.sql`、迁移锁和 seed 逻辑。拆包不同时变更表结构或更换迁移框架，以便通过原有集成测试比较迁移前后的结果。

### 7.3 文件与构建兼容

数据目录、正文位置、归档格式、配置字段和环境变量保持兼容。尤其需要检查 `go:embed schema.sql`、`embedui` 及前端产物复制路径。移动 `server/webui` 时同时修改 `build.sh`、Docker 构建和 Release workflow，避免普通编译通过而发布构建失败。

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

## 9 首轮版本查询与后续分类样板

### 9.0 版本查询与自动更新

版本查询及关联的自动更新功能保留现有入口，并已按业务切片完成 `/api/update` 四条路由的分层迁移。

`api/router` 创建 `api/handler/update`，Handler 内部创建 `component/update`。Component 负责版本校验、读取当前代理与启动结果、编排更新及回滚；通过 `builder/updateclient.Installer` 复用 `selfupdate` 的下载、校验、暂存与回滚协议。HTTP 状态码、JSON 字段、SSE 进度与心跳格式保持兼容。

`component/release.New()` 仍通过 `sync.OnceValue` 返回进程级共享发布缓存，并内部创建 `builder/updateclient.NewClient()`。检查更新和执行更新复用这份缓存，保留成功缓存、失败缓存、强制刷新与取消语义。原 `api/handler/updatecheck` 与 `server/update.go` 已删除，不保留重复实现。

`internal/updateruntime` 唯一持有升级互斥、进度快照、订阅通道、后台任务及重启信号。组件接口只暴露 DTO 与订阅 ID。`cmd/artex` 通过 `cron.StartMaintenance` 显式初始化运行模块并传入 Bootstrap 结果，升级稳定性确认定时器也归此维护生命周期；停止接收 HTTP 请求后取消并等待更新任务，随后关闭共享存储。重复构造 Handler/Component 不重置运行状态或启动后台任务。代理仍通过已有 settings 窄适配器读取，不持有 Manager。

版本查询的分层测试可独立运行，无需数据库或访问真实发布源：

```bash
go test -race ./api/handler/update ./component/update ./internal/updateruntime ./component/release ./builder/updateclient ./selfupdate
```

任务分类四条管理路由已完成分层，实施情况见文首。任务归类路由已归入 `component/tasks`，归类写操作直接使用共享数据库上的 Store 和 `internal/runtime/task` 的提交发布接口，已删除对应 Server 回调。任务查询已迁入共享运行模块，执行控制等剩余功能仍逐步迁移。以下表格和代码保留为原设计示意，实际接口以当前代码为准。

| 当前实现 | 迁移目标 | 应保留的行为 |
| --- | --- | --- |
| `server/task_categories.go` 的编解码和响应 | `api/handler/taskcategory` | 现有路径、状态码、JSON、大小限制 |
| 分类名称校验和规范化 | `component/taskcategory` | Unicode 长度、空白处理、名称冲突语义 |
| `db/task_categories.go` 的 SQL 和记录扫描 | `db` 的分类 Store | 唯一约束、批量原子性、查询排序 |
| Manager 中分类变更后的状态同步 | 通过窄协作接口连接现有状态所有者 | 数据库与已加载状态的一致性 |
| 原有 server 与 db 测试 | Handler、Component、Store 测试及少量接口集成测试 | 已有错误分支和并发约束 |

数据库 Store 在 `db` 内收敛现有实现，无须跨包转发。过渡期间状态适配器可以委托旧 Manager，放在 `internal/compat`，通过初始化入口绑定一次并由对应构造函数内部获取；最终移除对旧 Manager 的引用。Component 可依赖 `db` 的 Store 接口，Handler 仍只依赖组件。适配器只转发和转换类型，业务规则必须有一个明确的实现位置。

样板验收要求：Handler 单测无需数据库；Component 单测无需构造 Server；Store 集成测试验证真实约束；现有 API 契约测试通过；依赖检查未出现新旧包循环。

### 9.1 创建分类的调用结构

当前 `server/task_categories.go` 中的 `pgCreateTaskCategory` 通过 `s.pg(w)` 获取数据库，调用 `CreateTaskCategory`。重构后的调用路径为：

```text
POST /api/task-categories
  → api/handler/taskcategory.Handler.Create
      解析 JSON，保留请求体大小限制
  → component.TaskCategory.Create
      由 component/taskcategory 实现名称规范化和业务校验
  → db.TaskCategoryStore.Create
      执行 INSERT，以数据库唯一约束处理并发名称冲突
  → Component 将数据库记录转换为 dto.TaskCategory
  → Handler 输出原有状态码和 JSON 字段
```

### 9.2 接口和构造函数示例

以下为目标接口示意，只展示创建分类所需的部分。完整迁移还需覆盖查询、改名、删除和归类；`dto.TaskCategory` 的字段应与既有响应契约对齐，持久化内部字段不暴露到 API。

```go
// component/interface.go
package component

import (
    "context"

    "github.com/Autumn-27/artex/common/dto"
)

type TaskCategory interface {
    Create(ctx context.Context, name string) (*dto.TaskCategory, error)
}
```

Store 接收已规范化的名称和唯一性键，返回数据库记录。Component 负责转换结果；Store 保留唯一约束，防止并发请求绕过业务检查。

```go
// db/task_category.go
type TaskCategoryStore interface {
    Create(ctx context.Context, name, normalizedKey string) (*TaskCategoryRecord, error)
}

// component/taskcategory/service.go
type service struct {
    store db.TaskCategoryStore
}

func New() (component.TaskCategory, error) {
    store, err := db.NewTaskCategoryStore()
    if err != nil {
        return nil, err
    }
    return &service{store: store}, nil
}

// api/handler/taskcategory/handler.go
type Handler struct {
    categories component.TaskCategory
}

func New() (*Handler, error) {
    categories, err := taskcategory.New()
    if err != nil {
        return nil, err
    }
    return &Handler{categories: categories}, nil
}
```

上面的片段分别属于不同文件，省略了 import 和方法实现。`service.Create` 应承接现有 `normalizeTaskCategoryName` 的规则，调用 Store，并将 `TaskCategoryRecord` 转换为 `dto.TaskCategory`；Handler 不再引用 `db.MaxTaskCategoryNameRunes` 或获取数据库连接。

### 9.3 初始化连接池后内部创建各层

以下为后续数据库模块的目标代码。`cmd/artex` 启动时初始化连接池并创建 Router，Router 内部创建 Handler，Handler 内部创建 Component，Component 内部创建 Store。连接池不通过这些构造函数逐层传入。

```go
// cmd/artex/main.go，启动流程片段
if err := db.InitDB(); err != nil {
    return err
}
defer db.CloseDB()
if err := db.MigrateDB(ctx); err != nil {
    return err
}

handler, err := router.New()
if err != nil {
    return err
}
// 使用 handler 启动 HTTP 服务；停止接收请求并等待使用者退出后关闭连接池。
```

路由包负责内部构造具体 Handler：

```go
// api/router/router.go，路由构造片段
categoryHandler, err := categoryhandler.New()
if err != nil {
    return nil, err
}
// 注册在既有认证中间件保护的路由中。
mux.HandleFunc("POST /api/task-categories", categoryHandler.Create)
```

Store 构造函数内部读取共享连接池；尚未初始化时返回明确错误，不在首次业务请求中偷偷创建连接。

```go
// db/task_category.go，目标示意
func NewTaskCategoryStore() (TaskCategoryStore, error) {
    db, err := GetDB()
    if err != nil {
        return nil, err
    }
    return &taskCategoryStore{db: db}, nil
}
```

分类 Handler 和 Component 的同包测试分别构造私有对象并设置 mock 字段；生产构造函数保持内部新建。两者均不调用 `NewManager`，也不初始化真实 PostgreSQL 连接。

## 10 迁移顺序与交付

每个阶段形成可独立评审的变更，目录移动、规则调整和数据变更分开提交。完成一个业务功能的纵向迁移后再扩大范围。

| 阶段 | 工作 | 完成条件 |
| --- | --- | --- |
| 0 基线与测试设施 | 记录路由契约、配置及存储格式；区分单测与集成测试；固定 mock 生成方式 | 专用测试库可重复初始化；集成依赖失败不会被跳过；基线结果可比较 |
| 1 版本查询样板 | 已完成首轮分层；功能待评估删除，暂时保留并暂停扩展 | 保留已有测试；删除范围确定后再处理，不作为后续迁移的前置条件 |
| 2 分类样板 | 初始化共享数据库，内部构造各层，接通状态单例 | 分类样板验收满足；数据库与内存状态保持一致 |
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
