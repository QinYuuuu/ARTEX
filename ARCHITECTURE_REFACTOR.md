# ARTEX 后端分层重构

截至 2026 年 12 月 17 日，HTTP 入口已迁至 [api/](api/)，[任务运行模块](internal/runtime/task/)与[宿主工具](internal/runtime/hosttool/)通过 [taskstate](internal/runtime/internal/taskstate/) 共享任务实例。`server.Server`、`server.Runtime`、`server.Manager`、`server.Orchestrator`、`server.Engine` 和 `internal/compat/` 已移除。后续重点是后台执行的职责划分、存储边界和 CI。

## 后台执行的目标设计

**Runtime 成功受理后，Component 即可返回。** 同步请求仍由 Component 调用 Store 或客户端完成。后台工作按以下方向交接，具体入口可以沿用业务名称。

```text
API / 应用级定时调度 → Component → Runtime → Agent / Store / 外部客户端
```

| 阶段 | 责任方 | 契约 |
| --- | --- | --- |
| 提交前 | Component | 校验权限和业务参数，准备可独立使用的执行数据，按原有顺序完成必要的初始写入。 |
| 受理 | Runtime | 在并发控制下检查重复提交、删除屏障和应用关闭状态。成功时已登记运行状态和取消能力，并接管排队或执行。拒绝时释放本次预留，调用方按原有语义处理提交失败。 |
| 返回 | Component | 将受理结果或同步错误映射为业务结果。需要追踪时返回 ID 或状态，运行句柄、执行函数和清理职责留在 Runtime。 |
| 执行与结束 | Runtime | 使用应用上下文运行，按既有策略处理超时、重试、进度和错误。最终写入及清理完成后才释放占用，通知等待方。应用退出时等待已受理的工作收尾。 |

`Begin` 成功表示已受理，执行仍可能失败。请求结束不取消已受理的后台工作。查询、停止、删除和归档通过独立操作访问同一份运行状态。要求同步返回结果的路径继续同步完成，保留原有 HTTP、SSE 和错误语义。

Runtime 不导入 Component，也不保存组件接口、方法值或闭包来执行业务。换用 Runtime 包内定义的接口仍需检查实现来源。组件在受理前确定业务规则，Runtime 执行期间需要的能力由所属运行模块、Agent、Store 或基础设施客户端提供。涉及并发校验的写操作须保留锁内复核、提交后发布及失败恢复顺序。

### Runtime 包的可见范围

按调用方选择实现所在的包。下表是目标结构，按实际依赖逐步提取。仅在同一个 Go 包内使用的实现优先保留为私有类型和方法。

| 目标路径 | 可直接导入的范围 | 任务模块示例 |
| --- | --- | --- |
| `internal/runtime/<业务>/` | 项目内各包，调用仍遵循分层约定 | `task` 向组件提供任务查询、提交和控制操作，向启动模块提供绑定入口 |
| `internal/runtime/internal/<职责>/` | `internal/runtime` 及其子包 | `task` 和 `hosttool` 可共同使用 `taskstate` 中的任务句柄和索引 |
| `internal/runtime/<业务>/internal/<职责>/` | 对应业务运行模块及其子包 | 仅供 `task` 使用的执行控制、调度策略或模型路由，按需独立成包 |

Go 按路径中最后一个 `internal` 的父目录限制直接导入。`component`、`api` 和 `server/startup` 都无法直接导入 `internal/runtime/internal/taskstate`。还需检查外层包的导出接口。如果公开方法返回内部句柄，调用方仍能通过类型推导调用句柄的导出方法。面向组件的接口不得通过返回值、参数、别名、嵌入或回调重新暴露这些能力。

### 任务共享状态

- **组件入口**　[Registry 和 Engine](internal/runtime/task/interface.go) 提供查询和控制操作。组件通过任务 ID 和[独立快照](common/dto/task_initial_state.go)读取状态。创建时，Runtime 在内部固定原任务实例，完成初始化和调度准入后返回独立快照。观察期间，`Observation` 只提供原任务的查询操作。
- **跨模块共享**　[Handle](internal/runtime/internal/taskstate/handle.go) 管理单个任务的生命周期、模型链、唤醒通道和触发队列。[Index](internal/runtime/internal/taskstate/index.go) 管理任务成员、选中项及配套锁。[宿主任务工具](internal/runtime/hosttool/tasks.go) 在装配时从引擎取得 Runtime 内部视图，按精确 ID 查找任务或按显示顺序列出任务。`LookupExact`、`Resolve`、`Ordered` 和 `ReadyForTask` 均留在 Runtime 内部。
- **应用隔离**　[绑定时](internal/runtime/task/bindings.go)复核注册表、调度器与引擎使用同一份索引，同一应用的调度器和引擎共享运行状态。复用注册表的不同应用各自管理执行上下文、取消能力、在途计数和计时器。调度策略和执行循环留在 `task` 包。

