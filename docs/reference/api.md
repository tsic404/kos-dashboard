# BFF API 参考

本页列出 `cmd/kos-dashboard` 对外提供的路由。`/api/v1/*` 的控制面代理把上游应答与错误包络原样透传（KOSD-C-12）。

## 会话与写请求

- 登录成功后，BFF 把控制面令牌封进 `kos_bff_session` Cookie，并下发 `kos_bff_csrf` Cookie。
- 写请求需要 `X-CSRF-Token`，其值取自 `kos_bff_csrf`。会话 Cookie 单独不能完成写操作。
- 应用令牌的读取代理不要求会话 Cookie，也不替换令牌（KOSD-C-75、KOSD-C-87）。

## 路由

| 路由 | 语义 |
|---|---|
| `POST /api/v1/auth/login` | 登录代理；令牌留在 BFF 的密封 Cookie 里，响应不回传令牌（KOSD-C-63） |
| `POST /api/v1/auth/logout` | 退出代理并清除会话 Cookie |
| `GET /api/v1/desktop` | 桌面页投影（DASH-C-52） |
| `GET /api/v1/desktop/shortcuts?namespace=&application=` | 当前会话账号在该程序实例上的本人桌面条目：`items` 每项含条目标识 `id`、稳定实例引用 `instanceRef` 与显示名 `displayName`；两个参数都必填，账号取自会话、不接受代查。无本人条目答 `"items": []`（非 `null`）；实例不可见或不存在时不披露条目，同样答空集合；只有条目来源不可读时才保留控制面拒绝（DASH-C-84、DASH-AC-83） |
| `GET /api/v1/stream` | 事件 SSE；读取失败时保留上次观测并标陈旧（KOSD-C-13、KOSD-C-64） |
| `GET /api/v1/apps` | launcher 与 dock 共用的应用清单；只列已安装、清单有效的 `App`，同时给出被拒项与原因（DASH-C-30、KOSD-C-73） |
| `GET /api/v1/apps/{id}` | 单个应用 |
| `POST /api/v1/apps/{id}/windows` | 打开窗口：返回清单默认尺寸、实例模式、沙箱与签名资产地址；`single` 在每个浏览器会话内只一处，`window.hasToken` 标注该实例是否已交付令牌，供刷新后先关旧实例再开新实例（DASH-C-30、DASH-C-74、KOSD-C-73、KOSD-C-75） |
| `GET /api/v1/windows` | 本账号的窗口实例与状态；应用卸载后已打开窗口为 `error`（DASH-C-30） |
| `POST /api/v1/windows/{window}/handshake` | 控制台侧 `ready` 握手：校验 origin、nonce 与消息结构后交付一次 `init`（KOSD-C-75） |
| `DELETE /api/v1/windows/{window}` | 关窗并撤销令牌（KOSD-C-75） |
| `GET /api/v1/apps/{id}/permissions` | 应用声明的能力与账号确认状态 |
| `PUT/DELETE /api/v1/apps/{id}/permissions/{permission}` | 确认或撤销能力；撤销立即失效当前窗口（KOSD-C-75） |
| `POST /api/v1/windows/{window}/capabilities/{permission}` | 使用一项能力并写审计；未确认返回 `consent_required`（KOSD-C-75、KOSD-C-14） |
| `GET /api/v1/deep-links?path=` | 深链解析；未声明或不存在的应用不创建窗口（DASH-C-30） |
| `GET /app-assets/{extension}/{app}/{version}/{digest}/{path}` | 应用 UI 资产：按扩展、应用、版本与包摘要寻址，校验绑定扩展、应用、版本、摘要与到期的短期签名；入口文档成功分发后为同摘要的相对子资源留下作用域限于资产路由、HttpOnly、Host-only 的短期授权凭据，跨摘要、跨应用、过期或篡改一律拒绝；只在应用 origin 上分发，不在控制台 origin 提供（KOSD-C-73、KOSD-F-18） |
| `GET /api/v1/dock` | 账号的 dock 布局与按固定顺序排列的应用；未写入时答默认值（DASH-C-27、DASH-C-30） |
| `GET /api/v1/launcher` | 账号的 launcher 布局与应用列表；未写入时答默认值（DASH-C-27） |
| `GET /api/v1/desktop/windows` | 本浏览器会话的窗口集合：窗口、工作区、当前工作区的任务栏、焦点窗口的地址与每个窗口的应用实例（DASH-C-74） |
| `POST /api/v1/desktop/windows` | 按清单默认值打开窗口；单例重复打开与同一深链只聚焦，多实例每个新深链一处实例（DASH-C-74、KOSD-C-73） |
| `DELETE /api/v1/desktop/windows/{window}` | 请求关窗；未保存时第一次被否决（`close_vetoed`），再次请求销毁窗口与 iframe（DASH-C-74） |
| `POST /api/v1/desktop/windows/{window}/focus` | 置顶并切换焦点；地址跟随焦点窗口（DASH-C-74） |
| `PUT /api/v1/desktop/windows/{window}/state` | 状态转移：`minimized` / `normal` / `maximized` / `fullscreen` / `snapped`（带 `edge` 与 `viewport`），恢复回原边界（DASH-C-74） |
| `PUT /api/v1/desktop/windows/{window}/bounds` | 普通窗口的移动与缩放（会话内几何，布局单负责持久化） |
| `PUT /api/v1/desktop/windows/{window}/workspace` | 把窗口移入工作区 |
| `PUT /api/v1/desktop/windows/{window}/unsaved` | 记录应用报告的未保存状态，驱动一次关闭否决 |
| `POST /api/v1/desktop/windows/{window}/heartbeat` | 窗口心跳；首次心跳之后超时未再心跳进入 `error`（DASH-C-74） |
| `POST /api/v1/desktop/windows/{window}/crash` | 窗口崩溃进入 `error`，提供重启与关闭 |
| `POST /api/v1/desktop/windows/{window}/restart` | 重启错误窗口：实例键不变，应用实例与令牌换新（DASH-C-74） |
| `GET/POST /api/v1/desktop/workspaces` | 列出工作区 / 切换当前工作区；任务栏只列当前工作区的窗口（DASH-C-74） |
| `/api/v1/*` | 控制面 API 代理；响应与错误包络原样透传（KOSD-C-12） |
| `/api/v1/*`（`Authorization: Bearer`） | 窗口应用令牌的读取代理：不要求会话 Cookie、不替换令牌，来源按应用入口 origin 精确许可（DASH-C-75、KOSD-C-87） |
| `GET /healthz` | 自身健康，带观测时间 |
| `/` | 浏览器入口与静态资产 |

