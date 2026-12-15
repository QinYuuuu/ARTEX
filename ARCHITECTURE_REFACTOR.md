# ARTEX 后端分层重构

截至 2026 年 12 月 15 日，HTTP 入口已迁至 [api/](api/)，任务执行已切换到内部运行句柄。`server.Manager`、`server.Orchestrator` 和 `internal/compat/` 已移除。剩余工作集中在执行循环、存储边界和 CI。

## 当前架构

[Router](api/router/) 创建 Handler，Handler 创建组件，组件创建 Store 或外部客户端。以任务分类为例，[Handler](api/handler/taskcategory/handler.go) 解析请求，[组件](component/taskcategory/service.go) 校验名称，[Store](db/task_categories.go) 执行事务，数据库约束保证并发唯一性。组件接口集中在 [component/interface.go](component/interface.go)，跨层传递 [DTO](common/dto/)。

| 模块 | 职责 |
| --- | --- |
| [cmd/artex](cmd/artex/main.go) | 初始化共享资源，管理服务启动和退出。 |
| [server](server/server.go) | Server 负责装配，Runtime 管理共享资源，TaskCoordinator 串行化准入和删除，Engine 驱动规划与工作循环。 |
| [internal](internal/) | 运行模块持有各自的状态、锁和取消句柄。模型客户端、限流和健康状态按配置 ID 隔离。 |
| [db](db/) · [builder](builder/) | 同属基础设施层。`db` 保留在根目录，管理 PostgreSQL 和 Store。`builder` 封装外部协议、文件和 SQLite。 |

## 运行时与一致性

- **生命周期**　`InitDB`、`MigrateDB` 完成建表和初始化数据后才发布共享连接。`GetDB` 只读。重复构造组件不得重置状态或启动后台任务。退出时先停止接收请求，由 [Lifetime](server/lifetime.go) 取消并等待资源使用者退出，最后由入口关闭数据库。
- **Agent 工具**　[Agent](agent/assembly.go) 定义装配接口并消费工具。[agenttool](component/agenttool/) 负责装配、权限过滤、配置覆盖和调用统计。[hosttool](internal/runtime/hosttool/) 提供依赖运行中任务的宿主工具。[mcp](internal/runtime/mcp/) 管理每次运行的连接，Agent 在运行结束时关闭会话。
- **任务状态**　[存储适配](server/task_storage.go) 将数据库记录转换为[运行句柄](internal/runtime/task/handle.go)，创建和恢复共用构造逻辑。[注册表](internal/runtime/task/registry.go) 管理索引、选中项和锁，不保存 Store。单次请求固定首次选择，执行时从句柄读取 `ExplorationID`。
- **任务准入**　[任务运行模块](internal/runtime/task/scheduling.go) 根据状态快照判断是否排队，按 FIFO 排列候选任务。[TaskCoordinator](server/task_admission.go) 持有准入锁，补位前复核排队、暂停和终态，成功提交后才启动任务并扣减可用名额。
- **任务启动**　[第 0 轮](server/goals.go) 沿用任务的模型和取消上下文。[目标组件](component/tasks/goals.go) 检查已有目标、整理拆解结果，仅在没有有效结果时补写非空的原始目标。
- **执行存储**　[意图组件](component/tasks/intents.go) 封装领取和条件状态更新。[活动组件](component/activity/writer.go) 处理写入重试和失败诊断，提交成功后由活动发布器广播。[模型运行时](internal/runtime/llm/runtime.go) 提供当前重试配置。引擎与超时协调器通过 [ExecutionStore](internal/runtime/task/writes.go) 写入首次运行时间和任务状态，归档恢复由[任务控制适配器](server/task_archives.go) 负责。
- **写入与恢复**　跨 Store 事务由 `db` 协调，复用当前事务执行器并保持锁顺序。[生命周期写入](internal/runtime/task/writes.go) 提交后才发布内存状态。文件单独暂存，失败时逆序恢复，提交后清理。
- **删除与归档**　共用[准入屏障](internal/runtime/task/lifecycle.go)，等待可取消，上限 10 秒。提交前失败恢复屏障。删除提交后先移除句柄和引用，再停止执行并清缓存。[归档](internal/runtime/task/archive.go) 顺序相反。归档中断需手动重试，恢复和删除中断后自动重新排队。

## server.Engine 拆分进度

P1 已完成。每个应用实例共用以下运行状态。

- **活动发布**　[Publisher](internal/explorationruntime/publisher.go) 为聊天、任务准入和执行循环提供同一条写入与广播路径。写入失败只更新心跳和丢弃计数。任务停止后清理这两项状态。
- **任务生命周期**　[Runs](internal/runtime/task/runs.go) 管理执行上下文、暂停与删除屏障、在途操作、模型调用计数和任务协程。删除失败时保留原有暂停状态或唤醒运行中的任务。删除成功后先取消并等待循环退出，再清理状态并释放屏障。
- **工作控制**　[WorkControl](internal/runtime/task/work.go) 按单次执行管理取消、收尾等待和消息队列。工作结束时移除队列，完成状态写入后再通知等待方。
- **超时协调**　[Deadlines](internal/runtime/task/deadlines.go) 与工作循环共用任务生命周期。暂停期间仍按绝对截止时间收尾。超时任务重新准入并提交后才清理旧时钟，下一次实际执行时重新计时。

**下一步**　提取[规划和工作循环](server/engine.go)及[终局判断](server/engine_timeout.go)，按 [Runner](internal/runtime/task/lifecycle.go)、[EngineReader](internal/runtime/task/queries.go) 和 [AgentControl](internal/runtime/task/control.go) 切换调用方，最后移除 `Runtime.engine`、`buildEngine` 和 `Engine`。验收时检查每个任务的循环只启动一次，退出时先停循环再关闭共享资源。

## 剩余工作与验收

按业务功能逐项迁移，路由与装配一起切换或回退，每条写路径只保留一个实现。保持 HTTP、SSE、配置和归档格式兼容，目录迁移不改变 schema、存储格式或调度策略。详细规范见 [AGENTS.md](AGENTS.md)。

1. 复核剩余原生 SQL，保留迁移专用连接、事务锁和保存点的会话语义。
2. CI 分开检查短测试、容器集成、竞态、依赖方向和 Mock 一致性，补齐前端、Docker 与发布构建验证。
3. 评估是否移除更新功能，暂不扩展。

## 验证入口

Handler 使用 mock Component，组件和 Agent 使用 mock 或 fake Store。PostgreSQL 集成测试集中在 `db`，通过 [common/tests](common/tests/database.go) 启动隔离容器，不读取业务数据库配置。仅短测试可跳过容器。

```bash
go test -short ./...
go test -race -short ./...
go test -race ./db

# 普通构建和 embedui 构建下，server 均不得依赖 api
set -o pipefail
for tags in '' embedui; do
  go list -tags "$tags" -deps ./server/... | awk '/\/artex\/api(\/|$)/ {print; bad=1} END {exit bad}' || exit 1
done
```
