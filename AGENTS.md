# AGENTS.md — Losute 协作与开发规则

本文件面向所有在 `ProjectEio/Losute` 仓库中协作的人类开发者与 AI Agent，约束架构边界、性能不变量、代码质量、安全红线与提交流程。

## 1. 项目概览

Losute 是面向 **Windows**（Wintun 虚拟网卡 + 托盘单进程）与 **Android**（VpnService + cgo `liblosute.so` + WebView 薄壳）的无中心、多路径点对点虚拟局域网工具。

- **后端/核心**：Go `1.27.4`（模块名 `losute`），含网络传输、多路径路由/拥塞控制、FEC 纠错、确定性模拟器与 gVisor 虚拟栈回环代理。
- **前端面板**：`web/`（React 19 + TypeScript 5.9 + Vite 6），构建产物嵌入 `web/assets.go`。
- **Android 外壳**：`android/`（Java 17 + Gradle 8.13 + AGP 8.13.2，不引入 AndroidX 依赖）。

### 关键目录职责

| 路径 | 职责 |
| --- | --- |
| `cmd/losute` | Windows 托盘应用组合根 |
| `cmd/losute-android` | Android cgo/JNI 组合根（`liblosute.so`） |
| `internal/app`, `internal/app/settings` | 应用生命周期、本地面板 API、房间状态与偏好设置 |
| `internal/desktop` | Windows 托盘、通知、静态 HTTPS 系统代理与桌面集成 |
| `internal/direct`（含 `directory` / `heartbeat` / `pmtu` / `signaling` / `wire`） | P2P 会话、成员目录同步、信令、ICE 多路径管理、流量调度与设备背压队列 |
| `internal/loopback` | 基于 gVisor 的虚拟栈回环/反向代理（将成员访问本机虚拟 `IP:P` 转发至 `127.0.0.1:P`） |
| `internal/network`（`inventory` / `portmap` / `stunpool`）、`internal/tcpopen`、`internal/traversal` | 网卡枚举、端口映射、STUN 探测与 NAT 穿透 |
| `internal/vnet` | 虚拟网卡抽象与 IPv4/TCP/UDP/ICMP 分片解析校验 |
| `internal/profile`, `internal/update` | 昵称/头像校验与签名更新 manifest/镜像排序 |
| `internal/architecture` | 全平台 Go 源码依赖边界守卫测试 |
| `pkg/route`（含 `internal/bottleneck`） | 多路径选择、Pacer、流亲和性（flowlet）、拥塞控制、`PROBE_RTT`、RFC 8382 共享瓶颈检测、背压与中继预算 |
| `pkg/fec`（含 `internal/gf256`） | Reed-Solomon 与滑动窗口 GF(2^8) 前向纠错 |
| `pkg/netsim`（含 `internal/event`） | 确定性网络/NAT/多路径模拟器与压测场景 |
| `pkg/stun`, `pkg/tunnel` | STUN 协议/观测与邀请通道提供方抽象 |
| `web/` | 双端共享 UI（分层见第 2 节） |
| `android/` | 薄原生外壳（`app.losute`），图标唯一真源为 `web/public/losute.png` |
| `scripts/` | Lint、网络压测、第三方声明与发布签名脚本 |

## 2. 强制架构边界

### Go 后端（`internal/architecture/boundaries_test.go`）

测试会静态解析 `cmd/`、`internal/`、`pkg/`、`web`（仅根包）下所有 build variants 的源码（含非当前 OS 文件）：

- 新增包或新增 `losute/*` import 时，必须符合单向依赖并同步检查 `dependencies` 策略表。
- 叶子包（`internal/profile`、`internal/update`、`internal/vnet`、`internal/network/inventory`、`internal/network/portmap`、`pkg/stun`、`pkg/tunnel`、`web` 以及 `pkg/fec/internal/gf256`、`pkg/netsim/internal/event`、`pkg/route/internal/bottleneck`）禁止引入其他本地包。
- `pkg/route` 只能依赖 `pkg/fec` 与 `pkg/route/internal/bottleneck`；严禁依赖 `pkg/netsim` 或 `internal/*`。
- `internal/direct` 子包（`directory`、`heartbeat`、`pmtu`、`signaling`、`wire`）禁止反向依赖 `internal/direct`。
- 只有 `cmd/losute`、`cmd/losute-android`、`internal/app` 组合根允许装配平台、传输与 UI 包。

