<p align="center">
  <img src="web/public/losute.png" alt="Losute" width="128" height="128">
</p>

<h1 align="center">Losute</h1>

<p align="center">适用于 Windows 和 Android 的虚拟局域网</p>

<p align="center">
  <a href="https://github.com/ProjectEio/Losute/releases/latest/download/Losute-Windows-amd64.zip">Windows</a> ·
  <a href="https://github.com/ProjectEio/Losute/releases/latest/download/Losute-Android-arm64.apk">Android</a> ·
  <a href="https://github.com/ProjectEio/Losute/releases">版本记录</a> ·
  <a href="https://github.com/ProjectEio/Losute/issues">问题反馈</a>
</p>

- **对等组网**　任何成员都可以邀请新设备，无中心节点式自动扩展。
- **多路径传输**　根据延迟和丢包情况动态选择路径，自动扩展可用路径。
- **加密转发**　设备优先直连，其他在线成员可以转发端到端加密的数据。

## 快速开始

1. 在 Windows 上选择「虚拟网卡」，在 Android 上选择「网络隧道」。
2. 创建网络，将房间令牌发给可信成员。其他设备选择「加入网络」并粘贴令牌。
3. 在成员列表中找到对方的虚拟 IP，使用原服务端口访问。

房间令牌长期有效。在线成员轮流维护一个[邀请入口](https://github.com/ProjectEio/LosuteServer)，值守成员掉线后由其他成员接管。所有人离线后，下一位加入的成员可以用原令牌恢复房间。暂停本机值守不会撤销令牌。

Windows 可在设置中开启「开机自启」，登录后在托盘静默运行。退出程序后，下次启动会自动返回原房间。选择「离开网络」可停止自动恢复。

> [!WARNING]
> 「反向代理」会向所有成员开放本机 `127.0.0.1` 上的全部 TCP 和 UDP 服务。启用前请确认这些服务允许其他成员访问。


## Thanks

## 目标
最大化利用带宽和网络节点实现整个网络高效交换