[生命周期写入](internal/runtime/task/writes.go)在状态变更锁内先提交数据库，再由索引固定成员并更新句柄。归档后按相同 ID 恢复任务会产生新句柄。已固定旧句柄的通知和准入请求不得转移到新实例。

### 迁移示例

- **任务归档**　[管理组件](component/taskarchive/management.go)校验输入、按依赖排序，写入 PostgreSQL 队列后唤醒工作协程。[应用调度器](server/cron/archives.go)先登记唯一的归档工作协程，同步完成恢复检查，再按唤醒信号或每 2 秒串行轮询。[归档运行模块](internal/runtime/taskarchive/worker.go)领取作业，更新进度，协调任务屏障、[流式快照](internal/runtime/taskarchive/encoding.go)、证据锁、流量和[文件暂存](builder/file/taskarchive/store.go)。归档提交前失败按逆序回滚，提交后清理失败记录告警。还原已提交时，重试只清理归档包及元数据，再发布任务。退出时等待当前作业和快照读取结束。
- **触发器**　[组件](component/trigger/service.go)负责触发条件、事件水位、消息正文和策略校验，调用 `Queue.Submit` 后返回。[触发器运行模块](internal/runtime/trigger/execution.go)按 Agent 排队，在锁外合并事件，先将未选中的事件放回队首，再启动执行。[对话运行模块](internal/runtime/conversation/turn.go)的 `RunNew` 创建会话、记录用户消息并同步执行到最终写入结束。执行返回或发生异常时，触发器释放并发名额并尝试补位，最后释放应用生命周期占用。应用取消后不再启动排队事件。
- **任务主对话**　[聊天组件](component/chat/service.go) 展开消息引用，按原文[解析规则指令](component/chat/fallback.go)，将原文、展开后的消息、附件、指定对话段和备用指令一次提交给 [`BeginTurn`](internal/runtime/task/chat.go)。有可用模型时返回受理结果，模型不可用时同步返回规则回复。两条路径都只写入一次用户消息。
- **旁路提问**　[组件](component/siderequest/commands.go)在预留期间复核任务删除屏障和请求幂等性，确认模型和并发额度后展开引用。[旁路运行模块](internal/runtime/siderequest/admission.go)按顺序写入快照和问题，登记取消能力后接管[回答执行和收尾](internal/runtime/siderequest/execution.go)。[快照刷盘](internal/runtime/siderequest/maintenance.go)沿用[每 250 毫秒一次](server/cron/snapshots.go)的调度，保留最新版本、失败重试和退出前最终刷新。删除和归档均依次等待任务和旁路提问结束，共用 10 秒等待预算。

### Runtime 调用方向

[启动装配](server/startup/task_bindings.go) 将同一份工具装配器交给任务引擎和模型运行模块。检查依赖时，除了用 `go list -deps ./internal/runtime/... ./agent/... ./builder/...` 确认生产依赖中没有 `component` 及其子包，还要检查接口实现、方法值和闭包的来源。

- [Agent 资产操作](agent/tools_insert.go) 使用[范围解析与写入](builder/assetscope/)和[工具调用时的规则检查](builder/tool/assetgate/)。[资产拦截组件](component/intercept/asset/) 负责管理端的规则校验和增删改查。
- [任务注册表](internal/runtime/task/registry_metadata.go) 接收任务元数据、分类和企业删除参数，在原有锁内调用 Store。元数据和分类共用状态变更锁，企业删除与关联企业的任务创建共用企业关联锁。提交成功后才发布变更，批量分配只更新 Store 返回的任务 ID。

## 当前架构

