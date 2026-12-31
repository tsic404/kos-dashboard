# tests/acceptance

验收用例的可执行形式。目录按被验证的行为命名，设计条目在下表映射，一个目录一个用例。

设计依据：`tsic/kos-design` 仓的 `kos-dashboard/`。用例共用 kosd 的验收装配包
`github.com/tsic404/kosd/tests/integration/harness`：它启动一次性的 API server（envtest），
安装内核对象类，并把控制面、账号表面与页面表面组合成浏览器要访问的那一个控制面。

## 用例

| 目录 | 设计条目 | 项目 |
|---|---|---|
| `desktop_page_reads_every_source/` | DASH-AC-1 / DASH-TC-1 桌面页逐项读取 | 本仓 |
| `desktop_uninstall_cleans_entries/` | DASH-AC-66 / DASH-TC-138 应用卸载清理桌面条目 | 本仓 |
| `DASH-TC-59/` | DASH-AC-29 / DASH-TC-59 删除桌面条目不卸载 | 本仓 |
| `DASH-TC-60/` | DASH-AC-29 / DASH-TC-60 下游改名后条目保持 | 本仓 |
| `DASH-TC-61/` | DASH-AC-30 / DASH-TC-61 关闭全部窗口 | 本仓 |
| `DASH-TC-140/` | DASH-AC-67 / DASH-TC-140 安装、打开与卸载窗口应用 | 本仓 |
| `DASH-TC-141/` | DASH-AC-67 / DASH-TC-141 未声明、未安装与缺字段 | 本仓 |
| `DASH-TC-145/` | DASH-AC-69 / DASH-TC-145 状态转移与关闭否决 | 本仓 |
| `DASH-TC-146/` | DASH-AC-69 / DASH-TC-146 单例、多实例与深链 | 本仓 |
| `DASH-TC-147/` | DASH-AC-69 / DASH-TC-147 错误恢复与工作区 | 本仓 |
| `DASH-TC-148/` | DASH-AC-70 / DASH-TC-148 跨浏览器布局与视口 clamp | 本仓 |
| `DASH-TC-149/` | DASH-AC-70 / DASH-TC-149 布局上限、迁移与版本 | 本仓 |
| `DASH-TC-150/` | DASH-AC-70 / DASH-TC-150 偏好域排除会话状态与数据库降级 | 本仓 |
| `DASH-TC-161/` | DASH-AC-70 / DASH-TC-161 对象、数据库与偏好均无会话状态 | 本仓 |
| `DASH-TC-162/` | DASH-AC-71 / DASH-TC-162 页面渲染、动作与停用 | 本仓 |
| `DASH-TC-163/` | DASH-AC-71 / DASH-TC-163 页面不得成为 iframe 入口 | 本仓 |
| `DASH-TC-164/` | DASH-AC-72 / DASH-TC-164 应用令牌的转交、预检与来源许可 | 本仓 |
| `DASH-TC-165/` | DASH-AC-73 / DASH-TC-165 资产文档的 connect-src | 本仓 |
| `terminal_host/` | DASH-AC-74 / DASH-TC-166 终端入口、转交与拒绝 | 本仓 |
| `DASH-TC-167/` | DASH-AC-75 / DASH-TC-167 桌面与窗口往返 | 本仓 |
| `DASH-TC-168/` | DASH-AC-76 / DASH-TC-168 启动入口可见性 | 本仓 |
| `DASH-TC-169/` | DASH-AC-77 / DASH-TC-169 事件来源与空结果 | 本仓 |
| `DASH-TC-170/` | DASH-AC-78 / DASH-TC-170 窗口降级不丢工作内容 | 本仓 |
| `DASH-TC-171/` | DASH-AC-79 / DASH-TC-171 外观切换与非颜色提示 | 本仓 |
| `KOSD-TC-143/` | KOSD-AC-68 / KOSD-TC-143 升级后的版本化地址 | 本仓 |
| `KOSD-TC-144/` | KOSD-AC-68 / KOSD-TC-144 签名不符不加载 | 本仓 |
| `KOSD-TC-151/` | KOSD-AC-71 / KOSD-TC-151 origin 隔离与凭据边界 | 本仓 |
| `KOSD-TC-152/` | KOSD-AC-71 / KOSD-TC-152 postMessage 来源校验 | 本仓 |
| `KOSD-TC-154/` | KOSD-AC-71 / KOSD-TC-154 权限确认、撤销与审计 | 本仓 |
| `KOSD-TC-160/` | KOSD-AC-71 / KOSD-TC-160 共享 origin 与凭据的负向用例 | 本仓 |
| `KOSD-TC-175/` | KOSD-AC-71 / KOSD-TC-175 postMessage 的实例校验 | 本仓 |
| `KOSD-TC-178/` | KOSD-AC-68 / KOSD-TC-178 子资源凭据的越界、过期、篡改与缺失 | 本仓 |

