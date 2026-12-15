# 分支合并规范

- 功能分支合入 `main` 时，先在功能分支内将本次变更的提交 squash 为一个提交，再使用 `git merge --no-ff <branch>` 合并。
- 必须保留独立的 merge commit，即使可以 fast-forward 也使用 `--no-ff`。
- “squash 后 merge”指分支内压缩提交后再创建 merge commit；不要用 `git merge --squash` 在 `main` 上直接生成普通提交代替合并记录。

# 预期重构后的设计

以下描述重构完成后的目标结构，不代表当前代码已全部迁移。详细背景和迁移方案见 [ARCHITECTURE_REFACTOR.md](ARCHITECTURE_REFACTOR.md)。新增及迁移代码应遵循这些边界；按业务功能逐步迁移，不一次性搬空旧包或预建空目录。

## 分层与目录职责

请求处理遵循 `API → Component → Builder`，即 `Handler → 业务组件 → Store / 外部客户端`。根目录 `db/` 与 `builder/` 同属基础设施层，长期保留，不再迁往 `builder/database/`。

| 目录 | 目标职责 |
| --- | --- |
| `cmd/artex/` | 程序入口、共享资源初始化、服务启动及退出清理 |
| `api/router/`、`api/middleware/` | 路由注册、认证身份建立及 HTTP 中间件 |
| `api/handler/<业务>/`、`api/httpbase/` | 请求解析、大小限制、调用组件、响应编码及错误到 HTTP 的映射 |
| `api/webui/` | 静态资源与 `embedui` 构建变体 |
| `component/` | 组件接口统一放在 `interface.go`；根包不导入实现子包 |
| `component/<业务>/` | 业务校验、权限规则、用例编排及业务结果组装 |
| `db/` | PostgreSQL 连接、schema、持久化记录、Store 接口及私有实现 |
| `builder/` | Git、模型协议、MCP、通知传输、配置文件等基础设施适配；`store/` 承接 SQLite 存储，`file/` 按业务封装文件操作 |
| `internal/runtime/<业务>/` | 内存注册表、配套锁、运行状态和生命周期管理 |
| `common/dto/` | 跨层共享的稳定请求、状态和结果值类型 |
| `common/errors/`、`config/` | 按需建立的公共错误类别，以及启动配置结构与解析 |
| `internal/compat/` | 迁移期转发与类型适配，迁移完成后删除 |
| `_mocks/`、`internal/testutil/` | 生成 mock、测试辅助设施 |

现有 `agent/` 等模块先减少依赖，再按需要调整位置。工具调用钩子、审计记录和执行结果统计由 `internal/runtime/guard/` 管理。拦截业务统一放在 `component/intercept/`，共享缓存、锁、待审批通道和调用追踪由 `internal/runtime/intercept/` 管理；`web/` 前端保持现有目录布局。

## 依赖与构造约定

- 接口按业务职责划分。同一职责的方法优先合并，允许调用方只使用其中一部分。当部分能力需要独立替换，或涉及不同的权限或生命周期时，再考虑拆分。
- Handler 通过组件接口完成业务操作，不直接使用 Store、执行 SQL、持有整个 Manager 或启动后台循环。JSON、路径参数和响应处理属于 API，业务校验与权限判断属于 Component。
- Component 可以依赖 `db` / `builder` 的接口和构造函数，以及运行模块的接口或具体实现；不依赖 API、HTTP 类型或完整的 `Server` / `Manager`。
- `db` / `builder` 不反向依赖 Component、API 或运行管理模块。`common` 不承载业务实现、连接初始化或后台任务。
- Router 内部创建 Handler，Handler 内部创建 Component，Component 内部创建 Store / 客户端。目标生产构造函数只接收必要配置和值，不公开注入下层服务、客户端或工厂函数；现有注入入口随所属模块迁移逐步收敛。
- `cmd/artex` 负责共享资源和应用生命周期，不逐层装配业务依赖。组件之间的协作应明确依赖关系，不新增包含所有服务的全局容器或全能 Manager。