[Router](api/router/) 创建 Handler，Handler 创建组件，组件创建 Store 或外部客户端。以任务分类为例，[Handler](api/handler/taskcategory/handler.go) 解析请求，[组件](component/taskcategory/service.go) 校验名称，[Store](db/task_categories.go) 执行事务，数据库约束保证并发唯一性。组件接口集中在 [component/interface.go](component/interface.go)，跨层传递 [DTO](common/dto/)。

| 模块 | 职责 |
| --- | --- |
| [cmd/artex](cmd/artex/main.go) | 解析命令行参数，处理更新引导和进程信号，管理数据库。业务服务启动后，使用运行配置快照调用 `router.New` 初始化 HTTP，等待请求清理完成后再退出。 |
| [server](server/server.go) | `server.go` 统一协调 [startup](server/startup/) 和 [cron](server/cron/) 的启动与关闭。两者互不导入。前者恢复配置、初始化内置数据并[绑定任务运行状态](server/startup/task_bindings.go)，后者管理后台任务。 |
| [internal/runtime](internal/runtime/) | 运行模块持有各自的状态、锁和取消句柄。模型客户端、限流和健康状态按配置 ID 隔离。 |
| [db](db/) · [builder](builder/) | 同属基础设施层。`db` 保留在根目录，管理 PostgreSQL 和 Store。`builder` 封装外部协议、文件和 SQLite。 |

## 运行时与一致性