### Web 前端（`web/scripts/check-imports.mjs`）

静态检查覆盖 `import`、动态 `import()`、`type` import 与 CSS `@import`：

- 禁止循环依赖；除 `*.d.ts` 外，`web/src/` 内所有文件必须从 `main.tsx` 可达。
- 分层许可：
  - `main.tsx`、`app/`：应用装配入口，可引用任意分层。
  - `shared/`、`styles/`：只能引用 `shared/`、`styles/`。
  - `core/model/`：只能引用 `core/model/`。
  - `core/api/`：只能引用 `core/api/`、`core/model/`。
  - `core/` 其他目录：只能引用 `core/`。
  - `features/`：可引用 `features/`、`core/`、`shared/`、`styles/`。
  - `platforms/<desktop|android>/`：只能引用本平台目录（严禁跨平台互引）及 `features/`、`core/`、`shared/`、`styles/`。
  - `assets/`：静态资源目录，不作为源码依赖层级参与模块互引。

## 3. 核心传输与低延迟不变量

改动 `pkg/route`、`pkg/fec`、`internal/direct`、`internal/vnet`、`internal/loopback` 时必须遵守：

1. **模拟可测性**：`pkg/route` 同时服务于 `pkg/netsim` 确定性模拟器与真实 ICE 会话，禁止在 `pkg/route` 中直接读取墙钟（`time.Now()`）或绑定平台 I/O；时间参数由调用方传入。
2. **有界队列，禁止靠堆缓冲掩盖延迟**：保持 `MaxQueue = 32ms`、`writerSlots = 128`（`device_pacing.go` 预留 `writerMargin`/`writerBatch`）、`ReportInterval = 150ms` / `MinReportInterval = 50ms` 等有界预算。修改任何阈值必须给出模拟器或实测延迟/吞吐数据。
3. **单流保序与字节记账一致**：面向高码率低延迟 TCP 等有序流式场景，避免将同一 TCP 流拆分到不同时延的独立写入路径而触发乱序与快速重传；修改 `Pacer` / `flowlet` / `single_writer` 时必须保证 `s.accepted`、`s.bytes` 与实际调度 wire 字节一致，并维持热路径尽量无额外拷贝和分配。
4. **先测量再优化**：遇到端到端高延迟或吞吐抖动时，先用指标与抓包定位瓶颈归属（上层应用缓冲、内层 TCP 队头阻塞与重传、或 Losute 路径排队/丢包/FEC），再决定改哪一层，避免盲目重构热路径。
5. **与现有并发改动隔离**：开始修改 `pkg/route/{control,flows,pacer,plan,single_writer}.go`、`internal/direct/{device_pacing,traffic}.go`、`internal/vnet/vnet.go` 等热点文件前，先确认协作者是否有未合并的同类改动，避免大面积冲突。

## 4. 代码风格与 Lint 门禁

- **格式（`.editorconfig` / `.gitattributes`）**：UTF-8、末尾换行、去行尾空格（`*.md` 除外）；`*.go` 为 Tab（宽 4）且 LF；`web/**` 为 2 空格且 LF；`java`/`gradle`/`xml`/`ps1`/`c`/`h` 为 4 空格。
- **Go（`.golangci.yml`，v2.16.0）**：
  - 启用 `bodyclose`、`copyloopvar`、`errcheck`、`errorlint`、`funlen`（≤78 行 / ≤55 语句）、`gocognit`（≤30）、`gocritic`、`govet`（enable-all，禁用 `fieldalignment`/`shadow`）、`ineffassign`、`intrange`、`misspell`、`nilerr`、`nilnesserr`、`nolintlint`、`staticcheck`、`unconvert`、`unparam`、`unused`、`wastedassign`、`gofmt`。
  - 如必须使用 `//nolint`，必须指明具体 linter 名称并写明原因。
  - 执行 `go vet` / `go test` 时显式使用 `./cmd/... ./internal/... ./pkg/... ./web`，避免扫入 `web/node_modules`。
- **Web（`web/eslint.config.js` / `web/tsconfig.json`）**：
  - `eslint --max-warnings=0`；严格 TS（`strict`、`noUncheckedIndexedAccess`、`verbatimModuleSyntax`、`switch-exhaustiveness-check`、`no-floating-promises`、`no-misused-promises`）。
  - 圈复杂度 ≤10、最大嵌套深度 ≤3、函数 ≤90 行（忽略空行和注释）、参数 ≤5。