## 类型与存储边界

- 组件公开入参和结果使用 `common/dto` 中的纯值类型；HTTP 专用 DTO 留在 Handler 包，持久化记录留在 `db`，锁、通道、取消函数和客户端留在运行模块内部。
- Component 负责将持久化记录转换成业务结果，不能向 Handler 暴露数据库连接、事务或记录结构。语义和字段完全一致的纯值类型可以复用，不强制为每层复制结构。
- Store 采用接口、私有实现和构造函数的形式，封装查询、记录映射、数据库约束及持久化错误转换。业务规则和结果组装归 Component；数据库保留保证并发一致性的约束。
- PostgreSQL 统一使用 `db.DB` 管理的 Bun / pgx 共享连接池，迁移查询优先使用 Bun 构造器；事务内部使用当前事务执行器，不因拆分 Store 另开连接或事务。既有原生 SQL 按模块逐步迁移。
- Component 定义操作的原子性要求，由 Store 提供完整原子操作；确需跨 Store 的单库事务时，在 `db` 内提供事务协调入口，不把 `*sql.Tx` 等事务对象传到上层。
- 保留数据库提交、内存状态发布和文件操作的既有顺序，以及锁顺序、失败清理和恢复语义；跨存储操作不能视为一个数据库事务。

## 共享状态与生命周期

- 普通 Handler 和无状态组件按需创建。数据库连接池、任务注册表及配套锁、模型限流与健康状态由所属模块管理进程级单例；模型状态按配置 ID 隔离。
- 同一份可变状态只有一个所有者；注册表和保护它的锁必须一起管理。重复构造组件不得重置共享状态或启动第二份后台任务。
- 数据库连接、schema 和 seed 按显式启动流程完成后才发布共享实例。`GetDB` 只获取已初始化资源，不隐式连接；初始化失败允许重试，Store 不关闭共享连接池。
- 应用退出时先停止接收请求，再取消并等待资源使用者退出，最后由生命周期所有者关闭共享资源。保留请求 context 与后台任务 context 的区别。
- 逐步将 `Task` 拆为业务 DTO、持久化记录和内部运行句柄；拆解 `Server` / `Manager` 的职责，不将其整体改名搬入 Component。

## 测试与迁移验收

- 各包测试只验证本层职责，跨层依赖必须使用 mock，禁止编写跨层集成测试。Handler 用 `httptest` 和 mock Component 验证协议，Component 用 mock Store 和 mock 外部客户端验证业务。
- 在同包测试中构造私有实现并注入 mock，不为测试扩展生产构造接口或并行替换全局单例。
- PostgreSQL 集成测试仅在 `db` 包内验证真实查询、约束、事务与并发语义。沿用 `common/tests` / testcontainers 的隔离设施，不读取业务数据库配置；`-short` 可跳过容器测试，执行集成测试时容器启动失败必须报错。
- 文件测试使用临时目录，外部协议测试使用本地服务；mock 沿用 `.mockery.yaml` 和 `_mocks/`，生成文件不手工修改，生产代码不导入测试设施。
- 按单个业务功能完成纵向迁移，每条路由和写操作只保留一个权威实现；兼容适配器只转发和转换类型，不复制业务规则或双写新旧路径，完成迁移后删除。
- 保持既有 HTTP 路径、状态码、JSON 字段、空数组与 `null`、时间单位、流式响应、配置和归档格式兼容。保持单进程部署、现有 HTTP 技术栈及 PostgreSQL / SQLite 存储，不夹带调度策略或业务能力变更。
- 目录迁移不同时变更 schema 或存储格式。移动嵌入资源时同步检查普通构建、`embedui`、前端产物路径、Docker 和 Release 构建；测试应覆盖受影响的契约、事务、并发和资源释放行为。