- **运行时绑定**　[启动模块](server/startup/runtime.go) 为每次启动分配一个 ID，拦截、流量、任务和[模型执行](server/startup/task_bindings.go)共用该 ID。[业务绑定](server/startup/runtime_bindings.go) 失败时按注册逆序撤销，正常退出时先等待使用者结束，再关闭模型、刷新旁路提问快照、解绑业务并释放底层资源。
- **生命周期**　`InitDB`、`MigrateDB` 完成建表和初始化数据后才发布共享连接。`GetDB` 只读。[中断复测恢复](server/startup/recovery.go) 在 PostgreSQL 迁移后、SQLite 初始化前执行。重复构造组件不得重置状态或启动后台任务。退出时先停止接收请求，更新维护任务在 HTTP 请求排空后停止。[Lifetime](server/server.go) 取消资源使用者、等待后台任务停止，再[等待使用者退出并逆序释放绑定](server/startup/lifetime.go)，最后由入口关闭数据库。
- **流量索引**　启用流量记录时，[SQLite](builder/store/database/sqlite/) 通过 Bun 执行[版本化迁移](builder/store/database/sqlite/migrations/)，成功后发布连接池。四张表各有一个 Store，跨表写入、导入和删除共用 SQLite 事务。[文件 Store](builder/store/file/traffic/) 管理 Blob、旧版正文、归档文件和删除暂存日志。[记录器](internal/runtime/traffic/recorder.go) 持有写锁，协调录制、删除、归档、证据读取和后台回收。启动时先恢复删除暂存，再发布记录器并启动监听。退出时先停止监听，等待使用者和回收任务结束后由入口关闭共享索引。
- **流量代理与查询**　[代理适配器](builder/trafficproxy/) 管理监听、上游代理和透传状态，通过同步回调交给记录器写入。[管理接口](api/handler/traffic/) 和 [Agent 流量工具](internal/runtime/hosttool/traffic.go) 共用记录器的[只读查询](internal/runtime/traffic/recorder.go)，由记录器查询索引、组装报文和读取正文。工具注册和运行使用同一份定义，运行时按当前采集开关决定是否启用。
- **流量证据**　管理端与宿主工具共用[任务归属与继承权限](internal/finding/access.go)。[证据运行模块](internal/runtime/exploration/evidence.go) 在数据库证据锁内读取流量，在流量写锁内完成正文复制。任务 Agent 记录证据和宿主工具补绑证据使用同一份运行实现。
- **Agent 选项**　[Agent](agent/assembly.go) 定义读取接口，[设置运行模块](internal/runtime/settings/agent_options.go) 从应用的配置快照和 Store 读取设置、角色限制和提示词。[启动装配](server/startup/task_bindings.go) 将同一实例交给任务引擎、模型执行和宿主工具。管理端与执行端共用[开关默认值](internal/runtime/settings/agent_flags.go)和[搜索配置解析](internal/runtime/settings/web_search.go)。
- **Agent 工具**　[Agent](agent/assembly.go) 定义装配接口并消费工具。[agenttool](internal/runtime/agenttool/) 负责装配、权限过滤、配置覆盖和调用统计。[hosttool.NewProvider](internal/runtime/hosttool/assembly.go) 在运行模块内装配宿主工具，复用应用的流量查询、Git 同步和证据操作。[mcp](internal/runtime/mcp/) 管理每次运行的连接，Agent 在运行结束时关闭会话。
- **工具管理**　[工具组件](component/tool/) 从 [hosttool](internal/runtime/hosttool/) 读取重置所需的默认定义。管理端和 Agent 在创建、更新工具时共用 [自定义工具校验](builder/tool/)。两端通过 `hosttool.NewCustomRunner` 获取应用的工作目录和流量代理，每次 HTTP 调用按需读取代理快照。[builder/tool](builder/tool/) 负责模板渲染、脚本参数编码和 HTTP 请求，[builder/python](builder/python/) 负责解释器解析与脚本执行。
- **Skill 写入**　管理端和 Agent 共用 [本地写入规则](internal/skill/editor.go)。[Git 同步与推送](internal/runtime/skillsync/operations.go) 共用应用绑定的 Worker、版本快照和准入状态。各入口保留原有的默认模板和错误提示。[文件适配器](builder/file/skills/) 负责相对路径校验、目录创建与 `SKILL.md` 编解码。
- **任务状态**　[任务运行模块](internal/runtime/task/recovery.go) 在创建和恢复时将已提交记录转换为 [TaskInitialState](common/dto/task_initial_state.go)。[注册表](internal/runtime/task/registry_lifecycle.go) 用它构造独立的[运行句柄](internal/runtime/internal/taskstate/handle.go)和审计状态。创建、恢复和运行快照共用 `dto.TaskLifecycle`。排队时间保留 Unix 纳秒，其他生命周期时间使用 Unix 秒，零表示未设置。[注册表](internal/runtime/task/registry.go) 通过共享索引管理任务成员和选中项。恢复时先读取记录，再持锁补入缺失的句柄，保留已有句柄和当前选择。单次请求固定首次选择，执行时从句柄读取 `ExplorationID`。
- **创建与控制**　[任务组件](component/tasks/create.go) 和[宿主任务工具](internal/runtime/hosttool/task_actions.go) 按各自顺序校验参数，向 [CreateAndLaunch](internal/runtime/task/create.go) 提交 `dto.TaskCreation`。关联企业时，企业关联锁覆盖写入和任务句柄、选中项的发布。发布后按需补写父任务引用，再在删除屏障保护下初始化，释放操作占用后进入调度准入。后续准备或准入失败仍返回已创建的任务。[暂停与继续](component/tasks/control.go) 由组件解析操作和组装结果，调度器在准入锁内检查终态和暂停状态，返回冲突原因。暂停提交失败时只撤销本次新增的暂停。
- **任务写操作**　[Handler](api/handler/tasks/) 先解析意图、目标或约束 ID 和请求体，解析失败直接返回 400。[意图控制](component/tasks/control.go)、[目标增删改](component/tasks/planning.go)和[约束增删改](component/tasks/constraints.go)各自在组件内检查任务是否存在并登记在途操作。任务不存在时返回 404，删除或归档屏障拒绝时返回 409。登记成功后，业务校验、写入、通知和结果读取都在占用期间完成，组件返回时释放占用。
- **任务准入**　组件通过 `LookupExecution` 获取同一应用的注册表和 [Scheduler](internal/runtime/task/interface.go)。调度器按精确任务 ID 处理 `Admit`、`CommitPause` 和 `ResumePaused`，使用注册表的准入锁串行化准入、暂停、删除和归档屏障操作。目标写入前，调度器固定任务句柄。新增或编辑提交后先通知该句柄，再请求重新准入，删除目标只发送通知。组件通过 `Reconcile` 异步请求补位，启动和定时任务通过 `ReconcileNow` 同步执行。启用并发限制时，[调度器](internal/runtime/task/scheduler.go) 将模型不可用且没有在途模型调用的运行中任务放回队列，在内部按 FIFO 选取候选任务。补位前复核排队、暂停和终态，成功提交后才启动任务并扣减可用名额。
- **任务恢复**　[模型组件](component/llm/profiles.go) 删除配置后，先使缓存失效并重置健康状态，再调用[任务注册表](internal/runtime/task/registry_lifecycle.go) 刷新模型链，最后重新应用激活配置。注册表依据最新内存版本检查模型可用性，仅为未终止且模型可用的任务重新开放因额度耗尽而阻塞的意图，保留暂停状态。
- **启动与归档恢复**　[启动恢复](internal/runtime/task/engine_lifecycle.go) 仅对新加载的任务调用 `db.ExplorationNodeStore.ResetRunningIntents`，将残留的运行中意图重置为待领取。恢复暂停状态和超时计时后，为所有已准入且未终态的任务启动循环，暂停的循环保持空闲。[归档恢复](internal/runtime/task/archive.go) 只为指定任务恢复暂停和超时状态。
- **任务启动**　[调度器](internal/runtime/task/scheduler.go) 在恢复时按需查询已有目标，查询失败时避免重复拆解。[第 0 轮](internal/runtime/task/goals.go) 沿用任务的取消上下文和模型链执行拆解，按模型顺序整理结果。仅在没有有效结果时补写非空的原始目标。
- **执行存储**　[任务运行模块](internal/runtime/task/intents.go) 按队列顺序领取意图并执行条件状态更新。独立续跑从暂停直接转为运行，普通恢复重新开放领取。[活动发布器](internal/runtime/exploration/writer.go) 负责写入重试和失败诊断，提交成功后才广播。[任务组件](component/tasks/llm.go) 将手动切换模型的事件转换为响应。[工作循环](internal/runtime/task/workers.go) 通过 `db.LLMStore` 读取当前全局重试配置。创建、加载任务和提交生命周期状态共用启动时绑定的 [db.TaskStore](db/tasks.go)。
- **写入与恢复**　跨 Store 事务由 `db` 协调，复用当前事务执行器并保持锁顺序。[生命周期写入](internal/runtime/task/writes.go) 提交后，在句柄锁内一次更新本次写入涉及的字段，保留元数据和继承范围。首次运行时间、截止时间和完成时间均取自 PostgreSQL 同一次写入的 `RETURNING` 结果。文件单独暂存，失败时逆序恢复，提交后清理。
- **删除与归档**　共用[准入屏障](internal/runtime/task/scheduler.go)，等待[任务和主对话](internal/runtime/task/engine_lifecycle.go)及[旁路提问](internal/runtime/siderequest/maintenance.go)结束的总时限为 10 秒，支持取消。提交前失败恢复屏障。[任务组件](component/tasks/delete.go) 协调文件、流量和数据库写入。删除提交后先移除句柄和引用，再停止执行并清缓存。提交后清理失败时返回告警，继续完成运行状态清理。[归档](internal/runtime/task/archive.go) 顺序相反。归档中断需手动重试，恢复和删除中断后自动重新排队。