- **Android（`android/app/build.gradle`）**：
  - `abortOnError = true`、`warningsAsErrors = true`；不要引入 AndroidX 依赖。
  - 保持 16KB 页大小对齐（`-Wl,-z,max-page-size=16384` 与 `zipalign -c -P 16 4`）。
- **UI 文案与品牌资源**：保持现有简洁中文风格；桌面/Android 图标仅维护 `web/public/losute.png`，不要重复提交副本。

## 5. 验证、压测与构建命令

脚本要求 **PowerShell 7.3+**（`pwsh`）：

```powershell
# 全量 lint（Go + Web + Android，若未设置 ANDROID_HOME 会跳过 Android lint）
pwsh ./scripts/lint.ps1

# 分模块 lint
pwsh ./scripts/lint.ps1 -Go          # 传 -Ndk 可额外校验 cmd/losute-android cgo
pwsh ./scripts/lint.ps1 -Web

# Go 架构边界与单元测试
go test -count=1 ./internal/architecture
go test -count=1 ./cmd/... ./internal/... ./pkg/... ./web

# Web 检查、测试与构建
npm --prefix web run check
npm --prefix web run test            # 或 test:desktop / test:android
npm --prefix web run build

# 网络仿真与压测（改 pkg/route、pkg/fec、internal/direct 后按需执行）
pwsh ./scripts/network-stress.ps1                    # 基础混沌与调度回归
pwsh ./scripts/network-stress.ps1 -Flow -Deep -Bench # 容量、深层拓扑与基准

# 发布打包（按需使用）
pwsh ./release.ps1                   # Windows amd64（产物 bin/Losute-Windows-amd64.zip）
pwsh ./build-android.ps1             # Android ARM64（调试版支持 -UsbTest / -Install）
```

> 若当前环境缺少 `go`、`golangci-lint`、`ANDROID_HOME` 或真机，请在交付说明中**明确列出未执行的检查项**，严禁假设通过。

## 6. 安全与隐私红线

- 本仓库为 **Public** 公开仓库。严禁提交私钥、签名证书（`*.jks`、`*.keystore`、`*.p12`、`*.pfx`、`*.dpapi`）、`.env`、日志/profile（`*.log`、`*.pprof`、`*.prof`）以及被忽略的本地文档（`docs/invitation-services.md`、`internal/README.md`）。
- 严禁削弱或绕过 `internal/update` 的签名与哈希校验、`internal/vnet` 的报文/ICMP 校验（仅放行单播 echo，禁止放大）以及 `internal/loopback` 的源地址、端口回环保护与 `maxIncoming` 并发限制。
- 未经明确指示，不得修改 `internal/update/release.pem`、`scripts/sign-android.ps1`、`scripts/sign-update.ps1` 或升级 `go.mod` 中的 `github.com/ProjectEio/LosuteServer`。
- 涉及「反向代理」功能时，注意其会把本机 `127.0.0.1` 的全部 TCP/UDP 服务暴露给房间成员，任何改动不得扩大默认暴露面。

## 7. Git 协作与 CI 规则

- **分支与同步**：不在 `main` 上直接开发；使用个人/任务分支（如 `dev/<user>`、`feat/<topic>`、`fix/<topic>`）并通过 PR 合并。开始工作前先 `git fetch origin && git rebase origin/main`。
- **提交信息**：保持简洁清晰的约定式格式（如 `feat: ...`、`fix: ...`、`perf: ...`、`refactor: ...`、`docs: ...`），描述改动动机与影响，避免只写 `feat`。
- **小步提交**：每个提交聚焦单一目的，提交前用 `git status` 与 `git diff` 核对变更，避免夹带构建产物或无关格式调整。
- **CI 触发条件**：
  - `.github/workflows/lint.yml`：推送 `main` 或发起 PR 时自动运行 Go / Web / Android Lint。
  - `.github/workflows/release.yml`：仅推送 `vX.Y.Z` tag 时触发构建、签名、发布 Release 与同步 `ProjectEio/LosuteServer`。**未经明确确认禁止创建或推送 `vX.Y.Z` tag**。
