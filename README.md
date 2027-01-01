<p align="center">
  <img src="web/public/losute.png" alt="Losute 猫娘头像" width="128" height="128">
</p>

<h1 align="center">Losute</h1>

<p align="center">适用于 Windows 和 Android 的点对点虚拟局域网</p>

<p align="center">
  <a href="https://github.com/ProjectEio/Losute/releases/latest/download/Losute-Windows-amd64.zip">Windows x64</a> ·
  <a href="https://github.com/ProjectEio/Losute/releases/latest/download/Losute-Android-arm64.apk">Android ARM64</a> ·
  <a href="https://github.com/ProjectEio/Losute/releases">版本记录</a> ·
  <a href="https://github.com/ProjectEio/Losute/issues">问题反馈</a>
</p>

使用一个邀请码，就能让不同网络里的电脑和手机通过虚拟 IP 互相访问。你可以在手机上预览电脑里的开发站点，也可以和朋友一起使用支持局域网联机的应用。

- **对等组网**　每个网络最多支持 254 台设备。任何成员都可以邀请新设备，创建者离开后其他成员保留原有地址。
- **多路径传输**　在 IPv4 和 IPv6 上探测 UDP 与 TCP 连接，根据延迟和丢包情况动态选择路径。
- **加密转发**　设备优先直连。直连受限时，其他在线成员可以转发端到端加密的数据。

## 快速开始

1. 在 Windows 上选择「虚拟网卡」，在 Android 上选择「网络隧道」。
2. 在一台设备上创建网络，将邀请码发给可信成员。其他设备选择「加入网络」并粘贴邀请码。
3. 在成员列表中找到对方的虚拟 IP，使用原服务端口访问。例如，电脑上的网页服务监听 `10.0.42.2:8080` 时，手机可以直接打开 `http://10.0.42.2:8080`。

> [!WARNING]
> 「反向代理」会向所有成员开放本机 `127.0.0.1` 上的全部 TCP 和 UDP 服务。启用前请确认这些服务允许其他成员访问。

## 从源码构建

在 Windows x64 上使用 PowerShell 7.3+、[Go](go.mod) 和 Node.js 26。构建 Android 版还需要 JDK 21、Android SDK 36、Build Tools 36.0.0、NDK 28.2.13676358 和 Gradle 8.13。

```powershell
./release.ps1        # Windows x64
./build-android.ps1  # Android ARM64 调试版
```

构建产物位于 `bin/`。正式版由 [GitHub Actions](.github/workflows/release.yml) 在推送版本标签时构建和发布。
