# 部署与发行

本仓以扩展包发布，与第三方扩展使用同一个包结构和安装通道（KOSD-C-17）。桌面页的取值来自本进程的 BFF 投影，所以包本身不带 UI 资产；浏览器外壳由 BFF 内嵌分发。

## 构建发行物

CI 的发行流程从 `main` 推送与 `v*` 标签推送触发，和 BFF 镜像同一套标签口径：

- `publish` 在 `check` 通过后分别构建并推送 `ghcr.io/tsic404/kos-dashboard`（`Dockerfile`）与 `ghcr.io/tsic404/kos-dashboard-controller`（`Dockerfile.controller`，进程入口 `cmd/kos-dashboard-controller`，监听私有 8443）。`main` 推送写 `sha-<7 位提交>` 与 `main`；`v*` 标签只给同一提交已有的 `sha-<7 位提交>` 清单补标签，不重新构建。
- `package` 在 `publish` 之后读取该提交 `ghcr.io/tsic404/kos-dashboard-controller:sha-<7 位提交>` 的清单 digest，以 `CONTROLLER_IMAGE=ghcr.io/tsic404/kos-dashboard-controller@sha256:<digest>` 执行 `make package`，核对包内 `manifest.json` 的控制器 `runtime.image` 等于该引用，并把 `dist/` 作为 `kos-dashboard-release-package` 构建产物上传。步骤摘要列出控制器镜像与包 digest。