## 任务执行循环

[任务引擎](internal/runtime/task/engine.go) 统一管理循环的启动与停止、实时状态查询和执行控制。同一任务只启动一组规划和工作循环。重复启动只唤醒已有规划循环。首次启动时，已有待领取或执行中的意图会跳过首轮规划。

- **规划**　[规划循环](internal/runtime/task/planner.go) 处理事件唤醒和心跳，普通规划与超时终局判定共用轮次计数。终局判定使用超时协调器的上下文，暂停不会中断它。
- **工作**　[工作循环](internal/runtime/task/workers.go) 统一处理池内领取和用户消息续跑，两条路径共用重试、取消和结果写回逻辑。
- **模型与控制**　[模型运行时](internal/runtime/llm/runtime.go) 按配置管理 Provider、限流与健康状态。[任务引擎](internal/runtime/task/task_agents.go) 按任务缓存 Agent，模型配置或 Agent 选项变更后按新版本重建。[任务模型路由](internal/runtime/task/task_router.go) 在每次调用时解析角色绑定、任务模型链和全局配置，负责故障转移。[启动绑定](internal/runtime/task/bindings.go) 在工具装配完成后发布调度器和引擎，组件通过 `Scheduler.Engine()` 获取同一应用的引擎，登记在途操作、控制 Worker 并发布活动。引擎使用应用上下文启动任务循环和超时计时，停止时等待循环退出后清理 Agent 缓存。[Registry](internal/runtime/task/interface.go) 管理任务成员、选中项、快照查询和已提交状态的发布。

