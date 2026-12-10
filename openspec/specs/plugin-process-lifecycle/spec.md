# plugin-process-lifecycle Specification

## Purpose
定义 `tfruntime` 基于 `go-plugin` 托管单个 Terraform Provider 插件进程的拉起握手、协议版本 5 强校验、显式环境变量清单、在途请求排空与 `StopProvider`/`Kill` 关闭顺序，以及 `hc-service` 优雅退出时的子进程回收规范。

## Requirements

### Requirement: 每次拉起都新建 go-plugin 客户端
`tfruntime` MUST 通过新的 `plugin.Client` 拉起插件进程，并用该客户端完成握手和本机 unix gRPC 连接。同一个 `plugin.Client` MUST NOT 被再次 `Start` 来重拉二进制。同一个 `ProcessManager` 的 `Start` MUST 只能成功一次。再次调用 MUST 返回错误，且 MUST NOT 创建新的 `plugin.Client`。需要另一个进程时 MUST 新建 `ProcessManager`。

握手 MUST 使用以下固定值：核心协议版本 `1`；magic cookie 键 `TF_PLUGIN_MAGIC_COOKIE`；magic cookie 值 `d602bf8f470bc67ca7faa0386276bbdd4330efaf76d1a219cb4d6991ca9872b2`；`VersionedPlugins` 只登记 `5`；dispense 名称为 `provider`；`AllowedProtocols` 只含 gRPC；传输为本机 unix 套接字；`GRPCDialOptions` 的收发消息上限至少 256MB；TLS 使用 `go-plugin` AutoMTLS。

#### Scenario: 成功拉起协议 5 的插件
- **WHEN** 调用方传入可执行的插件二进制、参数和工作目录，且协商版本为 5
- **THEN** 系统返回进程句柄，并且连接使用插件生成的本机 unix 套接字地址

#### Scenario: 再次拉起不复用原来的 Client
- **WHEN** 调用方需要再拉起一个插件进程
- **THEN** 系统用新的 `ProcessManager` 创建新的 `plugin.Client`，而不是对已有 `Client` 再次 `Start`

#### Scenario: 同一个管理器再次 Start
- **WHEN** 对已经 `Start` 成功的 `ProcessManager` 再次调用 `Start`
- **THEN** 系统返回错误，不创建新的 `plugin.Client`，原进程仍由该管理器关闭

### Requirement: 非协议主版本 5 的进程不得交给调用方
协商完成后，系统 MUST 读取 `NegotiatedVersion()`。结果不是 5 时，系统 MUST 立即 `Kill` 该进程并返回错误，且 MUST NOT 返回进程句柄。

#### Scenario: 插件协商到其他主版本
- **WHEN** 插件完成握手但 `NegotiatedVersion()` 不是 5
- **THEN** 系统结束该进程并返回错误，调用方拿不到句柄

### Requirement: 插件环境变量使用显式清单
系统 MUST NOT 把 hc-service 的 `os.Environ()` 原样复制给插件。插件环境 MUST 只包含执行二进制所需的最小环境，以及 `PLUGIN_PROTOCOL_VERSIONS=5` 和 `TF_LOG`。`TF_LOG` 默认 MUST 为 `ERROR`。系统 MUST 接受调用方为单次 `Start` 指定的 `TRACE`、`DEBUG`、`INFO`、`WARN`、`ERROR` 之一，并只作用于该进程。其他取值 MUST 拒绝启动。云账号密钥 MUST NOT 出现在插件环境变量中。`TF_PLUGIN_MAGIC_COOKIE` MUST 由 `go-plugin` 按握手配置写入。`PLUGIN_MIN_PORT` 与 `PLUGIN_MAX_PORT` MUST 取自 hc-service 配置 `tfPlugin.minPort` / `tfPlugin.maxPort` 这一组区间；未填写时默认 `40000`–`40999`。该区间 MUST NOT 包含 hc-service 监听端口。

#### Scenario: 默认日志级别
- **WHEN** 调用方启动插件且未指定日志级别
- **THEN** 插件进程的 `TF_LOG` 为 `ERROR`，且环境变量中没有云账号密钥

#### Scenario: 非法日志级别
- **WHEN** 调用方传入的日志级别不是 `TRACE`、`DEBUG`、`INFO`、`WARN`、`ERROR` 之一
- **THEN** 系统拒绝启动，不留下插件进程

#### Scenario: 单独提高一次启动的日志级别
- **WHEN** 调用方为这一次 `Start` 指定 `DEBUG`
- **THEN** 仅该进程的 `TF_LOG` 为 `DEBUG`，不改变 hc-service 自身日志级别

### Requirement: 启动有界且隔离进程临时文件
插件 MUST 在独立进程组和短路径专属临时目录中启动，目录用于 `TMPDIR` 和 `cmd.Dir`（未显式指定时）。启动超时或握手失败 MUST 对齐调用方上下文 deadline 并回收已启动的进程及同组子进程，不向调用方交付句柄。目录 MUST 在确认退出后清理，`Exited()` MUST NOT 在真实退出前返回 true。

#### Scenario: 插件握手超时或失败
- **WHEN** 插件子进程已经创建，握手未在上下文 deadline 内完成或握手失败
- **THEN** 不交付执行器，结束并回收子进程及同组进程，清理专属目录

### Requirement: Close 先排空调用再停止进程
业务 RPC MUST 在方法内进入及离开关闭门闩；关闭开始后新方法 MUST 失败且不发出 RPC，调用方无需单独调用 `Call`。`Close` MUST 在拒绝新 RPC 后最多等待 `graceCloseTimeout` 让在途 RPC 排空，再执行有界的 `StopProvider` 与进程清理。`StopProvider` MUST NOT 进入门闩；RPC 排空或 `StopProvider` 超时，以及 `StopProvider` 失败，MUST NOT 跳过终止，强杀 MUST 覆盖插件进程组。重复 `Close` MUST NOT 重复执行同一关闭流程。

#### Scenario: 关闭时存在在途调用
- **WHEN** 一个业务 RPC 尚未返回即调用 `Close`
- **THEN** 新方法不再进入；等待在途 RPC 返回或用尽宽限后，尝试 `StopProvider` 并结束进程

#### Scenario: StopProvider 失败
- **WHEN** `StopProvider` 返回错误或超时
- **THEN** 仍终止并回收进程，尚未退出时不得报告已退出

#### Scenario: 重复关闭
- **WHEN** 对同一句柄调用两次 `Close`
- **THEN** 停止顺序只执行一次

### Requirement: 优雅退出时回收已拉起的插件进程
`SIGTERM` 或 `SignalShutdownGracefully` 触发退出时，`hc-service` MUST 摘流并给 HTTP 请求有界排空时间，再统一关闭池和共享 SchemaManager。池托管进程 MUST NOT 注册独立退出监听；非池进程 MUST 保留 `shutdown.AddNotifier`：收到信号后关闭并 `Done`，已经关闭时不阻塞退出。MUST NOT 新增跨管理器进程登记表、新的 `RegisterFirstShutdown` 注册或 `SIGINT` 处理。

#### Scenario: 服务收到 SIGTERM
- **WHEN** 存在使用池托管进程的 HTTP 请求且服务进入优雅退出
- **THEN** 进程不会被独立监听抢先关闭，待 HTTP 排空或超时后由进程池关闭

#### Scenario: 非池进程已关闭
- **WHEN** 服务退出而非池管理器的进程已经关闭
- **THEN** 不因该进程占用后续退出预算