`DASH-TC-148`、`DASH-TC-149`、`DASH-TC-150` 与 `DASH-TC-161` 的 Go 部分覆盖后端半边：布局偏好域经控制面偏好 API 读写、会话身份取自控制面、BFF 只代理不复制业务规则、50 条与 64 KiB 上限、旧版本迁移与高版本拒绝、视口 clamp 与显示器回退不回写、数据库不可用时偏好不可读写而集群调和不受影响，以及打开集合/z-order/焦点/最小化不进入对象与偏好。浏览器部分覆盖前端半边：外壳按自己的视口与显示器集合读取适配后的布局、把窗口会话的 `layout` 投影写回偏好（固定项经 `pinned` 会话路由）、按控制面信封呈现超限、版本冲突与数据库不可用的拒绝原因，并断言读取到的 clamp/回退值不回写。

`DASH-TC-162` 与 `DASH-TC-163` 的 Go 部分覆盖后端半边：页面声明与注册表、服务端投影逐项的当前值/来源/修改入口/只读原因、动作的 202 已接受与对象引用、幂等重放、进度与终态取自对象状态与条件、随组件启停的入口消失与直接调用被拒、无权限账号的同型拒绝，以及页面与 `App` 的导航与 iframe 边界。浏览器侧渲染由前端半边补齐。

`DASH-TC-164` 覆盖窗口读取的跨域面：无 Cookie 的预检只对已激活应用的入口 origin 放行 GET、HEAD 与 Authorization，预检本身不授权实际请求；实际读取把应用令牌与请求来源原样交给控制面，BFF 与直连的同一读取结果一致；另一应用 origin 与未安装 origin 既不获跨域许可也读不到受保护内容；令牌失效的错误包络由正确来源可读且字段不变；同一有效令牌下的范围外单项读取与写请求，经 BFF 与直连各发一次，得到同一 `permission_denied` 类别、无内容、无副作用，上游 `Authorization` 仍是窗口令牌。`DASH-TC-165` 覆盖资产文档的连接边界：文档响应的 `connect-src` 恰含自身与控制台 origin，声明自有后端时另含该后端 origin，不含其他应用或通配来源，且文档仍只允许控制台嵌入。

`terminal_host`（DASH-TC-166）、`DASH-TC-169` 与 `DASH-TC-170` 的 Go 部分共用 `tests/acceptance/scaffold`：它装配带桌面包的验收控制面、按安装传递发布贡献、写入按角色可见性返回的事件、播种通知产品的外部投递记录，并提供可令事件读取失败的控制面代理。`terminal_host` 断言终端是桌面内建页面而非 iframe 入口：页面按 KOSD-C-53 发布 `presentation`，单页回答带 `terminal-v1` 时浏览器侧挂载内建控件、无权限账号经 BFF 得到与直连控制面相同的拒绝包络、停用组件后入口与会话地址消失而其他页面与窗口不受影响；BFF 的终端转交保留方法、路径、参数、凭据、Origin、Accept、`Idempotency-Key`、状态与包络并逐帧转发，创建、接入、输入、续期与结束的外来、缺失或不透明 `Origin` 一律返回 `403 terminal_forbidden` 且上游零调用（`terminal_host_test.go`）；浏览器侧由同目录 `shell.test.js` 补齐呈现识别：`terminal-v2` 合法但不支持的版本显示版本不兼容且不发会话请求也不渲染通用投影，缺少呈现标识、`terminal-v02` 或 ID 不符时保持普通页面渲染；169 断言通知中心只列获准的窗口内事件及其来源与时间、不含外部投递、空读是带观测时间的空列表而读失败是控制面拒绝、事件流在失败时给出 stale 而不是空事件；170 断言窄视口只 clamp 展示而不回写布局偏好、会话保留两窗地址与未提交内容、最小化后焦点落到可见窗口、恢复宽度与原排列一致。