控制器镜像首次由 CI 推送后，按 kosd 的[发布页](https://github.com/tsic404/kosd/blob/main/docs/release.md)把该 GHCR 包设为公开，否则集群拉取失败。

本地手工发行时，控制器后端镜像由 `Dockerfile.controller` 构建，推送到集群可拉取的仓库后取得 digest：

```sh
docker build -f Dockerfile.controller -t <registry>/kos-dashboard-controller:<tag> .
docker push <registry>/kos-dashboard-controller:<tag>
```

发布包用 digest 固定的控制器镜像打包：

```sh
make package \
  CONTROLLER_IMAGE=<registry>/kos-dashboard-controller@sha256:<digest>
```

`CONTROLLER_IMAGE` 省略（或直接执行 `make package`）时只打印警告，包不声明控制器运行时，安装后组件停在 `Degraded`（条件 `ControllerRuntimeMissing`）；这是源码树的构建形态，不是发布包。传入标签而非 digest 会被打包器拒绝。

写出：

- `dist/kos-dashboard-<version>.tar.gz`
- `dist/kos-dashboard-<version>.tar.gz.digest`
- `dist/kos-dashboard-systemcomponent.yaml`

合入 `main` 或推送 `v*` 标签后，CI 的 `publish-package` 作业取 `package` 作业上传的 `kos-dashboard-release-package` 产物（已按控制器镜像 digest 构建并核对），把这三份文件按同一版本发布到 `ghcr.io/tsic404/kos-dashboard-package`（标签 `main`、`sha-<提交短码>` 或标签名），可用 `oras pull ghcr.io/tsic404/kos-dashboard-package:<tag>` 取回。BFF 镜像与控制器镜像仍在 `ghcr.io/tsic404/kos-dashboard` 与 `ghcr.io/tsic404/kos-dashboard-controller`，包与镜像分开存放，避免标签互相覆盖。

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
3. 执行 `kubectl apply -f dist/kos-dashboard-systemcomponent.yaml` 提交装载声明。装载后安装身份按声明启动独立控制器后端；后端就绪、入口可接收轮次且权限覆盖声明后组件的 `ControllerReady` 为 True，组件转为 `Ready`。控制器声明了 `DesktopEntry` 的共享类删除请求；安装未提供与之匹配的批准时，控制面按 KOSD-C-126 报 `ControllerUnavailable`，组件不就绪。包没有运行声明（漏传 `CONTROLLER_IMAGE`）时组件停在 `Degraded`（条件 `ControllerRuntimeMissing`），桌面投影返回 `capability_missing`。装载后请核对组件就绪，再按 README 的「验证状态与就绪判定」确认真实桌面。

`-frame-origin` 每个已安装窗口应用各一条，取值是该应用声明里的入口 origin。未列出的应用窗口会被 CSP 拒绝，这是 KOSD-F-18 的预期行为，不是缺陷。`-console-origin` 必须是浏览器访问控制台所用的 origin；应用入口不得与它相同。

## 内部资产 Service 与就绪探针

`deploy/kos-dashboard.yaml` 另建 `Service/kos-dashboard-assets`（唯一端口 `https` 8443，不加入公开 Ingress），并把安装交付的 `Secret/kos-dashboard-assets-tls` 的三个键只读挂到 `/run/kos-dashboard/assets-tls/`，同时把控制面维护的 `ConfigMap/kosd-app-origins` 只读挂到 `/run/kos-dashboard/app-origins/`；进程以 `-asset-address=:8443`、`-asset-tls-dir=/run/kos-dashboard/assets-tls`、`-asset-service-dns=kos-dashboard-assets.kos-system.svc.cluster.local`、`-app-origins-file=/run/kos-dashboard/app-origins/claims.json` 启动（KOSD-C-130、ADM-C-77）。正式安装由 kosadm 创建 Secret 与 Service 并渲染这些启动输入。

内部监听只提供 `/app-assets/...` 与 `GET /internal/app-assets/ready`，其余路径一律 404，不提供壳、`/healthz` 或控制面路由；公开监听对 `/internal/...` 与裸 `/app-assets` 也答 404，不用壳兜底（DASH-C-76）。就绪探针不带用户凭据，每次探测都在本地核对：资产根目录及实际地址下扩展、应用、版本、摘要各层索引可读；验权策略已加载；凭据校验密钥/信任材料已加载，且 `tls.crt`/`tls.key` 与 `ca.crt` 能组成当前有效链、覆盖完整 Service DNS；至少一条从当前 `claims.json`（或会话 registry）加载且状态为 `active` 的应用 origin 绑定已装配，同一 `appID` 可同时持有入口与 `backend.health` 两个 `active` origin，撤销或 `draining` 会移除旧绑定（`-frame-origin` 只有语法合法但未装配应用绑定时不算）；四项全部成立答空体 `204`，否则空体 `503`。`claims.json` 每次探针与资产请求都重新读取，因此 BFF 重启后无需用户登录预热；撤销登记时即使资产目录仍挂载，旧地址也会返回 404，恢复登记后重新可用。TLS 握手只读取 `tls.crt`/`tls.key`，客户端按 CA 与 DNS 校验；探针另行验证 BFF 的 `ca.crt`，其缺失或不可读不影响握手，探针仍能答空体 `503` 并拒绝资产请求，恢复后回到空体 `204`。Secret 轮换后握手与探针看到同一版当前文件。

## 控制器后端

扩展包声明 `desktop-entry` 控制器、其管理的 `DesktopEntry` 对象类（观察内核 `Application`）、`runtime.image`（KOSD-C-106）与 `DesktopEntry` 的 `runtime.sharedClassDelete` 请求（KOSD-C-107；要求框架 API `1.3` 及以上）。同集群发行安装按声明启动独立工作负载、专用 ServiceAccount 与 Service，在私有 HTTPS 8443 暴露：

- `GET /readyz`：可接收轮次时返回 204，否则 503；不产生业务写入（KOSD-C-109）。
- `POST /reconcile`：接收 `{group, resource, namespace, name}` 触发，串行执行一轮条目调和；完成返回 204，目标类越界返回 403，未完成或正在停止返回 503（KOSD-C-109）。
- `POST /internal/v1/desktop-entry/inventory:query`：接收 `{requestId, installationUID, namespace, writeFence}` 的 KOSD-C-128 内部盘点查询；对关闭排空的围栏执行完整分页盘点、分类与清理、最终重列，返回 200 JSON（`gateState` 为 `pending`、`passed` 或 `source_unavailable`，200 本身不表示过门）；请求字段或类型错误返回 400，正在停止返回 503。只供受信入口调用。

入口只接受安装签发并登记的当前启用实例 mTLS 客户端证书。后端以自身身份直连运行内核读取 `Application`、写本扩展 API 组的 `DesktopEntry`；它不持有 BFF 会话密钥，也不使用控制面凭据交付入口——安装传给所有后端的 `-control-plane-url`、`-control-plane-ca` 被接受但不使用。安装传入 `-address :8443`、`-tls-cert`、`-tls-key`、`-client-ca`（证书挂载在 `/var/run/kos/...`）；本地运行可另给 `-kubeconfig`，空值使用集群内身份。

BFF 登录与退出原样递交 kosd 为 `__Host-kos_console_session` 签发的 `Set-Cookie`；四个 `legacy-removal` 公开路由只转发该原 Cookie、`Origin`、正文与请求 ID 到控制面 API 进程的受信入口，不转交 BFF 会话 Cookie 或 `Authorization`（DASH-C-88、DASH-C-89）。

包未声明运行镜像或后端未就绪时，`SystemComponent` 的条件报 `ControllerRuntimeMissing` 等原因；共享类删除请求没有有效安装批准或被拒时按 KOSD-C-126 报 `ControllerUnavailable`。两种情况下组件都不就绪，桌面投影返回 `capability_missing`。不要把 BFF 的 `/healthz` 通过当作桌面控制器已就绪。

## 会话密钥

`KOS_DASHBOARD_SESSION_KEY` 是会话 Cookie 的封装密钥（32 字节，无填充 base64；资产地址签名和同摘要子资源授权凭据共用它）。会话密钥不随清单下发；没有它时进程每次重启生成新密钥，已登录会话随之结束。

## 卸载

删除该 `SystemComponent`：桌面表面随声明消失，其余表面不受影响。重新应用同一个清单即重装，摘要不变的包重复装载是幂等的。
