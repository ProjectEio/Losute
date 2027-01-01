# Losute

面向 Windows 与 Android 的无中心、多路径点对点虚拟组网工具。每个网络分配独立的 `10.0.x.0/24` 网段（最多 254 个成员），支持虚拟网卡（Windows Wintun）、网络隧道（Android）与反向代理。

## 核心特性

- **无中心全员对等**：无固定房主，任意成员均可开启、切换或关闭自己的邀请通道；创建者退出不影响现有网络与地址。
- **多路径与自动纠错**：每对直连支持 UDP/TCP × IPv4/IPv6 动态调度、基于延迟梯度的拥塞控制（GCC + BBRv2 思路）与 SSSE3 加速 Reed–Solomon FEC。
- **端到端加密中转**：NAT 不可直连或直连劣化时自动经成员转发，按对派发 X25519 + HKDF + AES-256-GCM 密钥，中转节点不可解密载荷。
- **二进制控制面**：节点间同步与邀请信令均采用紧凑二进制协议，无外部数据中继。

## 快速开始

从 [GitHub Releases](https://github.com/ProjectEio/Losute/releases/latest) 下载 Windows 或 Android 安装包。可用 PowerShell 的 `Get-FileHash` 对照同一版本的 `SHA256SUMS.txt` 验证文件。

Losute 1.0 使用 v3 组网协议。请先更新同一网络里的 Windows 和 Android 客户端，再由一位成员创建网络并分享新邀请码。旧版客户端无法加入新版网络。

### Windows
1. 解压发布包并运行 `losute.exe`（需保留同目录 `wintun.dll`，按提示授予管理员权限）。
2. 选择「创建网络」或「加入网络」，默认使用 Cloudflare Quick Tunnel 发起邀请，也可选 GitHub / Dev Tunnels。
3. 使用成员列表中的 `10.0.x.y` 和服务端口直接通信。关闭浏览器标签页后连接保持在托盘运行。

### Android
1. 在 ARM64 设备（Android 8.0+）安装 `Losute-Android-arm64.apk`。如果之前安装过调试签名版，首次切换到正式版需要先卸载旧版，这会清除应用的本地数据。
2. 选择接入模式：
   - **网络隧道**：仅路由当前 `10.0.x.0/24` 网段，支持任意应用双向通信。
   - **反向代理**：无需隧道授权，自动将本机回环 TCP/UDP 服务按原端口代理至虚拟 IP。
3. 在「组网」页创建网络，或切到「加入网络」粘贴邀请码。点击右上角头像可修改个人资料。
4. 连接后，点成员查看连接路径和传输统计，点「消息」向该成员发送消息。底部「消息」页可以切换成员或全员广播，草稿在当前网络内按发送对象分开保留。
5. 在「我的网络」右上角打开网络设置，可以分享邀请码、切换邀请方式或关闭邀请通道。返回手机桌面会保持连接，断开时请点「离开网络」。

### 重连与恢复

- 已连接时点「重连」，会立即重新采集本机网络状态并探测映射，正在工作的连接可以继续传输。
- 离开后点「重连」会使用上次的操作和当前接入模式。上次加入的网络需要原邀请仍然有效。上次创建的网络会按原邀请方式重新创建，获得新的网络密钥。意外退出后，应用会尝试恢复一次。
- 全体成员都可以自动参与转发。仅靠中间成员互通时，请在最后一个中间成员退出前接入替补。网络已经分成互不连通的两部分时，可以用可达成员的新邀请重新加入。

## 查看本机网络能力

创建或加入网络后，在 Windows 打开「交换统计」，在 Android 点「统计」。Losute 先读取 IPv4、IPv6 地址、默认路由和网关，再分别用 UDP、TCP 做 STUN 观测。设备独自在房间里时也能看到结果。检测到网络变化后会重新采样。

- 有本地地址时仍可尝试局域网 ICE。缺少某个地址族的默认路由时，系统会跳过该地址族的公网 STUN，保留已配置的本地 STUN。
- 「DHCP 网关」统计启用 DHCP 的 IPv4 链路上的网关。DHCP 服务器单独计数。蜂窝网络的默认路由可以没有下一跳地址。
- STUN 显示独立样本数、响应数、出口数和映射变化。一次差值只显示「可能等差」。STUN 有响应只能说明服务器看到了这个映射，成员之间还需要完成连接和身份验证。
- 控制台只显示物理网络的能力和数量。原始物理地址、网卡名、网关地址和 DHCP 服务器地址留在本机的网络识别模块中。ICE 仍会按连接需要与已加入的成员交换候选地址。

## 如何确认 TCP 直连

点开成员的「ICE 连接详情」，查看「TCP · IPv4」和「TCP · IPv6」。显示「已连通」代表两台设备已建立这条传输路径。实际使用哪条路径由「连接路径」中的主路径和辅路标记显示。即使只有 UDP 路径可用，虚拟网内的网页、文件传输等 TCP 业务也能工作。

两端先尝试普通 ICE，保留局域网和已有网关映射。双方都提供 TCP 同时打开能力、普通连接尚未建立时，Losute 会尝试 TCP 同时打开。IPv4 使用 TCP STUN 观测到的端口，IPv6 使用双方已公布的公网候选。系统根据双方的映射证据选择直连或预测策略。遇到多出口，或双方端口都随目标变化且无法确认步长时，会对当前协商端点分批重试。已可用的其他传输路径仍能承载业务。完成双向身份验证后，该连接才会加入调度。

如果显示「本机 TCP 公网端口随目标变化」，说明同一源端口访问两个不同的观测地址时得到了不同端口。对端收到的地址可能无法用于这次握手。握手超时或被拒绝时，已通的路径继续工作，TCP 会逐步延长重试间隔。支持公网 IPv6 的线路或一端已有可达的端口映射能提供其他直连机会。

## 隐私与安全

- 两端的反向代理模式都会把 `127.0.0.1` 上的所有 TCP、UDP 服务按原端口共享给网络内的所有成员，包括加入后启动的服务、控制台和邀请服务。无需配置端口，退出网络后停止代理。
- 控制台 API 仍校验启动时生成的会话令牌，邀请服务仍校验邀请凭据。其他仅限本机访问的服务也会对成员开放，请确认它们有合适的访问控制。
- 需要从本机应用主动访问成员虚拟 IP 时，Windows 选择「虚拟网卡」，Android 选择「网络隧道」。
- Cloudflare / Dev Tunnels 仅用于成员发现与初次协商，GitHub OAuth 令牌仅驻留内存。
- 默认内置全球与国内公共 UDP/TCP STUN 服务器池（自动优选低延迟节点并故障切换，覆盖 3478/53/80/443 等多端口）。STUN 服务能看到连接的公网 IP 和端口，只接收映射请求。使用自定义 STUN 列表时，TCP 也只使用该列表，留空将关闭 STUN 观测。
- 昵称与共享头像（96×96 JPEG，上限 8 KiB）仅对同网络成员可见，加密传输。
- 为支持快速重连，应用会在本机设置目录的 `session.json` 中记录上次连接。加入他人网络时记录中包含完整邀请码。离开网络后仍会保留这份记录，可在入口页点击「清除上次会话」删除。请勿分享此文件。
- 请仅加入可信网络。

## 构建

```powershell
# Windows 发布包
./release.ps1

# Android 安装包（可选 -UsbTest -Install）
./build-android.ps1
```

使用 PowerShell 7.3 以上版本、Go 和 Node.js。Android 构建还需要 JDK、Android SDK 36、Build Tools 36.0.0、NDK 28.2.13676358 和 Gradle 8.13。可用 `-Sdk`、`-Gradle`、`-Adb` 指定路径。

`./build-android.ps1 -UsbTest -Install` 会在 USB 连接的 ARM64 真机上运行测试，再安装并启动调试签名的 APK。其中的 `TestTCPSimultaneousOpen` 只用设备回环地址，两端均主动连接，校验双向 16 KiB 数据。电脑可运行 `go test -tags usbtest -count=1 -run '^TestTCPSimultaneousOpen$' ./internal/tcpopen` 做同样检查。

`TestUSBNetwork` 使用临时 USB 转发验证双向收发。若要另测跨网原生 TCP/IPv6，保持两端使用各自的网络，运行 `./build-android.ps1 -NativeTCP6`。这个开关包含常规 USB 测试，并额外运行 `TestUSBNativeTCP6`。额外测试只通过 USB 交换邀请和协商信息，检查唯一的 TCP/IPv6 路径、双向虚拟 IPv4 服务和 32 轮消息。两台设备都需要真实可用的 IPv6 路由。未指定 `-Install` 时不会覆盖手机上的应用。

## 发布版本

把已测试的提交推到 `main`，再推送递增的 `v主版本.次版本.修订号` 标签。例如，发布下一版时执行以下命令。

```powershell
git tag -a v1.0.1 -m 'Losute v1.0.1'
git push origin v1.0.1
```

[Release 工作流](.github/workflows/release.yml) 构建并检查 Windows x64 压缩包和 Android ARM64 安装包，校验正式签名后将两份文件和 `SHA256SUMS.txt` 发布到对应的 GitHub Release。APK 的 `versionName` 取标签去掉 `v` 的部分，`versionCode` 按 `主版本 × 1000000 + 次版本 × 1000 + 修订号` 计算。主版本最大 2099，其余两段最大 999，各段不带前导零。

本地可用 `./build-android.ps1 -ReleaseVersion 1.0.0` 构建未签名 APK。在单独的签名步骤中运行 `./scripts/sign-android.ps1 -Version 1.0.0`。该脚本从环境变量 `ANDROID_KEYSTORE_BASE64` 和 `ANDROID_KEYSTORE_PASSWORD` 读取 Base64 编码的 PKCS#12 密钥库及其密码，密钥别名为 `losute`。GitHub Actions 使用 `apk-signing` 环境的同名密钥。请离线备份原始密钥库及密码，后续升级沿用同一签名。

正式 APK 的签名证书 SHA-256 为 `E1DED34165E7B8A2B78E7BE0231174919E50EC87989DC46A6E2273EB190527DE`。

## 后端开发

从 `internal/netprobe` 查看地址、路由与 DHCP 采集，`internal/discovery` 管理分地址族的探测计划，`pkg/stun` 分析样本，`internal/traversal` 选择穿透方案。`internal/direct` 管理成员和连接，`pkg/route` 调度路径，`internal/vnet` 与 `internal/loopback` 分别处理虚拟网卡和反向代理。

运行 `go test ./internal/architecture` 检查模块依赖边界，`go test ./...` 执行常规回归。`pkg/netsim` 的故障与压力测试可用 `go test ./pkg/netsim` 独立运行。

## 前端开发

在仓库根目录执行 `npm --prefix web ci` 安装依赖，使用 `npm --prefix web run check` 检查类型、模块依赖与格式。运行 `npm --prefix web test` 构建并测试业务逻辑、会话、桌面和手机界面。也可用 `npm --prefix web run test:desktop` 或 `npm --prefix web run test:android` 单独验证一个平台。

浏览器测试使用本地模拟数据，不连接真实网络成员。Windows 默认使用 Edge，也可将 `LOSUTE_TEST_BROWSER` 设为 `chrome`。其他系统默认使用 Playwright 安装的 Chromium。