`DASH-TC-167`、`DASH-TC-168` 与 `DASH-TC-171` 的 Go 部分同样经 `tests/acceptance/front` 与 `scaffold` 驱动 BFF：167 断言窗口几何随拖动与缩放写入会话、贴靠状态与半边矩形、任务栏列出当前工作区的运行窗口、焦点转移与最小化状态，以及固定项只是 dock 布局条目；168 断言应用清单与 launcher 只含激活且获准的贡献、停用组件的条目与深链都不可达、单例第二次选择只置前；171 断言事件类型、原因、消息、来源与时间随投影给出，每个服务端项带观测与新鲜度，访客看不到不可见对象的事件，事件读取失败时是控制面拒绝包络且不泄露对象。

`DASH-TC-59`、`DASH-TC-60` 与 `DASH-TC-61` 随桌面条目类与窗口管理器从 `tsic404/kosd` 迁入；kosd 仓不再保留这些目录。窗口状态机、实例、工作区与会话几何的 Go 用例经 `tests/acceptance/front` 驱动 BFF 的窗口会话路由；用例共用 kosd 的装配包启动一次性 API server（envtest）。

同一目录下的 `shell.test.js` 是用例的浏览器侧部分：它加载外壳模块，用假浏览器与假控制面回答驱动 dock、launcher、iframe 挂载与 `ready` 握手。`go test ./tests/...` 跑 Go 部分，`make js-test` 跑浏览器部分。

`KOSD-TC-175/` 是例外：Go 部分起真实的前端进程（控制面来自 `harness`，应用资产与帧地址由 `front.StartWithAssets` 签发），再用 `node --test` 在同一用例里加载外壳模块、把前端地址与会话注入浏览器侧。两侧驱动同一个前端，断言读的是它自己的窗口会话与实例状态，没有桩应答；判定窗口的时钟由用例通过前端的时间推进端点移动，不靠真实等待。

`KOSD-TC-143`、`KOSD-TC-144`、`KOSD-TC-151`、`KOSD-TC-152`、`KOSD-TC-154`、`KOSD-TC-160` 与 `KOSD-TC-178` 的 Go 部分共用 `tests/acceptance/appwindow`：它启动 kosd 装配包的控制面、登录 Owner、组合部署实际提供的窗口令牌路由，再经 `front.StartWithOptions`（`front.StartWithAssets` 的可选项形式）驱动真实前端。143 断言升级前后两个版本化地址各自返回自己的内容、旧窗口继续运行 v1、卸载后两个地址都不可读；144 断言签名不符、摘要不符、缺签名与过期地址都不加载且不降级，其他应用照常；151 断言 iframe origin 与控制台不同、frame-ancestors 只列控制台、沙箱不含顶层导航、控制台 Cookie 不是应用凭据且控制台读取在应用 origin 上未认证；152 断言异源、缺 nonce、通配来源、未知消息与异实例都不产生令牌或状态变化，正确来源只交付一次令牌；154 断言未确认时调用失败、确认后成功并写审计、撤销后同一窗口立即失败、未声明权限的应用不可用；160 断言控制台同源入口被拒绝、应用 origin 与控制台不同、控制台 Cookie 为 host-only 且不能读取凭据；178 断言另一摘要、另一应用、过期、篡改与缺失的子资源凭据都被拒绝，有效凭据与其余资源照常。各目录的 `shell.test.js` 补浏览器侧：错误窗口、父文档读取与顶层导航、`postMessage` 的 `event.origin` 判定。

## 执行

```sh
make acceptance   # 一条命令跑本目录全部用例，需要 KUBEBUILDER_ASSETS
```

`make acceptance` 会先下载并校验 envtest 资产。只想跑一个用例时：

```sh
KUBEBUILDER_ASSETS=$PWD/bin/envtest go test ./tests/acceptance/desktop_page_reads_every_source/ -count=1 -v
```
