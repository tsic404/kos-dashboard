# 模块与外壳

## Go 包

| 包 | 职责 |
|---|---|
| `pkg/dock` | 桌面条目对象类（DASH-C-30）、桌面页声明（DASH-C-52）、dock 偏好域（DASH-C-27）、条目生命周期控制器（KOSD-C-19/20） |
| `pkg/backend` | 控制器后端：mTLS 私有端点的 `/readyz`、`/reconcile` 与 `/internal/v1/desktop-entry/inventory:query`、串行轮次、原生 dynamic 客户端与声明范围组装（KOSD-C-106 至 KOSD-C-109、KOSD-C-128） |
| `pkg/wm` | 窗口管理器：状态机、会话窗口集合、几何、z-order、焦点、吸附、工作区与多显示器（DASH-C-74）；布局记录 seam 与迁移的尺寸/布局编解码（DASH-C-27） |
| `pkg/desktop` | 桌面页投影：条目、已安装应用、最近使用与通知中心，逐项带来源（KOSD-C-53） |
| `pkg/apphost` | 窗口应用：`App` 清单装载与校验（KOSD-C-73）、launcher/dock 共用清单、窗口实例与短期应用令牌、`ready` 握手、权限确认与撤销、审计（KOSD-C-75、KOSD-C-14）、资产地址签名与同摘要子资源授权 |
| `pkg/bff` | 会话引导与登录代理、控制面 API 代理与错误包络、事件 SSE、CSRF/CSP、应用宿主路由、静态资产 |
| `pkg/bff/assets/shell` | 浏览器外壳：启动、路由、错误边界、页面注册表导航、桌面页渲染、事件流、dock 与 launcher 界面、应用窗口挂载与 `ready` 握手调用 |
| `cmd/kos-dashboard` | BFF 进程入口 |
| `cmd/package` | 扩展包与系统组件打包入口，`-controller-image` 注入 digest 固定的控制器镜像 |
| `cmd/kos-dashboard-controller` | 桌面条目控制器独立后端进程入口 |

### 条目控制器的宿主契约

条目控制器作为独立后端运行（KOSD-C-106 至 KOSD-C-110），不由 BFF 或控制面进程承载：

- 包声明 `desktop-entry` 控制器、管理的 `DesktopEntry`、观察的内核 `Application`、`runtime.image` 与 `runtime.sharedClassDelete`（`desktop.kos.tsic.top/desktopentries`）；镜像 digest 在打包时由 `cmd/package -controller-image`（或 `make package CONTROLLER_IMAGE=...`）注入 `dock.ControllerImage`。未注入时声明不含 `runtime`，控制面报 `ControllerRuntimeMissing`。共享类删除请求需安装按 KOSD-C-125 批准，未获有效批准时控制面按 KOSD-C-126 报 `ControllerUnavailable`。`runtime.sharedClassDelete` 与引用的 `matchTargetUID: true` 要求 `frameworkVersion` 下限为 `1.3`（KOSD-C-16）。
- 同集群发行安装按声明启动工作负载、专用身份与 Service，经 mTLS 私有 HTTPS 8443 投递。`pkg/backend` 实现 `GET /readyz` 与 `POST /reconcile`（`{group,resource,namespace,name}`），同一控制器串行执行轮次；`BuildWithClient` 用原生 dynamic 客户端和声明写范围组装 `dock.Controller`。
- 控制器读取范围声明本扩展的 `DesktopEntry` 与内核 `Application`（安装获准命名空间）；写范围只有本扩展 API 组。`POST /internal/v1/desktop-entry/inventory:query` 按 KOSD-C-128 对指定命名空间执行完整分页盘点、占位过滤、分类与清理、最终完整重列，只在该最终快照与保留集合一致且无待定占位时返回 `passed`，否则返回 `pending` 或 `source_unavailable`；盘点与调和入口都跳过占位，不写或删占位，也不签发用户授权。失败占位仅在 `write-failure` 非空且无 `write-success` 时成立。
- 触发来自管理的条目类与观察的内核 `Application`（KOSD-C-78、KOSD-C-79）：`spec.owner` 与完整 `spec.applicationRef` 由用户固定路径在创建条目的同一笔写入中写入，控制器不得补写主资源字段；控制器只通过 `desktopentries/status` 维护 `Reconciled` 与 `status.cleanupState`（`legacy_owner_unavailable`、`legacy_unverifiable`）。应用删除、进入卸载或同名 UID 被替换时，控制器按条目 UID 与 `resourceVersion` 条件删除可核对条目并读回确认；应用未就绪时保留条目并给出原因；无法核对归属或引用的遗留条目不自动删除或改绑（DASH-C-30、ADR-059、KOSD-C-107）。
- 控制器只写 `desktop.kos.tsic.top` 组的对象；内核对象与其他扩展的对象只读。

## 浏览器外壳

外壳是原生的 ES 模块，随包分发、无构建步骤、无运行时依赖：

| 模块 | 职责 |
|---|---|
| `api.js` | 控制面 API 客户端；错误包络解码与 CSRF 双提交 |
| `registry.js` | 页面注册表：入口列表、页面读取地址、默认路由 |
| `render.js` | 纯渲染函数：导航、页面、四类展示项、通知已读状态、只读与陈旧标记、按角色裁剪动作入口、错误包络 |
| `recent.js` | 本地源：浏览器存储中的最近使用 |
| `stream.js` | 事件流订阅；断流时保留上次观测并标陈旧 |
| `windows.js` | 浏览器会话的窗口集合客户端：打开、聚焦、状态转移、吸附、工作区、未保存与关窗否决、心跳、崩溃与重启、地址跟随（DASH-C-74） |
| `windowbar.js` | 纯渲染：任务栏（只列当前工作区的运行窗口、新建工作区）、窗口条按状态给出的转移按钮与工作区分组、错误窗口的重启与关闭（DASH-C-74） |
| `windowlayer.js` | 窗口节点层：每个会话窗口一个节点，状态、几何、z-order 与焦点写到节点上；frame 挂在节点正文，状态变化不重建文档（DASH-C-74、KOSD-C-75） |
| `apphost.js` | 应用 frame 宿主：校验签名地址与沙箱，按窗口实例完成 `ready` 握手并只交付一次 `init`，转发应用在上报通道给出的未保存与存活（`unsaved`/`alive`）；加载或存活超时、令牌到期都把 frame 报告给窗口层（KOSD-C-75、DASH-C-74） |
| `legacyremoval.js` | 匿名遗留移除：公开路由与稳定错误码、按原序消费 `selections`、请求 ID 生成、恢复状态分类，以及桌面管理区和受限卸载入口的纯渲染（DASH-C-84、DASH-C-86、DASH-C-88） |
| `app.js` | 外壳状态：会话、注册表、当前页面、动作提交（写入体原样带上）、事件流刷新，以及 dock/launcher 与窗口会话、任务栏、地址、匿名遗留移除面板与按原请求 ID 的结果读回接线 |
| `main.js` | 浏览器入口：把外壳接到文档、事件与浏览器历史上 |

## 依赖

- kosd：控制面 API、会话与偏好存储、扩展声明、控制面页面投影与应用注册表（`github.com/tsic404/kosd`）。BFF 以调用方会话读取 `/api/v1/apps` 作为已安装应用的来源。
- 系统应用：各自贡献页面或窗口应用；桌面只托管，不调用其内部接口。
