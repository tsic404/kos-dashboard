# 部署与发行

本仓以扩展包发布，与第三方扩展使用同一个包结构和安装通道（KOSD-C-17）。桌面页的取值来自本进程的 BFF 投影，所以包本身不带 UI 资产；浏览器外壳由 BFF 内嵌分发。

## 构建发行物

```sh
make package
```

写出：

- `dist/kos-dashboard-<version>.tar.gz`
- `dist/kos-dashboard-<version>.tar.gz.digest`
- `dist/kos-dashboard-systemcomponent.yaml`

## 部署 BFF

部署清单在 `deploy/kos-dashboard.yaml`，其中的 `ghcr.io/tsic404/kos-dashboard:v0.1.0` 只有在对应提交已由 `main` 推送发布、并显式推送 `v0.1.0` 标签后才会存在；`main` 推送本身只写 `sha-<7 位提交>` 与 `main`。部署前还要按 kosd 的[发布页](https://github.com/tsic404/kosd/blob/main/docs/release.md)完成该包首次公开设置，否则匿名拉取失败。也可由本仓 `Dockerfile` 本地构建。清单已经给出必需输入：`-address`、`-upstream`、`-console-origin`、`-app-assets-root`。

1. 把 `dist/kos-dashboard-<version>.tar.gz` 放到控制面所在节点的 `/var/lib/kosd/packages`。
2. 按实际控制台 origin 和应用资产目录核对清单里的 `-console-origin`、`-upstream`、`-app-assets-root`，再执行 `kubectl apply -f deploy/kos-dashboard.yaml` 提交 Service 与 Deployment。清单只建 ClusterIP Service，集群外不能直接访问；探活要打到这个 Deployment，例如临时端口转发（另开一个终端保持转发）：

   ```sh
   kubectl -n kos-system rollout status deployment/kos-dashboard
   kubectl -n kos-system port-forward deployment/kos-dashboard 18080:8080
   curl -fsS http://127.0.0.1:18080/healthz
   ```

   `port-forward` 把本地端口接到该 Deployment 的 Pod。示例用 18080 以免和本机已运行的 BFF（例如 README 快速开始里的 `go run`）抢 8080；先用 `ss -ltn 'sport = :18080'` 确认它空闲，被占用就换一个空闲端口，并让 `curl` 用同一个端口。端口被别的进程占着时 `port-forward` 会报 `address already in use`，而直接 `curl` 那个端口读到的是另一个进程的应答。也可以从集群内用 `http://kos-dashboard.kos-system.svc:8080/healthz`，或在有入口时用该入口地址。`rollout status` 与 `/healthz` 都只说明 BFF 进程可用，不说明控制面已装载桌面扩展。
3. 执行 `kubectl apply -f dist/kos-dashboard-systemcomponent.yaml` 提交装载声明。这一步只提交声明，**不保证装载成功**：只有扩展运行时为 `desktop-entry` 控制器提供了后端，`DesktopEntry` 对象类与桌面页才注册、组件才转为就绪；缺少后端时组件停在 `Degraded`（条件 `ControllerRuntimeMissing`），桌面投影返回 `capability_missing`。装载后请核对组件就绪，再按 README 的「验证状态与就绪判定」确认真实桌面。

`-frame-origin` 每个已安装窗口应用各一条，取值是该应用声明里的入口 origin。未列出的应用窗口会被 CSP 拒绝，这是 KOSD-F-18 的预期行为，不是缺陷。`-console-origin` 必须是浏览器访问控制台所用的 origin；应用入口不得与它相同。

## 控制器后端

扩展包声明了 `desktop-entry` 控制器及其管理的 `DesktopEntry` 对象类，但包本身不携带控制器运行镜像。部署必须由扩展运行时提供该控制器的后端；缺少时 `SystemComponent` 的条件会报 `ControllerRuntimeMissing`，状态停在 `Degraded`，桌面投影返回 `capability_missing`。不要把 BFF 的 `/healthz` 通过当作桌面控制器已就绪。

## 会话密钥

`KOS_DASHBOARD_SESSION_KEY` 是会话 Cookie 的封装密钥（32 字节，无填充 base64；资产地址签名和同摘要子资源授权凭据共用它）。会话密钥不随清单下发；没有它时进程每次重启生成新密钥，已登录会话随之结束。

## 卸载

删除该 `SystemComponent`：桌面表面随声明消失，其余表面不受影响。重新应用同一个清单即重装，摘要不变的包重复装载是幂等的。