- **任务主对话**　[任务运行模块](internal/runtime/task/chat.go) 固定任务句柄并登记取消能力，在写入用户消息前确定对话段。模型协程使用应用上下文，回复和错误记录沿用同一对话段。取消后保持忙碌直到最后一次写入和清理完成。新增目标通过同一调度器请求准入。
- **宿主工具**　[任务工具](internal/runtime/hosttool/tasks.go) 在调用时查找同一应用的任务和模型运行实例，避免在调度器绑定前查询。暂停时保留编排器专用的取消原因。
- **活动发布**　[Publisher](internal/runtime/exploration/publisher.go) 为聊天、任务准入和执行循环提供同一条写入与广播路径。写入失败只更新心跳和丢弃计数。任务停止后清理这两项状态。
- **任务生命周期**　[运行状态](internal/runtime/task/runs.go) 管理执行上下文、暂停与删除屏障、在途操作、模型调用计数和任务协程。删除失败时保留原有暂停状态或唤醒运行中的任务。删除成功后先取消并等待循环退出，再清理状态并释放屏障。
- **工作控制**　[工作控制器](internal/runtime/task/work.go) 按单次执行管理取消、收尾等待和消息队列。工作结束时移除队列，完成状态写入后再通知等待方。
- **超时协调**　[超时协调器](internal/runtime/task/deadlines.go) 与工作循环共用任务生命周期。暂停期间仍按绝对截止时间收尾。超时任务重新准入并提交后才清理旧时钟，下一次实际执行时重新计时。

## 剩余工作与验收

按业务功能逐项迁移，路由与装配一起切换或回退，每条写路径只保留一个实现。保持 HTTP、SSE、配置和归档格式兼容，目录迁移不改变 schema、存储格式或调度策略。详细规范见 [AGENTS.md](AGENTS.md)。

1. 复核新增运行路径的依赖方向。组件测试用 mock Runtime 验证参数和受理结果。运行模块测试覆盖重复提交、请求取消后继续执行、停止与最终写入并发、退出等待和失败清理。
2. 变更[任务共享状态](#任务共享状态)时，检查公开接口未暴露内部句柄，接口变更后重新生成 mock。回归验证[索引原子发布](internal/runtime/internal/taskstate/index_test.go)、[共享注册表与应用绑定隔离](internal/runtime/task/bindings_test.go)、[宿主工具读取当前实例](internal/runtime/hosttool/tasks_test.go)和[同 ID 恢复后拒绝旧句柄准入](internal/runtime/task/scheduler_test.go)。
3. 复核剩余原生 SQL，保留迁移专用连接、事务锁和保存点的会话语义。
4. CI 分开检查短测试、容器集成、竞态、依赖方向和 Mock 一致性，补齐前端、Docker 与发布构建验证。
5. 评估是否移除更新功能，暂不扩展。

## 验证入口

Handler 使用 mock Component，组件和 Agent 使用 mock 或 fake Store。PostgreSQL 集成测试集中在 `db`，通过 [common/tests](common/tests/database.go) 启动隔离容器，不读取业务数据库配置。仅短测试可跳过容器。

```bash
go test -short ./...
go test -race -short ./...
go test -race ./db

# 列出 Runtime 对 Component 的直接导入。迁移完成后应无输出，另需审查接口实现和回调来源。
go list -f '{{range .Imports}}{{$.ImportPath}} {{.}}{{"\n"}}{{end}}' ./internal/runtime/... |
  awk '$2 ~ /\/artex\/component(\/|$)/'

# 两种构建下，server 与 api 互不依赖，startup 与 cron 互不依赖，task 不依赖 server 或 api
set -o pipefail
for tags in '' embedui; do
  go list -tags "$tags" -deps ./internal/runtime/task | awk '/\/artex\/(server|api)(\/|$)/ {print; bad=1} END {exit bad}' || exit 1
  go list -tags "$tags" -deps ./server/... | awk '/\/artex\/api(\/|$)/ {print; bad=1} END {exit bad}' || exit 1
  go list -tags "$tags" -deps ./api/... | awk '/\/artex\/server(\/|$)/ {print; bad=1} END {exit bad}' || exit 1
  go list -tags "$tags" -deps ./server/startup | awk '/\/artex\/server\/cron(\/|$)/ {print; bad=1} END {exit bad}' || exit 1
  go list -tags "$tags" -deps ./server/cron | awk '/\/artex\/server\/startup(\/|$)/ {print; bad=1} END {exit bad}' || exit 1
done
```
