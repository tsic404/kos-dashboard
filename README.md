# kos-dashboard

KOS 桌面项目：浏览器桌面与 BFF。它提供桌面、窗口、dock、launcher、应用宿主、通知中心、主题与全局搜索；只经控制面 API 读写，不直接访问运行内核。

- 设计：`tsic/kos-design` 仓的 `kos-dashboard/`（范围、契约、验收、决策记录）。

## 边界

- 桌面条目、桌面页、窗口布局与 dock/launcher 偏好由本项目贡献。
- BFF 只做代理、聚合与静态资产分发，不复制业务规则，不持有集群凭据。
- 窗口交互状态留在浏览器会话；布局进用户偏好；应用内部状态归应用。

## 快速开始

前置：

- 本机有 `go.mod` 声明的 Go 工具链和 `make`。
- 一个运行中的 kosd 控制面，已知其 API 基地址，并有一个可登录账号。
- 控制面已装载本扩展包，且包声明了 digest 固定的控制器镜像、安装已按声明启动 `desktop-entry` 控制器后端并具备 `DesktopEntry` 共享类删除的有效批准（[部署与发行](docs/ops/deploy.md#控制器后端)）；缺少运行声明或后端未就绪时组件停在 `Degraded`（如 `ControllerRuntimeMissing`），共享类删除未获有效批准时组件报 `ControllerUnavailable`，桌面投影返回 `capability_missing`，页面显示该原因，不能当作桌面可用。
- 一个已校验应用包的解包目录。空目录也能启动，但打开窗口需要真实资产，否则资产地址无法分发。

1. 构建并启动 BFF：

   ```sh
   make build
   export KOS_DASHBOARD_SESSION_KEY="$(head -c 32 /dev/urandom | base64 | tr -d '\n=')"
   mkdir -p /tmp/kos-app-assets
   go run ./cmd/kos-dashboard \
     -address :8080 \
     -upstream http://127.0.0.1:8081 \
     -console-origin http://127.0.0.1:8080 \
     -app-assets-root /tmp/kos-app-assets
   ```

   只有 `-console-origin` 和 `-app-assets-root` 是源码强制的必填项，省略任一项进程拒绝启动；`-upstream` 有默认值 `http://127.0.0.1:8081`，省略它不会拒绝启动，但控制面必须真实可达，地址不是默认值时要显式给出。`-console-origin` 必须是浏览器访问控制台所用的 origin，应用入口不得与它相同；本地 BFF 自身即控制台 origin 时填它自己的地址。

2. 检查进程健康：

   ```sh
   curl -fsS http://127.0.0.1:8080/healthz
   ```

   应输出 `{"status":"ok","observedAt":"...","stale":false}`。`observedAt` 是这次应答的观测时刻，健康检查只读进程自身，不读取控制面，因此 `ok` 只证明 BFF 进程在运行，不证明控制面已装载桌面扩展或控制器已就绪。

3. 打开真实桌面入口（本次完整部署未验证，见下）：浏览器访问 `http://127.0.0.1:8080/`，用控制面账号登录。登录后浏览器载入桌面壳，`GET /api/v1/desktop` 返回桌面页投影；控制面未装载桌面扩展或控制器未就绪时，该读取返回可读的 `capability_missing` 等原因，页面不会把它伪装成空桌面。

### 验证状态与就绪判定

四个观察彼此不同，不能互相替代：

| 观察 | 证明什么 | 不证明什么 |
|---|---|---|
| `GET /healthz` 返回 `ok` | BFF 进程自身健康 | 控制面已装载桌面扩展、组件就绪或桌面可用 |
| `SystemComponent` 的 `status.phase` 为 `Ready` | 安装已按包声明启动 `desktop-entry` 控制器后端且 `ControllerReady=True`，组件可用 | 浏览器能打开桌面 |
| `GET /api/v1/desktop` 返回投影 | 装载后的 registry 给出了桌面页，投影读路径有结果 | 组件就绪、控制器在工作或浏览器渲染外观 |
| 浏览器登录后看到桌面页 | 真实桌面终点（README-AC-2） | —— |

组件状态用 `kubectl -n kos-system get systemcomponent kos-dashboard -o jsonpath='{.status.phase}'` 读取。只有 `Ready` 才进入桌面成功分支：`Degraded` 与 `Unavailable` 都不算就绪（例如包摘要不符时是 `Unavailable`），非 `Ready` 时读该对象的条件（例如缺控制器后端时的 `ControllerRuntimeMissing`）定位原因，不要用「非 `Degraded`」代替 `Ready`。

本次自测取到 `GET /healthz` 为 `ok`、`GET /` 返回桌面壳标题；历史完整部署中 `SystemComponent` 曾停在 `Degraded`（条件 `ControllerRuntimeMissing`），`GET /api/v1/desktop` 返回 `capability_missing`，所以**登录后看到真实桌面投影这一成功分支在本次未验证**。本次交付按 KOSD-C-106 为包声明 digest 固定的 `runtime.image`（打包参数注入）、按 KOSD-C-107 声明 `DesktopEntry` 的共享类删除请求并提供独立控制器后端；正式安装下组件 `Ready`、`ControllerRuntimeMissing` 消失及共享类删除批准生效由后续独立验证确认。要复现成功分支，需先满足：控制面已装载带运行声明的本扩展包、安装已启动 `desktop-entry` 控制器后端并批准该共享类删除、组件 `status.phase=Ready`、以及一个可登录账号。组件未 `Ready` 时，不要把 `capability_missing` 或页壳当作桌面可用。

### 启动输入

| 参数 | 语义 |
|---|---|
| `-address` | 浏览器入口监听地址，默认 `:8080` |
| `-upstream` | 控制面 API 基地址，默认 `http://127.0.0.1:8081` |
| `-secure-cookies` | TLS 之后设置会话 Cookie 与应用资产授权 Cookie 的 `Secure` |
| `-frame-origin` | 允许窗口内嵌的应用 origin（KOSD-F-18），默认只允许同源；每个已安装窗口应用各给一次 |
| `-console-origin` | 必填。本进程服务控制台所用的 origin；应用入口与该 origin 相同即声明无效，资产也拒绝在此 origin 分发（KOSD-F-18） |
| `-app-assets-root` | 必填。已校验应用包的解包目录，布局为 `<extension>/<application>/<version>/<digest>/<asset>`，与服务地址的段序一致；签名资产地址只从这里分发（KOSD-C-73） |
| `-asset-address` | 内部资产 HTTPS 监听地址，默认空即不启用。只供集群内 `Service/kos-dashboard-assets` 的 `https:8443` 路径访问，承载 `/app-assets` 与私有就绪探针 `GET /internal/app-assets/ready`（KOSD-C-130） |
| `-asset-tls-dir` | 默认 `/run/kos-dashboard/assets-tls`。安装交付的内部 HTTPS 证书目录，含 `tls.crt`、`tls.key` 与 `ca.crt`；握手使用 `tls.crt`/`tls.key`，就绪探针另要求 `ca.crt` 能验证证书链并覆盖 `-asset-service-dns`（ADM-C-77） |
| `-asset-service-dns` | 默认 `kos-dashboard-assets.kos-system.svc.cluster.local`。内部资产 Service 的完整 DNS 名；就绪探针按它校验证书 SAN（KOSD-C-130） |
| `-app-origins-file` | 默认 `/run/kos-dashboard/app-origins/claims.json`。配置面挂载的 `ConfigMap/kosd-app-origins` `claims.json`；每次就绪检查与资产请求从当前登记加载应用 origin 绑定，无需用户登录预热，撤销或 `draining` 立即失效（KOSD-C-130） |
| `-allow-insecure-app-entries` | 允许 loopback 上的明文 HTTP 应用入口，供本地部署使用（KOSD-C-73） |

`KOS_DASHBOARD_SESSION_KEY` 是会话 Cookie 的封装密钥（32 字节，无填充 base64；资产地址签名和同摘要子资源授权凭据共用它）。未设置时进程生成随机密钥，重启即结束全部会话。

## 文档

- [API 参考](docs/reference/api.md)：BFF 路由、CSRF 与错误包络。
- [部署与发行](docs/ops/deploy.md)：扩展包、部署顺序、会话密钥与卸载。
- [模块与外壳](docs/dev/modules.md)：Go 包、浏览器外壳模块、条目控制器宿主契约与依赖。
- [测试与验收](docs/verification/tests.md)：构建检查、单元/验收用例与外壳用例。

## 非目标

- 不直接访问运行内核；BFF 不复制业务规则，不持有集群凭据。
- 不把控制台会话 Cookie 或集群凭据交给应用。
- 不持久化窗口打开集合、z-order、焦点与最小化状态。
- 不实现文件浏览、应用安装或设置编辑等系统应用功能。

## 兼容锚

以下旧标题锚仍可解析，各自指向内容现在的落点：

- `#现有实现` → [模块与外壳](docs/dev/modules.md)
- `#构建与运行` → 本页[快速开始](#快速开始)
- `#发行制品与部署` → [部署与发行](docs/ops/deploy.md)
- `#api-面` → [API 参考](docs/reference/api.md)
- `#测试` → [测试与验收](docs/verification/tests.md)
- `#依赖` → [模块与外壳](docs/dev/modules.md)
- `#条目控制器的宿主契约` → [条目控制器的宿主契约](docs/dev/modules.md#条目控制器的宿主契约)
- `#桌面条目的写入` → [桌面条目的写入](docs/reference/api.md#桌面条目的写入)

<a id="现有实现"></a><a id="构建与运行"></a><a id="发行制品与部署"></a><a id="api-面"></a><a id="测试"></a><a id="依赖"></a><a id="条目控制器的宿主契约"></a><a id="桌面条目的写入"></a>