## 桌面条目的写入

桌面条目不新增 BFF 路由：浏览器按 `DASH-C-82` 经控制面 API 提交 `POST/PUT/DELETE /api/v1/resources/DesktopEntry...`，BFF 在转发前判定并改写（`pkg/bff/shortcutwrites.go`）。守卫按 API 组与 kind 共同识别本产品类；`apiVersion` 按控制面同样的键与类型读取，缺失或无法确认时一律按本产品类处理，同名异组的其他扩展类才原样转发（不读取 dashboard 组、不改写归属、不注入版本条件）。

- 归属：条目的 `spec.owner` 由 BFF 写成会话账号，报文体里的值被忽略；读接口也只返回该账号的条目。
- 目标：固定只接受对当前会话可见的程序实例；改写与移除先读条目，属于他人的条目由 BFF 拒绝，404 不区分「不可见」与「不存在」。目标可见性取 `KOSD-C-59` 的会话可见实例，**不声称已消费 `KOSD-C-119` 的启动投影**：平台尚未提供该投影（跨仓已知限制，另行跟进），本节也不据此推断首次就绪。
- 版本：改写与移除的生效条件（`If-Match`，或 PUT 体的 `metadata.resourceVersion`）必须等于刚读到的 `resourceVersion`；不匹配时 BFF 直接 409 且不提交，未带条件的请求补上该版本。读取之后条目又被改动时，由控制面答冲突，BFF 原样转发、不重试。
- 结果：控制面的受理（`202` 与占位引用，`KOSD-C-105`）原样回传；受理不等于完成，条目只有出现在正式投影后才会被读接口返回。执行路径不可用时控制面答 `503 extension_write_unavailable`，BFF 不回退、不换身份重试（`KOSD-C-103`、`KOSD-C-104`）。「以安装实例独立执行身份提交」的同版运行证据依赖平台基线升级（本仓锁定的 kosd 早于 `pkg/writeexec`），**未在本版验证**。
- 角色：条目类的写者按 C-59 默认是全局 Owner；类级授权无法表达「只写本人条目」，因此不再放宽到其他角色，本人限制由上面的受信写路径执行。
- 集合写入：`POST /api/v1/plan-requests`、`POST /api/v1/apply-requests` 的 `objects` 里若含桌面条目，BFF 直接拒绝（该路径没有逐条的归属与目标判定）；不含桌面条目的集合写入不受影响。
- 升级：本版本之前写入的条目没有 `spec.owner`。这类条目不进入任何账号的本人读取（含全局 Owner），BFF 也不本地拦下对它的写入：改写与移除照常带上 `If-Match` 交控制面按其自身规则裁定，报文体若指定了归属则被拒绝，BFF 不会把条目改成某个账号的。
