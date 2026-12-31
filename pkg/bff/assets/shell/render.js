// The document the shell writes. Every function here is pure: it takes the
// data the control-plane API answered and returns the HTML the browser shows,
// so the rendered page can be judged without a DOM.

import { escapeHtml, glyphOf } from "./html.js";
import { iconURL } from "./apps.js";
import { renderDock } from "./dock.js";
import { renderLauncher } from "./launcher.js";
import { renderTaskbar } from "./windowbar.js";
import { DESKTOP_PAGE_ID, pagesOf } from "./registry.js";
import { renderTerminalIncompatible, renderTerminalSurface, terminalSurfaceOf } from "./terminal.js";
import {
  renderLegacyPanel,
  renderLegacyProbe,
  uninstallBlockedReason,
  uninstallHasLegacyBlocker,
  uninstallOutcomeBlocked,
} from "./legacyremoval.js";
import {
  APP_CENTER_PAGE_ID,
  DEFAULT_TARGET_NAMESPACE,
  REASON_NO_INSTALL_ENTRY,
  catalogueEntryKey,
  catalogueStatus,
  configStructure,
  fieldHelp,
  fieldLabel,
  fieldTypeLabel,
  formatInstallValue,
  isCatalogueRecord,
  isDesktopRecord,
  truthyValue,
} from "./install.js";

const SOURCE_LABELS = {
  object: "对象源",
  computed: "计算源",
  metric: "指标源",
  probe: "探测源",
  read: "读取源",
  local: "本地源",
  database: "数据库源",
};

const LOCATION_LABELS = { desktop: "桌面", panel: "面板", window: "窗口" };
const ROLE_LABELS = { Owner: "所有者", Member: "成员", Guest: "访客" };
// ROLE_RANK orders the roles the control plane serves (KOSD-C-59): a role
// performs every action the roles below it may perform.
const ROLE_RANK = { Guest: 1, Member: 2, Owner: 3 };
const VISIBILITY_LABELS = { everyone: "所有人", owner: "仅所有者" };
const EMPTY = "暂无数据";
// The app-center page names its own empty states (APPSTORE-C-84); the generic
// page empty would make discovery and program management indistinguishable.
const EMPTY_INSTALLED = "暂无已安装程序";
const EMPTY_DISCOVERY = "暂无可见目录条目";
const MAX_VALUE_COLUMNS = 6;
// NESTED_DEPTH bounds how deep a cell expands nested records; beyond it the
// value is shown as its JSON form rather than an unreadable chain of lists.
const NESTED_DEPTH = 3;
// INSTALL_STEPS are the three steps every install view marks current
// (APPSTORE-C-82, APPSTORE-C-83).
const INSTALL_STEPS = ["配置参数", "核对计划", "读取结果"];

// sourceLabel names one of the seven source types (KOSD-C-53).
export function sourceLabel(source) {
  return SOURCE_LABELS[source] || source || "未知来源";
}

// roleAllows reports whether one session role may submit an action that names
// requiredRole. An unknown role or an unknown requirement fails closed, so the
// shell never offers a write the control plane would refuse (KOSD-C-59).
export function roleAllows(sessionRole, requiredRole) {
  if (!requiredRole) return true;
  if (!Object.prototype.hasOwnProperty.call(ROLE_RANK, requiredRole)) return false;
  return (ROLE_RANK[sessionRole] || 0) >= ROLE_RANK[requiredRole];
}

// access is what one page render knows about the caller: the actions the page
// declared, the session's role, whether the page is read-only, the action being
// submitted right now, the row whose history is being read and the row whose
// preflight is open.
function accessOf(page, session, pending = "", changes = null, preflight = null, extras = null) {
  return {
    pageId: page && page.id ? page.id : "",
    actions: Array.isArray(page.actions) ? page.actions : [],
    role: session && session.role ? session.role : "",
    username: session && session.username ? session.username : "",
    readOnly: Boolean(page && page.readOnly),
    readOnlyReason: page && page.readOnlyReason ? page.readOnlyReason : "",
    pending: pending || "",
    busy: Boolean(pending),
    changes: changes || null,
    preflight: preflight || null,
    extras: extras || {},
    install: extras && extras.install ? extras.install : null,
  };
}

// permits reports whether the page declares the action and the role may submit
// it. An action the payload does not declare, and every action of a read-only
// page, is never offered (DASH-C-22, KOSD-C-53).
function permits(access, actionId) {
  if (!actionId) return false;
  if (access && access.readOnly) return false;
  const actions = access && Array.isArray(access.actions) ? access.actions : [];
  const action = actions.find((candidate) => candidate.id === actionId);
  if (!action) return false;
  return roleAllows(access.role, action.requiredRole);
}

// actionOf resolves one declared action by identity.
function actionOf(access, actionId) {
  const actions = access && Array.isArray(access.actions) ? access.actions : [];
  return actions.find((candidate) => candidate.id === actionId) || null;
}

function locationLabel(location) {
  return LOCATION_LABELS[location] || location || "";
}

function roleLabel(role) {
  return ROLE_LABELS[role] || role || "";
}

function visibilityLabel(visibility) {
  return VISIBILITY_LABELS[visibility] || visibility || "";
}

function pad(value) {
  return String(value).padStart(2, "0");
}

// formatTime renders one observation moment; an unreadable value renders
// nothing rather than a wrong time.
function formatTime(value) {
  if (!value) return "";
  const moment = new Date(value);
  if (Number.isNaN(moment.getTime())) return "";
  return `${moment.getFullYear()}-${pad(moment.getMonth() + 1)}-${pad(moment.getDate())} ${pad(moment.getHours())}:${pad(moment.getMinutes())}`;
}

// renderBoot is the state before the session is known.
export function renderBoot() {
  return `<p class="booting" data-state="booting">正在载入桌面…</p>`;
}

// renderLogin is the sign-in form the shell shows when the session is refused
// (KOSD-C-63). The BFF keeps the control-plane token out of this exchange.
export function renderLogin({ error } = {}) {
  return `
<form class="login" data-form="login">
  <h1>KOS 桌面</h1>
  <p class="hint">使用控制面账号登录。</p>
  ${error ? renderFailure(error) : ""}
  <label>账号<input name="username" autocomplete="username" required></label>
  <label>口令<input name="password" type="password" autocomplete="current-password" required></label>
  <button type="submit">登录</button>
</form>`;
}

// renderPasswordChange is the first-login gate KOSD-C-63 requires:
// the one-time password cannot reach the desktop until it is replaced.
export function renderPasswordChange({ username = "", error = null, pending = false } = {}) {
  return `
<form class="login password-change" data-form="change-password">
  <h1>首次登录必须修改口令</h1>
  <p class="hint">账号 <strong>${escapeHtml(username)}</strong> 仍在使用一次性口令。修改后才能进入桌面。</p>
  ${error ? renderFormFailure(error, "password-change") : ""}
  <label>当前口令<input name="currentPassword" type="password" autocomplete="current-password" required></label>
  <label>新口令<input name="newPassword" type="password" autocomplete="new-password" required></label>
  <label>确认新口令<input name="confirmPassword" type="password" autocomplete="new-password" required></label>
  <button type="submit"${pending ? ' disabled data-pending="true"' : ""}>${pending ? "正在提交…" : "修改口令并进入桌面"}</button>
  <button type="button" data-action="logout">退出登录</button>
</form>`;
}

// renderFormFailure shows a control-plane refusal inside a form without the
// page-level retry control, so a refusal keeps the user's focus and inputs.
function renderFormFailure(failure, kind = "form") {
  const code = failure && failure.code ? failure.code : "internal";
  const message = failure && failure.message ? failure.message : "请求失败";
  const stage = failure && failure.stage ? ` · ${escapeHtml(failure.stage)}` : "";
  return `<section class="failure" data-form-failure="${escapeHtml(kind)}" data-code="${escapeHtml(code)}">
  <p class="message">${escapeHtml(message)}</p>
  <p class="detail">${escapeHtml(code)}${stage}</p>
</section>`;
}

// renderShell is the desktop: the wallpaper and shortcuts, the start menu, the
// centred taskbar with the tray, and — when a native page is open — that page's
// surface. There is no global top bar and no side navigation (DASH-C-77,
// ADR-046).
export function renderShell(state) {
  const { pageId, page, error } = state;
  const pages = pagesOf(state.registry);
  const onDesktop = pageId === DESKTOP_PAGE_ID || pageId === "";
  const content = onDesktop ? renderDesktop(state, pages) : renderPageSurface(state, pages);
  const dockHTML = state.dock === undefined
    ? ""
    : renderDock({ dock: state.dock, apps: state.apps, windows: state.windows, menu: state.dockMenu });
  // The taskbar lists the current workspace's running windows, limited to the
  // windows this page mounted: a page load restores no open set (DASH-C-74).
  const mounted = (state.windows || []).map((window) => window.id);
  const taskbar = state.windowSession
    ? renderTaskbar(state.windowSession, {
        mounted,
        apps: state.apps,
        dockHTML,
        trayOpen: Boolean(state.trayOpen),
        desktopShown: Boolean(state.desktopShown),
        now: new Date(),
      })
    : "";
  const launcher = renderLauncher({
    launcher: state.launcher,
    apps: state.apps,
    windows: state.windows,
    recent: state.recent,
    query: state.launcherQuery,
    open: state.launcherOpen,
    refusals: state.refusals,
    pages,
  });
  return `
<div class="shell" data-route="${escapeHtml(pageId || "")}" data-theme="${state.theme === "dark" ? "dark" : "light"}" data-narrow="${Boolean(state.isNarrow)}">
  ${content}
  ${launcher}
  ${taskbar}
  ${state.trayOpen ? renderTrayPanel(state) : ""}
  ${state.surfaceError ? renderSurfaceError(state.surfaceError) : ""}
</div>`;
}

// renderDesktop renders the wallpaper and the account's shortcuts: the desktop
// entries the projection answered, the native pages the registry lists and the
// installed window applications (DASH-C-52, DASH-C-77).
function renderDesktop(state, pages) {
  const shortcuts = [];
  const apps = Array.isArray(state.apps) ? state.apps : [];
  const appsByID = new Map(apps.map((app) => [app.id, app]));
  for (const entry of recordsOf(itemValue(state.page, "entries"))) {
    if (!entry || typeof entry.application !== "string") continue;
    shortcuts.push({
      kind: "app",
      id: entry.application,
      name: entry.displayName || entry.application,
      available: entry.isAvailable !== false,
      reason: entry.reason || "应用不可用",
      icon: iconURL(appsByID.get(entry.application)),
    });
  }
  for (const page of pages) {
    if (page.id === DESKTOP_PAGE_ID) continue;
    shortcuts.push({ kind: "page", id: page.id, name: page.title || page.id, available: true, icon: "" });
  }
  for (const app of apps) {
    if (shortcuts.some((shortcut) => shortcut.kind === "app" && shortcut.id === app.id)) continue;
    shortcuts.push({ kind: "app", id: app.id, name: app.name || app.id, available: true, icon: iconURL(app) });
  }
  const tiles = shortcuts.map(renderShortcut).join("");
  return `
<main class="desktop-surface" data-desktop>
  ${renderWallpaper()}
  <section class="desktop-shortcuts" aria-label="桌面快捷方式">
    <h1 class="sr-only">KOS 桌面</h1>
    <div class="desktop-icons">${tiles || `<p class="empty">${EMPTY}</p>`}</div>
    ${renderLegacyPanel(state.legacy)}
  </section>
  <div class="brand-stamp" aria-hidden="true"><b>KOS ORBIT</b><span>KOS 桌面</span></div>
  ${state.error ? `<div class="desktop-error">${renderFailure(state.error)}</div>` : ""}
</main>`;
}

// renderShortcut renders one desktop tile. A page opens its native surface; a
// window application opens or focuses its window.
function renderShortcut(shortcut) {
  const action = shortcut.kind === "page"
    ? `data-nav="${escapeHtml(shortcut.id)}"`
    : `data-open-app="${escapeHtml(shortcut.id)}"`;
  const blocked = shortcut.available
    ? ""
    : ` disabled data-unavailable="true" title="${escapeHtml(shortcut.reason)}"`;
  const reason = shortcut.available
    ? ""
    : `<span class="shortcut-reason">${escapeHtml(shortcut.reason)}</span>`;
  const tile = shortcut.icon
    ? `<img class="app-icon" src="${escapeHtml(shortcut.icon)}" alt="" loading="lazy">`
    : `<span class="app-icon app-icon-text tone-${toneOf(shortcut.id)}" aria-hidden="true">${glyphOf(shortcut.id, firstCharacter(shortcut.name))}</span>`;
  return `<button type="button" class="desktop-app" data-shortcut="${shortcut.kind}:${escapeHtml(shortcut.id)}" ${action}${blocked}>
    ${tile}
    <span class="shortcut-label">${escapeHtml(shortcut.name)}</span>
    ${reason}
  </button>`;
}

// renderWallpaper renders the decorative desktop background. The ribbons are
// inline vector shapes, not an external image.
function renderWallpaper() {
  return `<div class="wallpaper" aria-hidden="true">
  <svg viewBox="0 0 1440 900" preserveAspectRatio="xMidYMid slice">
    <defs>
      <linearGradient id="kos-ribbon-a" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#7f9ef0"/><stop offset="1" stop-color="#3c63d8"/></linearGradient>
      <linearGradient id="kos-ribbon-b" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#b9ccff"/><stop offset="1" stop-color="#5f83ea"/></linearGradient>
      <linearGradient id="kos-ribbon-c" x1="0" y1="1" x2="1" y2="0"><stop offset="0" stop-color="#2f4fb6"/><stop offset="1" stop-color="#8fb0ff"/></linearGradient>
    </defs>
    <path d="M-120 760 C 260 470, 560 430, 860 560 S 1300 820, 1560 560 L 1560 980 L -120 980 Z" fill="url(#kos-ribbon-a)" opacity="0.9"/>
    <path d="M-100 560 C 280 320, 620 340, 920 500 S 1340 700, 1540 470 L 1540 640 C 1300 840, 960 680, 700 580 S 220 520, -100 700 Z" fill="url(#kos-ribbon-b)" opacity="0.6"/>
    <path d="M140 900 C 440 630, 760 580, 1080 680 S 1420 840, 1540 740 L 1540 980 L 140 980 Z" fill="url(#kos-ribbon-c)" opacity="0.75"/>
    <path d="M240 0 C 560 190, 900 150, 1440 300 L 1440 0 Z" fill="url(#kos-ribbon-b)" opacity="0.35"/>
  </svg>
</div>`;
}

// renderPageSurface renders one native page in its own surface above the
// desktop. It is the terminal's host boundary as much as the task manager's
// page: the shell renders the projection, never an iframe (DASH-C-52).
function renderPageSurface(state, pages) {
  const { pageId, page, session, error } = state;
  const isListed = pages.some((entry) => entry.id === pageId);
  const pendingKey = state.pending && state.pending.pageId === pageId ? state.pending.key : "";
  let body = "";
  const surface = page ? terminalSurfaceOf(page) : { kind: "plain" };
  if (page && surface.kind === "terminal") {
    // The terminal page is drawn by the shell's own built-in control; its
    // projection items are never rendered as an ordinary page (DASH-C-87).
    body = state.terminal ? renderTerminalSurface(state.terminal, session && session.role ? session.role : "") : "";
  } else if (page && surface.kind === "incompatible") {
    body = renderTerminalIncompatible(surface.version);
  } else if (page) {
    body = renderPage(page, session, pendingKey, state.changes, state.preflight, {
      ...pageExtras(state),
      install: state.install || null,
    });
  }
  else if (!error) body = isListed ? `<p class="loading" data-state="loading">正在读取页面…</p>` : renderNoPages();
  const content =
    (state.answer ? renderActionAnswer(state.answer) : "") + (error ? renderFailure(error) : "") + body;
  const listed = pages.find((entry) => entry.id === pageId);
  const title = page ? page.title : listed ? listed.title : "页面";
  return `
<main class="page-surface" data-page-surface data-route="${escapeHtml(pageId || "")}">
  <header class="page-surface-bar">
    <button type="button" class="dock-btn surface-home" data-command="desktop" aria-label="返回桌面">桌面</button>
    <span class="page-surface-title">${escapeHtml(title)}</span>
  </header>
  <div class="page-area">${content}</div>
</main>`;
}

// pageExtras carries the anonymous-removal surfaces the page surface renders
// beside its own rows (DASH-C-86, DASH-C-88).
function pageExtras(state) {
  return {
    targetLegacy: state.targetLegacy || null,
    blockedLegacy: state.blockedLegacy || {},
    uninstallNotice: state.uninstallNotice || {},
  };
}

// itemValue reads one display item's value out of a page projection.
function itemValue(page, id) {
  const items = page && Array.isArray(page.items) ? page.items : [];
  const item = items.find((entry) => entry && entry.id === id);
  return item ? item.value : null;
}

// toneOf picks one of the palette tones from an identity, so a shortcut never
// needs a stored colour.
function toneOf(value) {
  let hash = 0;
  for (const character of String(value)) hash = (hash * 31 + character.codePointAt(0)) % 6;
  return hash;
}

function firstCharacter(value) {
  const text = String(value ?? "").trim();
  return text ? text.slice(0, 1) : "?";
}

// renderTrayPanel renders the system tray's panel (DASH-C-77, DASH-C-79): the
// notification centre's recent events, the desktop appearance entry, the
// session identity and the way out. The panel fails independently of the
// desktop: an unreadable event source still leaves the close entry and the
// appearance switch reachable.
function renderTrayPanel(state) {
  const session = state.session || { username: "", role: "" };
  const theme = state.theme === "dark" ? "dark" : "light";
  return `
<aside class="tray-panel" data-tray-panel>
  <header class="tray-header">
    <h2>通知中心</h2>
    <button type="button" data-command="tray-close">关闭</button>
  </header>
  <p class="account" data-username="${escapeHtml(session.username)}" data-role="${escapeHtml(session.role)}">${escapeHtml(session.username)} · ${escapeHtml(roleLabel(session.role))}</p>
  <section class="appearance" data-appearance>
    <p class="tray-title">桌面外观</p>
    <button type="button" data-command="theme" data-theme="light" aria-pressed="${theme === "light"}">浅色</button>
    <button type="button" data-command="theme" data-theme="dark" aria-pressed="${theme === "dark"}">深色</button>
    <span class="current-theme" data-current-theme="${theme}">当前：${theme === "dark" ? "深色" : "浅色"}</span>
  </section>
  <section class="quick-settings" data-quick-settings>
    <p class="tray-title">快速设置</p>
    <button type="button" data-action="search" data-search-entry="tray">全局搜索</button>
    <button type="button" data-command="workspace-create">新建工作区</button>
  </section>
  ${renderTrayEvents(state)}
  <button type="button" data-action="logout">退出</button>
</aside>`;
}

// renderTrayEvents renders the notification centre from the desktop read the
// tray made: only the events the control plane listed for this account, with
// their source and time. A successful empty read and a failed read are told
// apart (DASH-AC-77, DASH-C-79); a stale read keeps the last observation.
function renderTrayEvents(state) {
  if (state.trayError) return renderFailure(state.trayError);
  if (state.trayLoading) {
    return `<p class="tray-state" data-tray-state="reading">正在读取近期事件…</p>`;
  }
  const centre = state.trayCenter && typeof state.trayCenter === "object" ? state.trayCenter : null;
  const events = centre && Array.isArray(centre.events) ? centre.events : [];
  const observed = centre && centre.observedAt
    ? `<span class="observed">观测于 ${escapeHtml(formatTime(centre.observedAt))}</span>`
    : "";
  const unread = centre && typeof centre.unread === "number"
    ? `<p class="notifications-summary" data-unread="${centre.unread}">${centre.unread > 0 ? `未读 ${centre.unread}` : "全部已读"}</p>`
    : "";
  const reason = centre && centre.reason ? `<p class="reason">${escapeHtml(centre.reason)}</p>` : "";
  if (events.length === 0) {
    return `<p class="tray-state empty" data-tray-state="empty">没有可见的近期事件 ${observed}</p>`;
  }
  const rows = events
    .map(
      (event) => `<li data-event="${escapeHtml(event.name)}" data-type="${escapeHtml(event.type)}">
        <span class="event-type" data-status="${escapeHtml(event.type === "Warning" ? "warning" : "normal")}">${escapeHtml(eventTypeLabel(event.type))}</span>
        <span class="event-reason">${escapeHtml(event.reason)}</span>
        <span class="event-object">${escapeHtml(objectLabel(event.involvedObject))}</span>
        <time>${escapeHtml(formatTime(event.lastSeen))}</time>
      </li>`,
    )
    .join("");
  return `${unread}<ul class="events" data-tray-state="events">${rows}</ul>${centre.stale ? renderStaleMark() : ""}${reason}${observed}`;
}

// eventTypeLabel names the event severity in words, so a reader tells normal
// from warning without relying on colour (DASH-C-81).
function eventTypeLabel(type) {
  switch (type) {
    case "Normal":
      return "正常（Normal）";
    case "Warning":
      return "告警（Warning）";
    default:
      return `未知（${type || "无类型"}）`;
  }
}

// renderSurfaceError says why the dock or launcher could not read the account
// state, without replacing the page the shell already shows.
function renderSurfaceError(failure) {
  const code = failure && failure.code ? failure.code : "internal";
  const message = failure && failure.message ? failure.message : "桌面状态读取失败";
  return `<p class="surface-error" data-surface-error="${escapeHtml(code)}">${escapeHtml(message)}</p>`;
}

function renderNoPages() {
  return `<section class="empty-pages"><h1>没有可打开的页面</h1><p class="empty">${EMPTY}</p></section>`;
}

// renderPage renders one page: its declared items with their sources, its
// read-only notice and the banner the shell shows above it. Only actions the
// session role may submit get an entry (KOSD-C-59).
export function renderPage(page, session, pending = "", changes = null, preflight = null, extras = null) {
  const access = accessOf(page, session, pending, changes, preflight, extras);
  const items = (page.items || []).map((item) => renderItem(item, access)).join("");
  const targetLegacy =
    access.extras.targetLegacy && access.extras.targetLegacy.scope === "target" &&
    access.extras.targetLegacy.source === "outcome"
      ? renderLegacyPanel(access.extras.targetLegacy)
      : "";
  const sources = Array.isArray(page.sources) ? page.sources : [];
  const declared = [
    page.requiredRole
      ? `<span class="required-role" data-required-role="${escapeHtml(page.requiredRole)}">所需权限：${escapeHtml(roleLabel(page.requiredRole))}</span>`
      : "",
    sources.length > 0
      ? `<span class="sources" data-sources="${escapeHtml(sources.join(","))}">来源：${escapeHtml(sources.map(sourceLabel).join("、"))}</span>`
      : "",
  ].join("");
  return `
<article class="page" data-page="${escapeHtml(page.id)}" data-stale="${Boolean(page.stale)}">
  <header class="page-header">
    <h1>${escapeHtml(page.title)}</h1>
    <span class="location">${escapeHtml(locationLabel(page.location))}</span>
    ${declared}
    ${page.stale ? renderStaleMark() : ""}
  </header>
  ${renderBanner(page.banner)}
  ${page.readOnly ? `<p class="readonly" data-readonly="true">只读：${escapeHtml(page.readOnlyReason || "该页面不提供修改入口")}</p>` : ""}
  ${targetLegacy}
  <div class="items">${items || `<p class="empty">${EMPTY}</p>`}</div>
  ${renderStandalonePreflight(page, access)}
</article>`;
}

function renderBanner(banner) {
  if (!banner) return "";
  return `<div class="banner" data-banner="${escapeHtml(banner.kind)}">${escapeHtml(banner.message)}${banner.reason ? `：${escapeHtml(banner.reason)}` : ""}</div>`;
}

function renderStaleMark() {
  return `<span class="stale" data-stale="true">数据已陈旧</span>`;
}

// renderItem renders one display item: its label, its source type, the value
// its source answered and the modification entry it declares (KOSD-C-53).
export function renderItem(item, access = { actions: [], role: "" }) {
  const observed = item.observedAt
    ? `<span class="observed">观测于 ${escapeHtml(formatTime(item.observedAt))}</span>`
    : "";
  const reason = itemReason(item, access);
  return `
<section class="item" data-item="${escapeHtml(item.id)}" data-source="${escapeHtml(item.source)}">
  <header class="item-header">
    <h2>${escapeHtml(item.label)}</h2>
    <span class="source">${escapeHtml(sourceLabel(item.source))}</span>
    ${observed}
    ${item.stale ? renderStaleMark() : ""}
  </header>
  <div class="value">${renderItemValue(item, access)}</div>
  ${renderItemAction(item, access)}
  ${reason ? `<p class="reason">${escapeHtml(reason)}</p>` : ""}
</section>`;
}

// itemReason states why an item offers nothing: the projection's own reason,
// the app-center empty state its product names, or KOSD-C-53's no-writable-row
// statement when a row-wise item carries no row. A custom project reason wins
// over the generic product empty text.
function itemReason(item, access) {
  const rows = Array.isArray(item.rows) ? item.rows : [];
  if (item.rowWise && rows.length === 0) {
    return emptyStateText(item, access, REASON_NO_WRITABLE_ROW);
  }
  // The catalogue renderer states its own empty state and install denial so
  // the item reason below the value never repeats them.
  if (isCatalogueEntries(item, access)) return "";
  if (isEntryItem(item, access) && recordsOf(item.value).length === 0) return "";
  return item.reason || "";
}

// emptyStateText names what an empty product list shows. A reason the project
// wrote itself keeps priority over the product's generic empty text; the
// generic shell reasons are replaced with the text the product contract names.
function emptyStateText(item, access, fallback) {
  const declared = typeof item.reason === "string" ? item.reason : "";
  if (declared && !GENERIC_EMPTY_REASONS.has(declared)) return declared;
  if (access && access.pageId === APP_CENTER_PAGE_ID) {
    if (isEntryItem(item, access)) return EMPTY_DISCOVERY;
    if (item.id === "installed" || item.id === "upgrades") return EMPTY_INSTALLED;
  }
  return declared || fallback;
}

// isEntryItem reports whether an item holds a list of entries. Desktop
// shortcuts and app-center catalogue entries share the `entries` label, so the
// renderer chooses their renderer from the records they carry and only falls
// back to page context when the list is empty.
function isEntryItem(item, access) {
  if (!item || typeof item !== "object") return false;
  const records = recordsOf(item.value);
  if (records.some(isDesktopRecord) || records.some(isCatalogueRecord)) return true;
  if (!Array.isArray(item.value)) return false;
  if (access && access.pageId === APP_CENTER_PAGE_ID && item.action === "install") return true;
  if (typeof item.action === "string" && item.action.toLowerCase().includes("entry")) return true;
  return item.label === "桌面条目" || item.label === "可安装应用";
}

// isCatalogueEntries selects the catalogue renderer. A desktop shortcut car-
// rying shortcut fields always wins, even when the same page also carries a
// catalogue item.
function isCatalogueEntries(item, access) {
  if (!item || typeof item !== "object") return false;
  const records = recordsOf(item.value);
  if (records.some(isDesktopRecord)) return false;
  if (records.some(isCatalogueRecord)) return true;
  return Boolean(access && access.pageId === APP_CENTER_PAGE_ID && item.action === "install");
}

// installEntryOf resolves the entry the catalogue install control submits:
// the page must declare the action, the session role must admit it, and the
// payload must carry the route. It returns null when no install entry exists.
export function installEntryOf(item, access) {
  if (!item || !permits(access, item.action)) return null;
  const action = actionOf(access, item.action) || {};
  const entry = action.entry || item.entry || null;
  if (!entry || typeof entry.path !== "string" || entry.path === "") return null;
  return entry;
}

function installDeniedReason(item, access) {
  if (item && typeof item.reason === "string" && item.reason !== "" && !GENERIC_EMPTY_REASONS.has(item.reason)) {
    return item.reason;
  }
  if (access && access.readOnly) return access.readOnlyReason || "只读页面不提供安装入口";
  return item && typeof item.reason === "string" && item.reason !== "" ? item.reason : REASON_NO_INSTALL_ENTRY;
}

// ITEM_ACTIONS_OWNED names the items whose renderer already offers the item's
// modification entry; the generic control is not repeated for them.
const ITEM_ACTIONS_OWNED = new Set(["entries", "notifications"]);

// REASON_NO_WRITABLE_ROW states why a row-wise item shows no row: no target the
// session may write was delivered (KOSD-C-53).
const REASON_NO_WRITABLE_ROW = "该会话没有可写的行";
// REASON_NO_MODIFICATION_ENTRY is the control plane's generic row/item reason
// when the session role does not admit the action (KOSD-C-53).
const REASON_NO_MODIFICATION_ENTRY = "该动作对当前角色没有修改入口";
// GENERIC_EMPTY_REASONS are the shell's own remarks, not product-written
// reasons, so a product empty state replaces them.
const GENERIC_EMPTY_REASONS = new Set([REASON_NO_WRITABLE_ROW, REASON_NO_MODIFICATION_ENTRY]);
// METHOD_LABELS name a generic modification entry by the write it submits.
const METHOD_LABELS = { POST: "新建", PUT: "更新", DELETE: "删除" };
// DEFAULT_ACTION_LABEL names a modification entry whose write method has no
// label of its own, so an unlisted method still renders a control.
const DEFAULT_ACTION_LABEL = "修改";
// REASON_UNRESOLVED states why an entry whose reference the projection cannot
// complete keeps its control disabled instead of sending a half-built request.
const REASON_UNRESOLVED = "缺少完整的对象引用，无法提交";
// REASON_NO_RECORDS states why an object-scoped entry lists no control: the
// page shows no object to act on yet.
const REASON_NO_RECORDS = "当前没有可修改的对象";
// REASON_NO_NAME states why an object-scoped entry lists no control although
// the page does show objects: none of them carries the name a write needs.
const REASON_NO_NAME = "对象缺少名称，无法定位";

// renderItemAction renders the modification entry of one item that no dedicated
// renderer covers (DASH-C-22, KOSD-C-53). A row-wise item's entry travels on
// its rows, so its control is never synthesized from the page's actions here;
// a create writes the collection, so its control exists even when the item
// lists nothing; an entry naming an object is offered once per record. A
// reference the projection cannot complete keeps its control disabled and
// states why, so an entry never vanishes silently.
function renderItemAction(item, access) {
  if (item.rowWise || ITEM_ACTIONS_OWNED.has(item.id) || isEntryItem(item, access)) return "";
  if (!permits(access, item.action)) return "";
  const action = actionOf(access, item.action) || {};
  const entry = action.entry || item.entry || null;
  if (!entry || !entry.path) return "";
  const path = String(entry.path);
  const label = METHOD_LABELS[String(entry.method).toUpperCase()] || DEFAULT_ACTION_LABEL;
  const { targets, reason } = writeTargets(item, path);
  const note = reason
    ? `<p class="reason" data-action-reason="${escapeHtml(item.id)}">${escapeHtml(reason)}</p>`
    : "";
  if (targets.length === 0) return note;
  const buttons = targets
    .map((target) =>
      renderActionButton(item.action, target.name ? `${label} ${target.name}` : label, access, target),
    )
    .join("");
  return `<p class="item-actions" data-item-actions="${escapeHtml(item.id)}">${buttons}</p>${note}`;
}

// writeTargets names the writes one item entry offers. A path without {name}
// creates the collection, so it is always offered once and carries no
// reference of its own; a path naming an object is offered once per record and
// takes the namespace from that record. The projection carries no page- or
// item-level namespace, so none is invented here. A target whose reference the
// projection cannot complete is kept with blocked set, never dropped and never
// used to build a request.
function writeTargets(item, path) {
  const records = recordsOf(item.value);
  if (!path.includes("{name}")) {
    const blocked = isUnresolved(path);
    return { targets: [{ name: "", namespace: "", blocked }], reason: blocked ? REASON_UNRESOLVED : "" };
  }
  const targets = records
    .filter((record) => typeof record.name === "string" && record.name !== "")
    .map((record) => {
      const namespace = typeof record.namespace === "string" ? record.namespace : "";
      return { name: record.name, namespace, blocked: isUnresolved(path, { name: record.name, namespace }) };
    });
  if (targets.length === 0) {
    return { targets: [], reason: records.length === 0 ? REASON_NO_RECORDS : REASON_NO_NAME };
  }
  const blocked = targets.filter((target) => target.blocked);
  return { targets, reason: blocked.length > 0 ? REASON_UNRESOLVED : "" };
}

// recordsOf reads the records one item value carries.
function recordsOf(value) {
  if (Array.isArray(value)) return value.filter((record) => record && typeof record === "object");
  if (value && typeof value === "object") return [value];
  return [];
}

// isUnresolved reports whether a path names a placeholder the target cannot
// fill. An empty value does not fill a placeholder: a path that keeps
// namespace= would otherwise read as complete.
function isUnresolved(path, { name = "", namespace = "" } = {}) {
  if (path.includes("{name}") && name === "") return true;
  if (path.includes("{namespace}") && namespace === "") return true;
  return path.replaceAll("{name}", name).replaceAll("{namespace}", namespace).includes("{");
}

// renderActionButton renders one action control. The action being submitted
// is disabled and says so, so one write is not sent twice (KOSD-C-13); a control
// whose reference the projection cannot complete is disabled with that reason.
function renderActionButton(actionId, label, access, target = {}) {
  const pending = Boolean(access && access.pending === actionId);
  const busy = Boolean(access && access.busy);
  const blocked = Boolean(target.blocked);
  const attributes = [
    target.name ? ` data-name="${escapeHtml(target.name)}"` : "",
    target.namespace ? ` data-namespace="${escapeHtml(target.namespace)}"` : "",
  ].join("");
  const state = blocked ? ' disabled data-blocked="true"' : busy ? ` disabled${pending ? ' data-pending="true"' : ""}` : "";
  const text = pending ? "正在提交…" : label;
  return `<button type="button" data-action-id="${escapeHtml(actionId)}"${attributes}${state}>${escapeHtml(text)}</button>`;
}

// renderItemValue renders one item's value: the dedicated renderers for the
// first-party items, a row list for a row-wise item, and the generic shape
// renderer otherwise (KOSD-C-53).
function renderItemValue(item, access) {
  if (item.rowWise) return renderRows(item, access);
  if (isEntryItem(item, access)) {
    return isCatalogueEntries(item, access)
      ? renderCatalogueEntries(item, access)
      : renderEntries(item, access);
  }
  switch (item.id) {
    case "applications":
      return renderApplications(item);
    case "recent":
      return renderRecent(item);
    case "notifications":
      return renderNotifications(item, access);
    default:
      if ((item.value === null || item.value === undefined) && item.reason) {
        return `<p class="unknown" data-unknown="true">未知：${escapeHtml(item.reason)}</p>`;
      }
      return renderValue(item.value);
  }
}

// renderRows renders one row-wise item's rows (KOSD-C-53). A zero-length row
// collection is the item's own read-only statement, so it renders no list; the
// item's reason is what the page shows instead.
function renderRows(item, access) {
  const rows = Array.isArray(item.rows) ? item.rows : [];
  if (rows.length === 0) return "";
  return `<ul class="rows">${rows.map((row, index) => renderRow(item, row, index, access)).join("")}</ul>`;
}

// rowValueOf reads one row's record; a row the domain projected as anything
// else carries no fields.
function rowValueOf(row) {
  return row && row.value && typeof row.value === "object" && !Array.isArray(row.value) ? row.value : {};
}

// rowIdentityOf names one row by the record fields the shell addresses: a row
// entry fills its reference from them and the history read is addressed by them
// (KOSD-C-53, APPSTORE-C-84).
function rowIdentityOf(row) {
  const value = rowValueOf(row);
  return {
    name: typeof value.name === "string" ? value.name : "",
    namespace: typeof value.namespace === "string" ? value.namespace : "",
  };
}

// ROW_PREFLIGHTS are the preflight controls a writable row carries inside its
// link group (APPSTORE-C-84). The group is written row-only, so a row the
// session may write is where the controls exist; a row without the group
// offers none.
const ROW_PREFLIGHTS = [
  ["rollbackPreflight", "rollback", "回滚预检"],
  ["uninstallPreflight", "uninstall", "卸载预检"],
];
// ROW_STATUS_FIELDS are read back as their own outcome sections rather than as
// generic row fields.
const ROW_STATUS_FIELDS = new Set(["links", "rollback", "uninstall"]);

// renderRow renders one row: its record fields, the write its own entry
// submits, its outcomes and, for a row the session may not write, the reason
// it carries.
function renderRow(item, row, index, access) {
  const rowKey = `row:${item.id}:${index}`;
  const identity = rowIdentityOf(row);
  const value = rowValueOf(row);
  const preflight = preflightForRow(access && access.preflight, item.id, identity);
  const controls = row && row.writable ? renderRowControls(row, rowKey, identity, access, item.id) : "";
  const reason = row && !row.writable && row.reason
    ? `<p class="reason" data-row-reason="${escapeHtml(rowKey)}">${escapeHtml(row.reason)}</p>`
    : "";
  return `<li class="row" data-row="${escapeHtml(rowKey)}" data-writable="${Boolean(row && row.writable)}">
  ${renderRowValue(value)}
  ${renderRowOutcome(value, rowKey, access)}
  ${controls}
  ${reason}
  ${preflight ? renderPreflight(preflight, value, preflightAccessOf(preflight, row, access), access.extras) : ""}
  ${renderRowHistory(item, index, identity, access)}
</li>`;
}

// renderRowValue renders a row's fields. The link group the domain sends only
// on a writable row is navigation the shell reaches through the row's entry and
// the history read, not a field to display (KOSD-C-53). Rollback and uninstall
// status render as their own outcome sections so acceptance and the terminal
// state stay distinct.
function renderRowValue(value) {
  const fields = Object.fromEntries(Object.entries(value).filter(([key]) => !ROW_STATUS_FIELDS.has(key)));
  if (Object.keys(fields).length === 0) return "";
  return renderValue(fields);
}

// renderRowControls renders the controls a writable row offers: its own write
// entry and the preflights its link group names (KOSD-C-53, APPSTORE-C-84).
// The page's generic routes never supply a row entry.
function renderRowControls(row, rowKey, identity, access, itemId) {
  const buttons = [];
  let note = "";
  if (row.entry && row.entry.path) {
    const blocked = isUnresolved(String(row.entry.path), identity);
    if (blocked) note = `<p class="reason" data-row-reason="${escapeHtml(rowKey)}">${escapeHtml(REASON_UNRESOLVED)}</p>`;
    buttons.push(
      renderRowButton(
        `${rowKey}:entry`,
        METHOD_LABELS[String(row.entry.method).toUpperCase()] || DEFAULT_ACTION_LABEL,
        row.entry,
        identity,
        access,
        blocked,
      ),
    );
  }
  const active = preflightForRow(access && access.preflight, itemId, identity);
  const activeBusy = Boolean(active && (active.pending || active.confirming || active.accepted));
  const pendingKind = active && active.pending ? active.kind : "";
  const links = rowValueOf(row).links;
  if (links && typeof links === "object") {
    for (const [link, kind, label] of ROW_PREFLIGHTS) {
      const path = links[link];
      if (typeof path !== "string" || path === "") continue;
      const linkAccess = activeBusy
        ? { ...access, busy: true, pending: pendingKind === kind ? `${rowKey}:${link}` : "" }
        : access;
      const trigger = ` data-row-preflight="${escapeHtml(kind)}" data-preflight-row="${escapeHtml(rowKey)}"`;
      buttons.push(renderRowButton(`${rowKey}:${link}`, label, { method: "POST", path }, identity, linkAccess, false, trigger));
    }
  }
  if (buttons.length === 0) return note;
  return `<div class="row-actions" data-row-actions="${escapeHtml(rowKey)}">${buttons.join("")}</div>${note}`;
}

// renderRowButton renders one control a writable row offers. The control carries
// the entry it submits and the row's identity, so the shell sends the row's own
// write rather than a page route (KOSD-C-53).
function renderRowButton(key, label, entry, identity, access, blocked, extra = "") {
  const pending = Boolean(access && access.pending === key);
  const busy = Boolean(access && access.busy);
  const state = blocked ? ' disabled data-blocked="true"' : busy ? ` disabled${pending ? ' data-pending="true"' : ""}` : "";
  const attributes = [
    ` data-row-key="${escapeHtml(key)}"`,
    ` data-row-method="${escapeHtml(entry.method || "")}"`,
    ` data-row-path="${escapeHtml(entry.path)}"`,
    identity.name ? ` data-name="${escapeHtml(identity.name)}"` : "",
    identity.namespace ? ` data-namespace="${escapeHtml(identity.namespace)}"` : "",
    extra,
  ].join("");
  const text = pending ? "正在提交…" : label;
  return `<button type="button"${attributes}${state}>${escapeHtml(text)}</button>`;
}

// PREFLIGHT_LABELS name the two row preflights (APPSTORE-C-84).
const PREFLIGHT_LABELS = { rollback: "回滚", uninstall: "卸载" };
// RENDER_OPERATION_LABELS and IRREVERSIBLE_LABELS name the control-plane
// operation and refusal kinds in the reader's words (KOSD-C-34, KOSD-C-120).
const RENDER_OPERATION_LABELS = { create: "新建", update: "改写", delete: "删除" };
const IRREVERSIBLE_LABELS = { volumeShrink: "缩容卷", volumeDelete: "删除卷", dataFormat: "数据格式变更" };
// PREFLIGHT_WARNING_OWNED are warnings the shell states in a dedicated line, so
// the generic warning list does not repeat them.
const PREFLIGHT_WARNING_OWNED = new Set(["data-kept", "volumes-kept", "blocked"]);

// preflightForRow resolves the preflight the page holds for one row by its
// originating item and instance identity: a row shift from another row
// disappearing keeps the panel, while the same instance in another item does
// not render a duplicate operation (APPSTORE-C-84, KOSD-C-53).
function preflightForRow(preflight, itemId, identity) {
  if (!preflight || !preflight.identity || preflight.itemId !== itemId) return null;
  if (preflight.identity.name !== identity.name || preflight.identity.namespace !== identity.namespace) return null;
  return preflight;
}

// preflightAccessOf judges a preflight against the row's latest projection:
// the same instance may lose its write entry after a refresh, and the plan must
// not keep offering a confirmation the page no longer admits (KOSD-C-53).
function preflightAccessOf(preflight, row, access) {
  const writable = Boolean(row && row.writable);
  const actionId = preflight.kind === "rollback" ? "rollback" : preflight.kind === "uninstall" ? "uninstall" : "";
  const canConfirm = writable && actionId !== "" && permits(access, actionId);
  let reason = "";
  if (!writable) reason = row && row.reason ? String(row.reason) : REASON_NO_WRITABLE_ROW;
  else if (!canConfirm) reason = REASON_NO_MODIFICATION_ENTRY;
  return { writable, canConfirm, reason };
}

// pageHasPreflightRow reports whether the page still lists the instance the
// preflight belongs to.
function pageHasPreflightRow(page, preflight) {
  const items = page && Array.isArray(page.items) ? page.items : [];
  for (const item of items) {
    if (!item || item.id !== preflight.itemId) continue;
    const rows = Array.isArray(item.rows) ? item.rows : [];
    for (let index = 0; index < rows.length; index += 1) {
      const identity = rowIdentityOf(rows[index]);
      if (identity.name === preflight.identity.name && identity.namespace === preflight.identity.namespace) return true;
    }
  }
  return false;
}

// renderStandalonePreflight keeps an accepted result readable after the row
// disappeared, which a completed uninstall does (APPSTORE-C-84).
function renderStandalonePreflight(page, access) {
  const preflight = access && access.preflight;
  if (!preflight || !preflight.accepted) return "";
  if (pageHasPreflightRow(page, preflight)) return "";
  return `<div class="preflight-standalone">${renderPreflight(preflight, preflight.value || {}, { writable: false, canConfirm: false, reason: "" }, access.extras)}</div>`;
}

// renderPreflight renders the preview the row asked for, its refusal or
// failure, and the confirm/cancel controls (APPSTORE-C-84, KOSD-C-120,
// KOSD-C-122). The plan is rendered from the control plane's answer; the shell
// never supplies a target or a resource version of its own.
function renderPreflight(preflight, value, rowAccess = { writable: false, canConfirm: false, reason: "" }, extras = null) {
  const label = PREFLIGHT_LABELS[preflight.kind] || "操作";
  const identity = preflight.identity || { name: "", namespace: "" };
  const scope = [identity.namespace, identity.name].filter(Boolean).join("/");
  const title = `${label}预检${scope ? `：${scope}` : ""}`;
  const provenanceReady = !preflight.provenance || preflight.provenance.state === "ready";
  const access = { ...rowAccess, canConfirm: Boolean(rowAccess && rowAccess.canConfirm) && provenanceReady };
  const canConfirm = access.canConfirm;
  const readonly = renderPreflightReadonly(access);
  let body = "";
  const targetLegacy = extras && extras.targetLegacy && extras.targetLegacy.scope === "target" &&
    extras.targetLegacy.source === "preflight" && extras.targetLegacy.key === preflight.key
    ? extras.targetLegacy
    : null;
  if (preflight.legacyOpen && targetLegacy) {
    // The selected instance's own removal panel replaces the plan while it is
    // open; returning re-reads the preflight (DASH-C-84, DASH-C-88).
    body = renderLegacyPanel(targetLegacy);
  } else if (preflight.pending) {
    body = `<p class="preflight-state" data-preflight-state="loading">正在读取${escapeHtml(label)}预检…</p>${readonly}${renderPreflightActions(preflight, label, { pending: true, canConfirm })}`;
  } else if (preflight.failure) {
    body = `${renderPreflightFailure(preflight.failure, preflight, label, canConfirm)}${readonly}${renderPreflightActions(preflight, label, { pending: true, canConfirm })}`;
  } else if (preflight.answer) {
    body = renderPreflightAnswer(preflight, value, label, access);
  }
  return `<section class="preflight" data-preflight-kind="${escapeHtml(preflight.kind)}" data-preflight-key="${escapeHtml(preflight.key)}"${preflight.accepted ? ' data-preflight-accepted="true"' : ""}>
  <header class="preflight-header"><h3>${escapeHtml(title)}</h3></header>
  ${body}
</section>`;
}

// renderPreflightReadonly states why the latest row projection no longer
// admits the plan's write control (KOSD-C-53).
function renderPreflightReadonly(rowAccess) {
  if (!rowAccess || rowAccess.canConfirm) return "";
  const reason = rowAccess.reason || "";
  if (!reason) return "";
  return `<p class="reason" data-preflight-readonly="true">${escapeHtml(reason)}</p>`;
}

// renderPreflightFailure states why the preview could not be read and offers
// the same request again only while the row still carries its write entry.
function renderPreflightFailure(failure, preflight, label, canConfirm = true) {
  const code = failure && failure.code ? failure.code : "internal";
  const message = failure && failure.message ? failure.message : "预检读取失败";
  const retry = canConfirm
    ? `<button type="button" data-preflight-retry="${escapeHtml(preflight.key)}">重新预检</button>`
    : "";
  return `<section class="failure" data-preflight-failure="true" data-code="${escapeHtml(code)}">
  <p class="message">${escapeHtml(message)}</p>
  <p class="detail">${escapeHtml(code)}${failure && failure.stage ? ` · ${escapeHtml(failure.stage)}` : ""}</p>
  ${retry}
  <span class="hint">${escapeHtml(label)}预检未改变任何对象。</span>
</section>`;
}

// renderPreflightProvenance states whether the UID and record baseline a
// confirmation needs are ready, and how to recover when they are not
// (KOSD-C-123).
function renderPreflightProvenance(preflight) {
  const provenance = preflight.provenance || { state: "ready" };
  if (provenance.state === "reading") {
    return `<p class="reason" data-preflight-provenance="reading">正在读取结果归属依据…</p>`;
  }
  if (provenance.state !== "failed") return "";
  const failure = provenance.failure || {};
  const code = failure.code || "internal";
  const message = failure.message || "结果归属依据读取失败";
  const stage = failure.stage ? ` · ${escapeHtml(failure.stage)}` : "";
  return `<section class="failure" data-preflight-provenance="failed" data-code="${escapeHtml(code)}">
  <p class="message">${escapeHtml(message)}</p>
  <p class="detail">${escapeHtml(code)}${stage}</p>
  <button type="button" data-preflight-provenance-retry="${escapeHtml(preflight.key)}">重新读取归属依据</button>
  <span class="hint">归属依据可读前不能确认；预检未改变任何对象。</span>
</section>`;
}

// renderPreflightAnswer renders the plan and the controls the reader decides
// with. A refusal, a blocked uninstall or a plan without the pair a
// confirmation needs keeps the confirm control disabled (APPSTORE-C-84).
function renderPreflightAnswer(preflight, value, label, rowAccess = { canConfirm: false }) {
  const answer = preflight.answer || {};
  const plan = answer.plan && typeof answer.plan === "object" ? answer.plan : {};
  const refusal = answer.refusal && typeof answer.refusal === "object" ? answer.refusal : null;
  const planHTML = preflight.kind === "rollback"
    ? renderRollbackPlan(plan, value, refusal)
    : renderUninstallPlan(plan);
  const blockedReason = preflight.kind === "uninstall" ? uninstallBlockedReason(answer) : "";
  const blocked = preflight.kind === "uninstall" &&
    ((Array.isArray(plan.blocked) && plan.blocked.length > 0) || blockedReason !== "");
  const missing = preflight.kind === "rollback"
    ? !(plan.target && typeof plan.target === "object" && plan.target.renderDigest && plan.baseline)
    : !(typeof plan.resourceVersion === "string" && plan.resourceVersion !== "");
  const blockMessage = refusal
    ? ""
    : blocked
      ? "存在未完成项，解除阻塞前不可确认"
      : missing
        ? "预检缺少确认所需的摘要或对象版本，请重新预检"
        : "";
  const provenance = renderPreflightProvenance(preflight);
  const successNotice = preflight.successNotice
    ? `<div class="notice done" data-preflight-notice="succeeded">${escapeHtml(preflight.successNotice)}</div>`
    : "";
  const blockedMessage = blockedReason && blockedReason !== "存在未完成项"
    ? `<p class="reason" data-preflight-blocked-message="true">${escapeHtml(blockedReason)}</p>`
    : "";
  const legacyProbe = preflight.kind === "uninstall" && uninstallHasLegacyBlocker(answer)
    ? renderLegacyProbe(preflight.legacy, { scope: "preflight" })
    : "";
  const confirmFailure = preflight.confirmFailure ? renderConfirmFailure(preflight.confirmFailure) : "";
  const accepted = preflight.accepted ? renderPreflightAccepted(preflight.accepted) : "";
  const result = preflight.result ? renderPreflightResult(preflight.result, preflight) : "";
  const readonly = renderPreflightReadonly(rowAccess);
  const actions = renderPreflightActions(preflight, label, {
    canConfirm: Boolean(rowAccess && rowAccess.canConfirm),
    cannotConfirm: Boolean(refusal || blocked || missing),
    blockMessage,
  });
  return `${successNotice}${planHTML}${blockedMessage}${legacyProbe}${provenance}${confirmFailure}${accepted}${result}${readonly}${actions}`;
}

// renderPreflightActions renders cancel and, until an acceptance exists, the
// confirm control. A row that lost its write entry offers no confirm or retry,
// so an old plan cannot submit against the latest filtered projection
// (KOSD-C-53). Cancel never sends a request (APPSTORE-C-84).
function renderPreflightActions(preflight, label, { pending = false, canConfirm = true, cannotConfirm = false, blockMessage = "" } = {}) {
  const confirming = Boolean(preflight.confirming);
  const accepted = Boolean(preflight.accepted);
  const cancel = `<button type="button" data-preflight-cancel="${escapeHtml(preflight.key)}"${confirming ? " disabled" : ""}>${accepted ? "关闭" : "取消"}</button>`;
  let confirm = "";
  if (canConfirm && !accepted && !pending) {
    const disabled = cannotConfirm || confirming;
    const text = confirming ? "正在提交…" : `确认${label}`;
    confirm = `<button type="button" data-preflight-confirm="${escapeHtml(preflight.key)}"${disabled ? " disabled" : ""}${confirming ? ' data-pending="true"' : ""}>${escapeHtml(text)}</button>`;
  }
  const message = canConfirm && blockMessage && !accepted
    ? `<p class="reason" data-preflight-blocked-reason="true">${escapeHtml(blockMessage)}</p>`
    : "";
  return `<div class="preflight-actions" data-preflight-actions>${confirm}${cancel}</div>${message}`;
}

// renderPreflightAccepted states that the control plane accepted the
// confirmation. It never claims completion: progress and the terminal state are
// read back from the page and the change history (KOSD-C-120, KOSD-C-122).
function renderPreflightAccepted(accepted) {
  const ref = refLabel(accepted.ref);
  const repeated = accepted.idempotent ? "（重复提交，结果不变）" : "";
  return `<section class="accepted" data-preflight-accepted="true" data-idempotent="${Boolean(accepted.idempotent)}">
  <h4>已受理${escapeHtml(repeated)}</h4>
  ${ref ? `<p class="accepted-ref">对象：${escapeHtml(ref)}</p>` : ""}
  <p class="hint">受理不等于成功；进度与终态从控制面读回。</p>
</section>`;
}

// PREFLIGHT_RESULT_KINDS maps a preflight to the change record that confirms
// its terminal result; the labels name the record fields in the reader's
// words (KOSD-C-123).
const PREFLIGHT_RESULT_KINDS = { rollback: "userRollback", uninstall: "uninstall" };
const CHANGE_KIND_LABELS = { userRollback: "手动回滚", uninstall: "卸载" };
const CHANGE_STATE_LABELS = { accepted: "已受理", ready: "就绪", failed: "失败" };

// renderPreflightResult renders the instance's terminal record after the row
// leaves the installed list (APPSTORE-C-84, KOSD-C-122). It never treats an
// empty page or a missing record as success, and keeps a failed record read as
// a reason with a retry.
function renderPreflightResult(result, preflight) {
  const label = preflight.kind === "rollback" ? "回滚结果" : "卸载结果";
  if (result.pending) {
    return `<section class="preflight-result" data-preflight-result="loading"><h4>${escapeHtml(label)}</h4><p class="preflight-state">正在读取${escapeHtml(label)}…</p></section>`;
  }
  if (result.failure) {
    const code = result.failure.code || "internal";
    const message = result.failure.message || `${label}读取失败`;
    const stage = result.failure.stage ? ` · ${escapeHtml(result.failure.stage)}` : "";
    return `<section class="preflight-result" data-preflight-result="read-failed" data-preflight-result-failure="true" data-code="${escapeHtml(code)}">
  <h4>${escapeHtml(label)}</h4>
  <p class="message">${escapeHtml(message)}</p>
  <p class="detail">${escapeHtml(code)}${stage}</p>
  <button type="button" data-preflight-result-retry="${escapeHtml(preflight.key)}">重新读取${escapeHtml(label)}</button>
</section>`;
  }
  const answer = result.answer || {};
  const record = result.record || null;
  const kind = record && typeof record.kind === "string" && record.kind
    ? record.kind
    : PREFLIGHT_RESULT_KINDS[preflight.kind] || "";
  const state = record && typeof record.state === "string" ? record.state : "";
  let resultState = "pending";
  let title = `尚未读到${preflight.kind === "rollback" ? "回滚" : "卸载"}记录，不能确认完成`;
  let detail = "";
  if (state === "ready" && preflight.kind === "uninstall" && result.rowPresent) {
    resultState = "pending";
    title = "卸载记录已就绪，但实例尚未从列表移除";
    detail = "控制面实例仍然存在；实例移除后再确认结果";
  } else if (state === "ready") {
    resultState = "ready";
    title = preflight.kind === "rollback" ? "手动回滚完成" : "卸载完成";
    detail = preflight.kind === "rollback"
      ? "控制面变更记录已就绪"
      : "控制面变更记录已就绪；卷与未接管资源保持不变";
  } else if (state === "failed") {
    resultState = "failed";
    title = preflight.kind === "rollback" ? "手动回滚失败" : "卸载失败";
    detail = record && record.reason ? String(record.reason) : "控制面未给出原因";
  } else if (state === "accepted") {
    resultState = "accepted";
    title = preflight.kind === "rollback" ? "手动回滚已受理，执行中" : "卸载已受理，执行中";
    detail = "控制面记录显示仍在执行";
  }
  const observed = answer.observedAt
    ? `<span class="observed">观测于 ${escapeHtml(formatTime(answer.observedAt))}</span>`
    : "";
  const recordLine = record
    ? `<p class="preflight-result-record" data-preflight-result-record="${escapeHtml(kind)}/${escapeHtml(state)}">记录：${escapeHtml(CHANGE_KIND_LABELS[kind] || kind)} · ${escapeHtml(CHANGE_STATE_LABELS[state] || state)}${record.reason ? ` · ${escapeHtml(String(record.reason))}` : ""}</p>`
    : "";
  const retry = resultState === "pending" || resultState === "accepted"
    ? `<button type="button" data-preflight-result-retry="${escapeHtml(preflight.key)}">重新读取${escapeHtml(label)}</button>`
    : "";
  return `<section class="preflight-result" data-preflight-result="${resultState}">
  <header class="preflight-result-header"><h4>${escapeHtml(label)}</h4>${observed}</header>
  <p class="preflight-result-title">${escapeHtml(title)}</p>
  ${detail ? `<p>${escapeHtml(detail)}</p>` : ""}
  ${recordLine}
  ${retry}
</section>`;
}

// renderConfirmFailure states why the confirmation was refused without
// discarding the plan the reader is looking at.
function renderConfirmFailure(failure) {
  const code = failure && failure.code ? failure.code : "internal";
  const message = failure && failure.message ? failure.message : "确认失败";
  const stage = failure && failure.stage ? ` · ${escapeHtml(failure.stage)}` : "";
  return `<section class="failure" data-preflight-confirm-failure="true" data-code="${escapeHtml(code)}">
  <p class="message">${escapeHtml(message)}</p>
  <p class="detail">${escapeHtml(code)}${stage}</p>
</section>`;
}

// renderRollbackPlan renders the target version, its digests, the manifest
// count, config fields and the data limitation (KOSD-C-120).
function renderRollbackPlan(plan, value, refusal) {
  const target = plan.target && typeof plan.target === "object" ? plan.target : {};
  const version = rollbackTargetVersion(value, target);
  const fields = Array.isArray(target.configFields) ? target.configFields : [];
  const parts = [
    `<p class="preflight-target" data-preflight-target="${escapeHtml(target.definitionDigest || "")}">目标版本：${escapeHtml(version || "未给出")}</p>`,
    `<p class="preflight-digest">目标摘要：${escapeHtml(target.definitionDigest || "未给出")}</p>`,
    `<p class="preflight-digest">渲染摘要：${escapeHtml(target.renderDigest || "未给出")}</p>`,
    `<p class="preflight-count">清单数：${escapeHtml(target.manifests ?? 0)}</p>`,
    `<p class="preflight-config-fields">配置字段：${escapeHtml(fields.length ? fields.join("、") : "无")}</p>`,
    `<p class="preflight-limit" data-preflight-limit="data-kept">不恢复卷数据：版本回滚只恢复对象与配置，不恢复卷、文件或数据库内容。</p>`,
  ];
  if (Array.isArray(plan.configChanges) && plan.configChanges.length > 0) parts.push(renderConfigChanges(plan.configChanges));
  if (Array.isArray(plan.renderChanges) && plan.renderChanges.length > 0) parts.push(renderRenderChanges(plan.renderChanges));
  if (Array.isArray(plan.irreversible) && plan.irreversible.length > 0) parts.push(renderIrreversible(plan.irreversible));
  parts.push(renderPreflightWarnings(plan.warnings));
  if (refusal) {
    parts.push(`<p class="reason" data-preflight-refusal="${escapeHtml(refusal.code || "")}">${escapeHtml(refusal.reason || "回滚被拒绝")}</p>`);
  }
  return `<div class="preflight-plan" data-preflight-plan="rollback">${parts.join("")}</div>`;
}

// rollbackTargetVersion names the target with the row's catalogue label when
// the target digest is the previous baseline; an unlabelled digest is shown as
// the control plane reported it.
function rollbackTargetVersion(value, target) {
  const digest = target && typeof target.definitionDigest === "string" ? target.definitionDigest : "";
  if (!digest || !value) return digest;
  if (value.previousDigest === digest && value.previousVersion) return String(value.previousVersion);
  if (value.currentDigest === digest && value.currentVersion) return String(value.currentVersion);
  return digest;
}

// renderConfigChanges lists the fields the rollback rewrites. A field the
// preflight redacted has no value to show, and the shell never fills one in
// (KOSD-C-120).
function renderConfigChanges(changes) {
  const rows = changes
    .map((change) => {
      const field = change && change.field ? String(change.field) : "";
      const from = change && typeof change.from === "string" ? change.from : "";
      const to = change && typeof change.to === "string" ? change.to : "";
      const detail = from || to ? `${from || "∅"} → ${to || "∅"}` : "值不回显";
      return `<li data-config-field="${escapeHtml(field)}">${escapeHtml(field)}：${escapeHtml(detail)}</li>`;
    })
    .join("");
  return `<section class="preflight-section" data-preflight-section="config-changes"><h4>配置差异</h4><ul class="values">${rows}</ul></section>`;
}

// renderRenderChanges lists the manifests the rollback creates, rewrites or
// drops (KOSD-C-120).
function renderRenderChanges(changes) {
  const rows = changes
    .map((change) => {
      const object = change && change.object && typeof change.object === "object" ? change.object : {};
      const operation = change && change.operation ? String(change.operation) : "";
      const label = RENDER_OPERATION_LABELS[operation] || operation;
      const fields = change && Array.isArray(change.fields) ? change.fields : [];
      return `<li data-render-operation="${escapeHtml(operation)}">${escapeHtml(label)} ${escapeHtml(objectLabel(object))}${fields.length ? `（${escapeHtml(fields.join("、"))}）` : ""}</li>`;
    })
    .join("");
  return `<section class="preflight-section" data-preflight-section="render-changes"><h4>清单差异</h4><ul class="values">${rows}</ul></section>`;
}

// renderIrreversible lists the items that refuse the rollback (KOSD-C-34).
function renderIrreversible(items) {
  const rows = items
    .map((item) => {
      const kind = item && item.kind ? String(item.kind) : "";
      const label = IRREVERSIBLE_LABELS[kind] || kind || "不可逆项";
      const object = item && item.object ? objectLabel(item.object) : "";
      const detail = item && item.detail ? String(item.detail) : "";
      return `<li data-irreversible-kind="${escapeHtml(kind)}">${escapeHtml([label, object, detail].filter(Boolean).join("："))}</li>`;
    })
    .join("");
  return `<section class="preflight-section" data-preflight-section="irreversible"><h4>不可逆项</h4><ul class="values">${rows}</ul></section>`;
}

// renderUninstallPlan separates what the uninstall removes, keeps and leaves
// untouched, and names the desktop shortcut it removes on completion
// (KOSD-C-122).
function renderUninstallPlan(plan) {
  const resourceVersion = typeof plan.resourceVersion === "string" ? plan.resourceVersion : "";
  const blocked = Array.isArray(plan.blocked) ? plan.blocked : [];
  const parts = [
    `<p class="preflight-resource-version" data-preflight-resource-version="${escapeHtml(resourceVersion)}">对象版本：${escapeHtml(resourceVersion || "未给出")}</p>`,
    renderPreflightRefSection("workloads", "撤除的工作负载", plan.workloads),
    renderPreflightRefSection("adopted", "已接管入口", plan.adopted),
    renderPreflightRefSection("volumes", "保留卷（原有卷及其中的数据保留）", plan.volumes),
    renderUntouchedSection(plan.untouched),
    `<p class="preflight-limit" data-preflight-limit="shortcut">完成时移除该实例的快捷方式。</p>`,
  ];
  if (blocked.length > 0) {
    parts.push(`<section class="preflight-section" data-preflight-section="blocked" data-preflight-blocked="true"><h4>未完成项</h4><p class="reason">${escapeHtml(blocked.map(objectLabel).join("、"))}</p></section>`);
  }
  parts.push(renderPreflightWarnings(plan.warnings));
  return `<div class="preflight-plan" data-preflight-plan="uninstall">${parts.join("")}</div>`;
}

// renderPreflightRefSection renders one itemized reference list of the plan.
function renderPreflightRefSection(section, title, refs) {
  const items = (Array.isArray(refs) ? refs : [])
    .map((ref) => `<li>${escapeHtml(objectLabel(ref))}</li>`)
    .join("");
  return `<section class="preflight-section" data-preflight-section="${escapeHtml(section)}"><h4>${escapeHtml(title)}</h4>${items ? `<ul class="values">${items}</ul>` : `<p class="empty">无</p>`}</section>`;
}

// renderUntouchedSection renders the resources the uninstall leaves unchanged
// and the reason it does not touch them (KOSD-C-122).
function renderUntouchedSection(untouched) {
  const items = (Array.isArray(untouched) ? untouched : [])
    .map((entry) => {
      const object = entry && entry.object ? objectLabel(entry.object) : "";
      const reason = entry && entry.reason ? String(entry.reason) : "";
      return `<li>${escapeHtml(object)}${reason ? `：${escapeHtml(reason)}` : ""}</li>`;
    })
    .join("");
  return `<section class="preflight-section" data-preflight-section="untouched"><h4>不修改的未接管资源</h4>${items ? `<ul class="values">${items}</ul>` : `<p class="empty">无</p>`}</section>`;
}

// renderPreflightWarnings renders the warnings the plan adds beside the
// conditions its own sections already state (KOSD-C-62).
function renderPreflightWarnings(warnings) {
  const shown = (Array.isArray(warnings) ? warnings : [])
    .filter((warning) => warning && warning.code && !PREFLIGHT_WARNING_OWNED.has(warning.code));
  if (shown.length === 0) return "";
  const rows = shown
    .map((warning) => `<li data-warning-code="${escapeHtml(warning.code)}">${escapeHtml(warning.message || warning.code)}</li>`)
    .join("");
  return `<section class="preflight-section" data-preflight-section="warnings"><h4>预检提示</h4><ul class="values">${rows}</ul></section>`;
}

// renderRowOutcome renders the rollback and uninstall states the page read
// back after a confirmation, keeping acceptance, progress and the terminal
// state distinct (KOSD-C-120, KOSD-C-122).
function renderRowOutcome(value, rowKey = "", access = null) {
  const parts = [];
  if (value && value.rollback && typeof value.rollback === "object") parts.push(renderRollbackOutcome(value.rollback));
  if (value && value.uninstall && typeof value.uninstall === "object") {
    parts.push(renderUninstallOutcome(value, rowKey, access));
  }
  return parts.join("");
}

// renderRollbackOutcome renders the user rollback's acceptance, completion or
// failure. The page never reports a completed rollback as a success.
function renderRollbackOutcome(rollback) {
  const failed = typeof rollback.failed === "string" ? rollback.failed : "";
  const completedAt = rollback.completedAt ? formatTime(rollback.completedAt) : "";
  const acceptedAt = rollback.acceptedAt ? formatTime(rollback.acceptedAt) : "";
  let state = "accepted";
  let title = "手动回滚已受理，等待就绪";
  let detail = acceptedAt ? `受理于 ${acceptedAt}` : "";
  if (failed) {
    state = "failed";
    title = "手动回滚失败";
    detail = failed;
  } else if (completedAt) {
    state = "ready";
    title = "手动回滚成功";
    detail = `完成于 ${completedAt}`;
  } else if (!acceptedAt) {
    title = "手动回滚记录";
    detail = "";
  }
  return `<section class="outcome" data-outcome="rollback" data-outcome-state="${state}">
  <h3>${escapeHtml(title)}</h3>
  ${rollback.target ? `<p>目标摘要：${escapeHtml(rollback.target)}</p>` : ""}
  ${rollback.baseline ? `<p>生效摘要：${escapeHtml(rollback.baseline)}</p>` : ""}
  ${detail ? `<p>${escapeHtml(detail)}</p>` : ""}
</section>`;
}

// renderUninstallOutcome renders an uninstall still in progress or blocked:
// a block lists the unfinished items and never claims success (KOSD-C-122).
function renderUninstallOutcome(value, rowKey = "", access = null) {
  const uninstall = value && value.uninstall && typeof value.uninstall === "object" ? value.uninstall : {};
  const blocked = Array.isArray(uninstall.blocked) ? uninstall.blocked : [];
  const stalled = Boolean(uninstall.stalled);
  const since = uninstall.blockedSince ? formatTime(uninstall.blockedSince) : "";
  const projection = uninstallOutcomeBlocked(value);
  const state = projection.blocked ? "blocked" : "accepted";
  const title = projection.blocked ? "卸载阻塞，尚未完成" : "卸载已受理，等待完成";
  const details = [];
  if (blocked.length > 0) details.push(`未完成项：${blocked.map(objectLabel).join("、")}`);
  if (projection.reason) details.push(projection.reason);
  if (since) details.push(`阻塞始于 ${since}`);
  if (stalled) details.push("已超过等待窗口");
  const extras = access && access.extras ? access.extras : {};
  const storedNotice = rowKey && extras.uninstallNotice ? extras.uninstallNotice[rowKey] : "";
  const notice = storedNotice && typeof storedNotice === "object" && storedNotice.message
    ? (String(storedNotice.rowUid || "") === String((value && value.uid) || "") ? storedNotice.message : "")
    : typeof storedNotice === "string" ? storedNotice : "";
  const probe = rowKey && extras.blockedLegacy ? extras.blockedLegacy[rowKey] : null;
  const manage = projection.blocked
    ? renderLegacyProbe(probe, { scope: "outcome", row: rowKey })
    : "";
  return `<section class="outcome" data-outcome="uninstall" data-outcome-state="${state}">
  <h3>${escapeHtml(title)}</h3>
  ${details.map((line) => `<p>${escapeHtml(line)}</p>`).join("")}
  ${notice ? `<p class="notice done" data-outcome-notice="succeeded">${escapeHtml(notice)}</p>` : ""}
  ${manage}
</section>`;
}


// changesForRow reports whether the history the page holds belongs to this
// row: the item and index name the row, and the recorded instance identity
// keeps a row that reused its index from showing another instance's record
// (APPSTORE-C-84).
function changesForRow(changes, key, identity) {
  if (!changes || changes.key !== key || !changes.identity) return false;
  return changes.identity.name === identity.name && changes.identity.namespace === identity.namespace;
}

// renderRowHistory renders a row's history entry (APPSTORE-C-84). The read is
// granted by the instance read right and addressed by the row's own namespace
// and name, so it is offered on every readable row and never depends on the
// row's write links or the page's actions.
function renderRowHistory(item, index, identity, access) {
  const key = `changes:${item.id}:${index}`;
  if (identity.name === "" || identity.namespace === "") return "";
  const held = access && access.changes ? access.changes : null;
  const changes = changesForRow(held, key, identity) ? held : null;
  const reading = Boolean(changes && changes.pending);
  const button = `<button type="button" data-changes="${escapeHtml(key)}" data-name="${escapeHtml(identity.name)}" data-namespace="${escapeHtml(identity.namespace)}"${
    reading ? " disabled" : ""
  }>${reading ? "正在读取变更记录…" : "查看变更记录"}</button>`;
  return `<div class="row-history" data-changes-key="${escapeHtml(key)}">${button}${renderChangesResult(changes, key)}</div>`;
}

// renderChangesResult renders the history a row's entry read, or the reason the
// read failed; the row keeps its own fields either way (APPSTORE-C-84).
function renderChangesResult(changes, key) {
  if (!changes || changes.key !== key || changes.pending) return "";
  if (changes.failure) return renderFailure(changes.failure);
  const answer = changes.answer || {};
  const items = Array.isArray(answer.items) ? answer.items : [];
  const observed = answer.observedAt
    ? `<span class="observed">观测于 ${escapeHtml(formatTime(answer.observedAt))}</span>`
    : "";
  return `<section class="changes" data-changes-state="read">
  <header class="changes-header"><h3>变更记录</h3>${observed}</header>
  ${items.length === 0 ? `<p class="empty">暂无变更记录</p>` : renderTable(items)}
</section>`;
}

function installForEntry(access, key) {
  const install = access && access.install;
  if (!install || install.key !== key || install.pageId !== access.pageId) return null;
  return install;
}

// renderCatalogueEntries renders the app-center catalogue. The projection
// carries the config structure and installability judgement; the shell never
// hardcodes an application field or chooses install behaviour itself
// (APPSTORE-C-31, APPSTORE-C-82, APPSTORE-C-83).
function renderCatalogueEntries(item, access) {
  const entries = recordsOf(item.value);
  if (entries.length === 0) {
    return `<p class="empty" data-empty="entries">${escapeHtml(emptyStateText(item, access, EMPTY_DISCOVERY))}</p>`;
  }
  const installEntry = installEntryOf(item, access);
  const notice = installEntry
    ? ""
    : `<p class="reason install-unavailable" data-install-unavailable="true">${escapeHtml(installDeniedReason(item, access))}</p>`;
  const cards = entries.map((entry, index) => renderCatalogueEntry(item, entry, index, access, installEntry)).join("");
  return `${notice}<div class="catalogue-entries" data-catalogue-entries="true">${cards}</div>`;
}

function renderCatalogueEntry(item, entry, index, access, installEntry) {
  const key = catalogueEntryKey(entry, index);
  const active = installForEntry(access, key);
  const status = catalogueStatus(entry);
  const name = typeof entry.name === "string" && entry.name !== ""
    ? entry.name
    : typeof entry.id === "string" && entry.id !== "" ? entry.id : "未命名条目";
  const description = typeof entry.description === "string" && entry.description !== ""
    ? `<p class="catalogue-description">${escapeHtml(entry.description)}</p>`
    : "";
  const reason = status.installable
    ? ""
    : `<p class="reason catalogue-reason" data-entry-reason="true">不可安装：${escapeHtml(status.reason)}</p>`;
  return `<article class="catalogue-entry" data-catalogue-entry="${escapeHtml(key)}" data-entry-id="${escapeHtml(entry.id || "")}" data-entry-source="${escapeHtml(entry.source || "")}" data-installable="${status.installable}">
  <header class="catalogue-entry-header">
    <div class="catalogue-entry-heading">
      <h3>${escapeHtml(name)}</h3>
      ${description}
    </div>
    <span class="catalogue-state" data-installable="${status.installable}">${status.installable ? "可安装" : "不可安装"}</span>
  </header>
  <dl class="catalogue-meta">
    <div class="meta-row"><dt>标识</dt><dd data-entry-id-value="true">${escapeHtml(entry.id || "未给出")}</dd></div>
    <div class="meta-row"><dt>版本</dt><dd>${escapeHtml(entry.version || "未给出")}</dd></div>
    <div class="meta-row"><dt>来源</dt><dd>${escapeHtml(entry.source || "未给出")}</dd></div>
    <div class="meta-row"><dt>包摘要</dt><dd class="catalogue-digest">${escapeHtml(entry.digest || "未给出")}</dd></div>
    <div class="meta-row"><dt>依赖</dt><dd>${renderDependencies(entry.dependencies)}</dd></div>
    <div class="meta-row"><dt>声明权限</dt><dd data-entry-permissions="true">${renderPermissions(entry.permissions)}</dd></div>
    <div class="meta-row"><dt>安装状态</dt><dd>${status.installable ? "可安装" : "不可安装"}</dd></div>
  </dl>
  ${reason}
  ${renderCatalogueConfig(entry)}
  ${renderCatalogueInstall(item, entry, index, access, installEntry, active)}
</article>`;
}

function renderDependencies(dependencies) {
  const list = Array.isArray(dependencies) ? dependencies.filter(Boolean) : [];
  if (list.length === 0) return "无声明依赖";
  return list
    .map((dependency) => {
      if (typeof dependency === "string") return escapeHtml(dependency);
      const name = typeof dependency.name === "string" ? dependency.name : "";
      const version = typeof dependency.version === "string" && dependency.version !== "" ? ` ${dependency.version}` : "";
      const optional = dependency.optional ? "（可选）" : "";
      return `<span class="dependency">${escapeHtml(name + version + optional)}</span>`;
    })
    .join("、");
}

function renderPermissions(permissions) {
  if (permissions === null) return `<span class="permission-unverified">无法验证权限声明</span>`;
  if (!Array.isArray(permissions) || permissions.length === 0) return "无额外窗口权限";
  return permissions.map((name) => `<code class="permission-name">${escapeHtml(name)}</code>`).join("、");
}

function renderCatalogueConfig(entry) {
  const config = configStructure(entry);
  if (!config.usable) {
    return `<section class="catalogue-config" data-config-state="missing"><h4>安装参数</h4><p class="reason">${escapeHtml(config.reason)}</p></section>`;
  }
  if (config.fields.length === 0) {
    return `<section class="catalogue-config" data-config-state="empty"><h4>安装参数</h4><p class="hint">此定义显式声明无安装参数，可直接预检。</p></section>`;
  }
  const fields = config.fields
    .map((field) => `<li data-config-field="${escapeHtml(field.name)}"><span class="config-field-name">${escapeHtml(fieldLabel(field))}</span><span class="config-field-help">${escapeHtml(fieldHelp(field))}</span></li>`)
    .join("");
  return `<section class="catalogue-config" data-config-state="ready"><h4>安装参数</h4><ul class="config-fields">${fields}</ul></section>`;
}

function renderCatalogueInstall(item, entry, index, access, installEntry, active) {
  const key = catalogueEntryKey(entry, index);
  if (active && active.stage === "accepted") return renderInstallAccepted(active);
  if (active && (active.stage === "plan" || active.stage === "confirming")) return renderInstallPlan(active, item, entry, access);
  if (active && active.stage === "preflight") return renderInstallPreflightPending(active);
  if (active && active.stage === "preflight-failed") return renderInstallPreflightFailure(active);
  const status = catalogueStatus(entry);
  if (!status.installable || !installEntry) return "";
  return renderInstallForm(entry, index, key, active && active.stage === "form" ? active : null);
}

function renderInstallSteps(current) {
  const steps = INSTALL_STEPS.map((label, index) => {
    const number = index + 1;
    const active = number === current;
    return `<li class="install-step" data-install-step="${number}"${active ? ' aria-current="step"' : ""}>${number} ${escapeHtml(label)}${active ? '<span class="sr-only">（当前步骤）</span>' : ""}</li>`;
  }).join("");
  return `<ol class="install-steps" data-install-steps="true" aria-label="安装步骤">${steps}</ol>`;
}

function installControlOf(field) {
  if (field.sensitive) return "text";
  if (field.control) return field.control;
  if (field.type === "integer" || field.type === "number") return "number";
  if (field.type === "boolean") return "switch";
  if (field.type === "enum") return "select";
  return "text";
}

function installFieldValue(field, draft) {
  const fields = draft && draft.fields && typeof draft.fields === "object" ? draft.fields : {};
  if (Object.prototype.hasOwnProperty.call(fields, field.name)) return fields[field.name];
  if (!field.sensitive && field.default !== undefined && field.default !== null) return field.default;
  return "";
}

function renderInstallField(field, entryIndex, fieldIndex, draft, errors) {
  const id = `install-${entryIndex}-${fieldIndex}`;
  const error = errors && errors[field.name] ? String(errors[field.name]) : "";
  const helpId = `${id}-help`;
  const errorId = `${id}-error`;
  const label = `${escapeHtml(fieldLabel(field))}${field.required ? '<span class="required-mark" aria-hidden="true"> *</span>' : ""}`;
  const control = installControlOf(field);
  const attrs = [
    `id="${id}"`,
    `name="config.${escapeHtml(field.name)}"`,
    `data-install-field="${escapeHtml(field.name)}"`,
    `data-install-control="${escapeHtml(control)}"`,
  ];
  if (field.required) attrs.push('required aria-required="true"');
  if (error) attrs.push('aria-invalid="true"');
  attrs.push(`aria-describedby="${helpId}${error ? ` ${errorId}` : ""}"`);
  let input = "";
  const value = installFieldValue(field, draft);
  if (control === "switch") {
    input = `<input type="checkbox"${attrs.join(" ")}${truthyValue(value) ? " checked" : ""}>`;
  } else if (control === "select") {
    const current = value === undefined || value === null ? "" : String(value);
    const options = [];
    if (!field.required || current === "") {
      options.push(`<option value=""${current === "" ? " selected" : ""}>请选择</option>`);
    }
    for (const option of Array.isArray(field.enum) ? field.enum : []) {
      const selected = String(option) === current ? " selected" : "";
      options.push(`<option value="${escapeHtml(option)}"${selected}>${escapeHtml(option)}</option>`);
    }
    input = `<select${attrs.join(" ")}>${options.join("")}</select>`;
  } else {
    const type = control === "number" ? "number" : field.sensitive ? "password" : "text";
    if (control === "number") {
      attrs.push(`step="${field.type === "integer" ? "1" : "any"}"`);
      if (field.minimum !== undefined && field.minimum !== null && String(field.minimum) !== "") attrs.push(`min="${escapeHtml(field.minimum)}"`);
      if (field.maximum !== undefined && field.maximum !== null && String(field.maximum) !== "") attrs.push(`max="${escapeHtml(field.maximum)}"`);
    }
    if (field.sensitive) {
      const hasSecret = draft && draft.fields && typeof draft.fields[field.name] === "string" && draft.fields[field.name] !== "";
      if (hasSecret) attrs.push('placeholder="已填写，留空保持不变"');
      attrs.push('autocomplete="off"');
      input = `<input type="${type}"${attrs.join(" ")}>`;
    } else {
      input = `<input type="${type}"${attrs.join(" ")} value="${escapeHtml(value)}">`;
    }
  }
  const help = `<p class="field-help" id="${helpId}">${escapeHtml(fieldHelp(field))}</p>`;
  const errorHTML = error
    ? `<p class="field-error" id="${errorId}" data-install-error="${escapeHtml(field.name)}" role="alert">请修正：${escapeHtml(error)}</p>`
    : "";
  if (control === "switch") {
    return `<div class="install-field install-field-switch" data-install-field-row="${escapeHtml(field.name)}" data-invalid="${Boolean(error)}">
    <label class="install-switch" for="${id}">${input}<span>${label}</span></label>
    ${help}
    ${errorHTML}
  </div>`;
  }
  return `<div class="install-field" data-install-field-row="${escapeHtml(field.name)}" data-invalid="${Boolean(error)}">
    <label for="${id}">${label}</label>
    ${input}
    ${help}
    ${errorHTML}
  </div>`;
}

function renderMetaField({ id, label, name, meta, value, error, help }) {
  const attrs = [
    `id="${id}"`,
    `name="${name}"`,
    `data-install-meta="${meta}"`,
    `value="${escapeHtml(value)}"`,
    "required",
    'aria-required="true"',
  ];
  if (error) attrs.push('aria-invalid="true"');
  attrs.push(`aria-describedby="${id}-help${error ? ` ${id}-error` : ""}"`);
  return `<div class="install-field" data-install-field-row="${escapeHtml(meta)}" data-invalid="${Boolean(error)}">
    <label for="${id}">${escapeHtml(label)}<span class="required-mark" aria-hidden="true"> *</span></label>
    <input type="text"${attrs.join(" ")}>
    <p class="field-help" id="${id}-help">${escapeHtml(help)}</p>
    ${error ? `<p class="field-error" id="${id}-error" data-install-error="${escapeHtml(meta)}" role="alert">请修正：${escapeHtml(error)}</p>` : ""}
  </div>`;
}

function renderInstallForm(entry, entryIndex, key, active) {
  const draft = active && active.draft ? active.draft : null;
  const errors = active && active.errors ? active.errors : {};
  const name = draft && typeof draft.name === "string" ? draft.name : (entry.id || "");
  const namespace = draft && typeof draft.namespace === "string" ? draft.namespace : DEFAULT_TARGET_NAMESPACE;
  const config = configStructure(entry);
  const fields = config.usable
    ? config.fields.map((field, index) => renderInstallField(field, entryIndex, index, draft, errors)).join("")
    : "";
  const configHTML = config.usable
    ? config.fields.length === 0
      ? `<p class="hint">此定义显式声明无安装参数，可直接预检。</p>`
      : `<div class="install-grid">${fields}</div>`
    : `<p class="reason">${escapeHtml(config.reason)}</p>`;
  const metadata = [
    renderMetaField({
      id: `install-${entryIndex}-name`,
      label: "实例名称",
      name: "instanceName",
      meta: "name",
      value: name,
      error: errors.$name ? String(errors.$name) : "",
      help: "创建后的 Application 名称",
    }),
    renderMetaField({
      id: `install-${entryIndex}-namespace`,
      label: "目标命名空间",
      name: "namespace",
      meta: "namespace",
      value: namespace,
      error: errors.$namespace ? String(errors.$namespace) : "",
      help: "应用与下游对象写入的命名空间",
    }),
    `<div class="install-field install-static-field">
      <span class="install-label">安装版本</span>
      <p class="install-static">${escapeHtml(entry.version || "未给出")}${entry.source ? ` · ${escapeHtml(entry.source)}` : ""}</p>
      <p class="field-help">由所选目录条目提供</p>
    </div>`,
  ].join("");
  return `<form class="install-wizard install-form" data-install-form="${escapeHtml(key)}" data-install-entry="${escapeHtml(entry.id || "")}" novalidate>
  ${renderInstallSteps(1)}
  <fieldset class="install-section">
    <legend>实例</legend>
    <div class="install-grid">${metadata}</div>
  </fieldset>
  <fieldset class="install-section">
    <legend>安装参数</legend>
    ${configHTML}
  </fieldset>
  <div class="install-actions">
    <button type="submit" class="install-submit">生成安装预检</button>
  </div>
</form>`;
}

function renderInstallPreflightPending(active) {
  return `<section class="install-wizard" data-install-stage="preflight">
  ${renderInstallSteps(2)}
  <p class="install-state" data-install-state="loading">正在生成安装预检…</p>
  <p class="hint">预检只读取计划，不创建对象。</p>
  <div class="install-actions"><button type="button" data-install-cancel="${escapeHtml(active.key)}">取消</button></div>
</section>`;
}

function renderInstallPreflightFailure(active) {
  return `<section class="install-wizard" data-install-stage="preflight-failed">
  ${renderInstallSteps(2)}
  ${renderFormFailure(active.failure, "install-preflight")}
  <p class="hint">预检未创建任何对象；可以重试或返回修改参数。</p>
  <div class="install-actions">
    <button type="button" data-install-retry-preflight="${escapeHtml(active.key)}">重新预检</button>
    <button type="button" data-install-edit="${escapeHtml(active.key)}">返回修改参数</button>
    <button type="button" data-install-cancel="${escapeHtml(active.key)}">取消</button>
  </div>
</section>`;
}

function renderPlanParam(field, values) {
  const value = Object.prototype.hasOwnProperty.call(values, field.name) ? values[field.name] : undefined;
  let text = "";
  if (field.sensitive) {
    text = value !== undefined && value !== null && value !== "" ? "已设置（不回显）" : "未设置";
  } else if (value === undefined) {
    text = "未填写（由控制面取默认值）";
  } else {
    text = `${formatInstallValue(field, value)}（${fieldTypeLabel(field)}）`;
  }
  return `<div class="plan-param" data-plan-field="${escapeHtml(field.name)}" data-sensitive="${Boolean(field.sensitive)}"><dt>${escapeHtml(fieldLabel(field))}</dt><dd>${escapeHtml(text)}</dd></div>`;
}

function renderPlanDiff(plan, redact) {
  const groups = [
    ["create", "将创建", Array.isArray(plan.create) ? plan.create : []],
    ["update", "将改写", Array.isArray(plan.update) ? plan.update : []],
    ["delete", "将删除", Array.isArray(plan.delete) ? plan.delete : []],
  ];
  const rendered = [];
  for (const [kind, title, items] of groups) {
    if (items.length === 0) continue;
    const rows = items
      .map((item) => {
        const ref = item && item.ref ? item.ref : item;
        const label = objectLabel(ref) || "未给出对象";
        const changes = item && Array.isArray(item.changes)
          ? item.changes.map((change) => (change && change.path ? String(change.path) : "")).filter(Boolean)
          : [];
        const suffix = changes.length > 0 ? `（${changes.join("、")}）` : "";
        return `<li data-plan-object="${kind}">${escapeHtml(redact(label + suffix))}</li>`;
      })
      .join("");
    rendered.push(`<div class="plan-diff-group" data-plan-diff="${kind}"><h5>${escapeHtml(title)}</h5><ul class="values">${rows}</ul></div>`);
  }
  return rendered.length > 0 ? rendered.join("") : `<p class="empty">无对象差异</p>`;
}

function renderPlanWarnings(warnings, redact) {
  const list = Array.isArray(warnings) ? warnings.filter(Boolean) : [];
  if (list.length === 0) return "";
  const rows = list
    .map((warning) => {
      const code = warning && warning.code ? String(warning.code) : "";
      const message = warning && warning.message ? String(warning.message) : typeof warning === "string" ? warning : code;
      return `<li${code ? ` data-warning-code="${escapeHtml(code)}"` : ""}>${escapeHtml(redact(message || code))}</li>`;
    })
    .join("");
  return `<section class="install-section" data-install-section="warnings"><h4>预检提示</h4><ul class="values">${rows}</ul></section>`;
}

function renderInstallPlan(active, item, entry, access) {
  const plan = active.plan && typeof active.plan === "object" ? active.plan : {};
  const refusal = active.refusal && typeof active.refusal === "object"
    ? active.refusal
    : plan.refusal && typeof plan.refusal === "object" ? plan.refusal : null;
  const values = active.typedConfig && typeof active.typedConfig === "object" ? active.typedConfig : {};
  const fields = configStructure(entry).fields;
  const secrets = fields
    .filter((field) => field.sensitive)
    .map((field) => values[field.name])
    .filter((value) => value !== undefined && value !== null && String(value) !== "");
  const redact = (text) => secrets.reduce((acc, secret) => acc.split(String(secret)).join("***"), String(text ?? ""));
  const target = active.target && typeof active.target === "object" ? active.target : {};
  const namespace = target.namespace || (active.draft && active.draft.namespace) || "";
  const name = target.name || (active.draft && active.draft.name) || "";
  const owner = access && access.username ? access.username : "当前会话";
  const blockers = [];
  if (refusal) blockers.push(redact(refusal.message || refusal.code || "预检被拒绝"));
  for (const key of ["blockers", "blocked"]) {
    if (!Array.isArray(plan[key])) continue;
    for (const blocker of plan[key]) {
      blockers.push(redact(typeof blocker === "string" ? blocker : (blocker && (blocker.message || blocker.reason)) || "存在阻塞项"));
    }
  }
  const status = catalogueStatus(entry);
  const installEntry = installEntryOf(item, access);
  if (!refusal && blockers.length === 0) {
    if (!status.installable) blockers.push(status.reason);
    else if (!installEntry) blockers.push(installDeniedReason(item, access));
  }
  if (!active.manifest) blockers.push("缺少已预检的安装请求，请重新预检");
  const seen = new Set();
  const uniqueBlockers = blockers.filter((message) => {
    const text = String(message || "");
    if (text === "" || seen.has(text)) return false;
    seen.add(text);
    return true;
  });
  const params = fields.length > 0
    ? `<dl class="install-params">${fields.map((field) => renderPlanParam(field, values)).join("")}</dl>`
    : `<p class="hint">此定义显式声明无安装参数。</p>`;
  const planSummary = typeof plan.summary === "string" && plan.summary !== ""
    ? `<p class="install-plan-summary" data-install-plan-summary="true">${escapeHtml(redact(plan.summary))}</p>`
    : "";
  const refusalLine = refusal
    ? `<p class="reason install-refusal" data-install-refusal="${escapeHtml(refusal.code || "")}">${escapeHtml(redact(refusal.message || refusal.code || "预检被拒绝"))}</p>`
    : "";
  const blockedLine = uniqueBlockers.length > 0
    ? `<p class="reason install-blocked" data-install-blocked="true">${escapeHtml(uniqueBlockers[0])}</p>`
    : "";
  const confirmFailure = active.confirmFailure
    ? renderFormFailure(active.confirmFailure, "install-confirm")
    : "";
  const confirm = uniqueBlockers.length === 0
    ? active.confirming
      ? `<button type="button" class="install-confirm" data-install-confirm="${escapeHtml(active.key)}" disabled data-pending="true">正在提交…</button>`
      : `<button type="button" class="install-confirm" data-install-confirm="${escapeHtml(active.key)}">确认安装</button>`
    : "";
  const statusLine = refusal || uniqueBlockers.length > 0
    ? `<p class="install-state" data-install-state="blocked">预检未通过 · 尚未创建对象</p>`
    : `<p class="install-state" data-install-state="passed">预检通过 · 尚未创建对象</p>`;
  return `<section class="install-wizard" data-install-stage="${escapeHtml(active.stage)}" data-install-plan="true">
  ${renderInstallSteps(2)}
  ${statusLine}
  ${planSummary}
  <dl class="install-summary">
    <div class="meta-row"><dt>版本</dt><dd>${escapeHtml(entry.version || "未给出")}</dd></div>
    <div class="meta-row"><dt>来源</dt><dd>${escapeHtml(entry.source || "未给出")}</dd></div>
    <div class="meta-row"><dt>目标 / 所有者</dt><dd>${escapeHtml(`${namespace}/${name}`)} · ${escapeHtml(owner)}</dd></div>
    <div class="meta-row"><dt>目标命名空间</dt><dd data-install-target-namespace="${escapeHtml(namespace)}">${escapeHtml(namespace)}</dd></div>
    <div class="meta-row"><dt>声明权限</dt><dd>${renderPermissions(entry.permissions)}</dd></div>
    <div class="meta-row"><dt>依赖</dt><dd>${renderDependencies(entry.dependencies)}</dd></div>
  </dl>
  <section class="install-section" data-install-section="params"><h4>安装参数</h4>${params}</section>
  <section class="install-section" data-install-section="plan"><h4>对象差异</h4>${renderPlanDiff(plan, redact)}</section>
  ${renderPlanWarnings(plan.warnings, redact)}
  ${refusalLine}
  ${blockedLine}
  ${confirmFailure}
  <div class="install-actions">
    ${confirm}
    <button type="button" data-install-edit="${escapeHtml(active.key)}"${active.confirming ? " disabled" : ""}>返回修改参数</button>
    <button type="button" data-install-cancel="${escapeHtml(active.key)}"${active.confirming ? " disabled" : ""}>取消</button>
  </div>
</section>`;
}

function renderInstallConditions(conditions) {
  const list = Array.isArray(conditions) ? conditions.filter(Boolean) : [];
  if (list.length === 0) return "";
  const rows = list
    .map((condition) => {
      const type = condition.type ? String(condition.type) : "条件";
      const status = condition.status ? String(condition.status) : "";
      const reason = condition.reason ? String(condition.reason) : "";
      const message = condition.message ? String(condition.message) : "";
      const detail = [reason, message].filter(Boolean).join("：");
      return `<li data-condition-type="${escapeHtml(type)}" data-condition-status="${escapeHtml(status)}"><strong>${escapeHtml(type)}</strong>${status ? `（${escapeHtml(status)}）` : ""}${detail ? ` · ${escapeHtml(detail)}` : ""}</li>`;
    })
    .join("");
  return `<ul class="install-conditions" data-install-conditions="true">${rows}</ul>`;
}

function renderInstallAccepted(active) {
  const ref = active.accepted ? active.accepted.ref : null;
  const repeated = active.accepted && active.accepted.idempotent ? "（重复提交，结果不变）" : "";
  const refText = ref ? refLabel(ref) : "";
  const accepted = `<section class="accepted install-accepted" data-install-accepted="true" data-idempotent="${Boolean(active.accepted && active.accepted.idempotent)}">
    <h4>安装已受理${escapeHtml(repeated)}</h4>
    ${refText ? `<p class="accepted-ref">对象：${escapeHtml(refText)}</p>` : ""}
    <p class="hint">受理不等于成功；进度与终态从控制面读回。</p>
  </section>`;
  const result = active.result || null;
  let resultHTML = "";
  let retry = "";
  let close = true;
  if (!result) {
    resultHTML = `<p class="install-state" data-install-result="reading">正在读取安装进度…</p>`;
  } else if (result.failure) {
    const failure = result.failure;
    const code = failure && failure.code ? failure.code : "internal";
    const message = failure && failure.message ? failure.message : "安装进度读取失败";
    const stage = failure && failure.stage ? ` · ${escapeHtml(failure.stage)}` : "";
    resultHTML = `<section class="failure" data-install-result="read-failed" data-code="${escapeHtml(code)}">
      <p class="message">${escapeHtml(message)}</p>
      <p class="detail">${escapeHtml(code)}${stage}</p>
    </section>`;
    retry = `<button type="button" data-install-retry-read="${escapeHtml(active.key)}">重新读取进度</button>`;
  } else if (!result.row) {
    resultHTML = `<p class="install-state" data-install-result="pending" data-install-phase="">安装已受理 · 等待实例出现</p>
      <p class="hint">尚未读到就绪结果，不列为安装成功。</p>`;
  } else {
    const row = result.row;
    const phase = typeof row.phase === "string" && row.phase !== "" ? row.phase : "未给出";
    const health = typeof row.health === "string" && row.health !== "" ? row.health : "未给出";
    const ready = row.phase === "Ready";
    const failed = row.phase === "Failed";
    const state = ready ? "ready" : failed ? "failed" : "pending";
    const title = ready ? "安装完成：已就绪" : failed ? "安装失败" : `安装已受理 · ${phase}`;
    const conditions = Array.isArray(row.conditions) ? row.conditions : [];
    let reason = "";
    if (failed) {
      const messages = conditions.map((condition) => condition && (condition.message || condition.reason)).filter(Boolean);
      reason = messages.length > 0
        ? `<p class="reason" data-install-failure-reason="true">${escapeHtml(messages.join("；"))}</p>`
        : `<p class="reason" data-install-failure-reason="true">控制面未给出失败原因；请查看程序管理或最近事件。</p>`;
    }
    const version = typeof row.currentVersion === "string" && row.currentVersion !== "" ? row.currentVersion : "";
    const hint = !ready && !failed ? `<p class="hint">尚未读到就绪结果，不列为安装成功。</p>` : "";
    resultHTML = `<section class="install-result" data-install-result="${state}" data-install-phase="${escapeHtml(row.phase || "")}">
      <h4>${escapeHtml(title)}</h4>
      ${reason}
      <dl class="install-result-meta">
        <div class="meta-row"><dt>阶段</dt><dd>${escapeHtml(phase)}</dd></div>
        <div class="meta-row"><dt>健康</dt><dd>${escapeHtml(health)}</dd></div>
        ${version ? `<div class="meta-row"><dt>版本</dt><dd>${escapeHtml(version)}</dd></div>` : ""}
      </dl>
      ${renderInstallConditions(conditions)}
      ${hint}
    </section>`;
    if (!ready && !failed) {
      retry = `<button type="button" data-install-retry-read="${escapeHtml(active.key)}">重新读取进度</button>`;
    }
  }
  const actions = retry || close
    ? `<div class="install-actions">${retry}<button type="button" data-install-close="${escapeHtml(active.key)}">返回应用中心</button></div>`
    : "";
  return `<section class="install-wizard" data-install-stage="accepted">
  ${renderInstallSteps(3)}
  ${accepted}
  ${resultHTML}
  ${actions}
</section>`;
}

// renderEntries renders the desktop entries with the application they point
// at, whether it is openable, and the modification entry the page declares.
// The removal button appears only for a role the action admits (KOSD-C-59).
function renderEntries(item, access) {
  const entries = Array.isArray(item.value) ? item.value : [];
  if (entries.length === 0) {
    return `<p class="empty" data-empty="entries">${escapeHtml(emptyStateText(item, access, EMPTY))}</p>`;
  }
  const canRemove = permits(access, item.action);
  const rows = entries
    .map((entry) => {
      const state = entry.isAvailable
        ? `<span class="available" data-available="true">可用</span>`
        : `<span class="unavailable" data-available="false">不可用：${escapeHtml(entry.reason || "原因未知")}</span>`;
      const action = canRemove
        ? renderActionButton(item.action, "移除", access, { name: entry.name, namespace: entry.namespace || "" })
        : "";
      return `<tr data-entry="${escapeHtml(entry.name)}">
        <td class="display-name">${escapeHtml(entry.displayName || entry.name)}</td>
        <td class="application">${escapeHtml(entry.application)}</td>
        <td class="visibility">${escapeHtml(visibilityLabel(entry.visibility))}</td>
        <td class="order">${escapeHtml(entry.order)}</td>
        <td class="state">${state}</td>
        <td class="address">${escapeHtml(entry.address || entry.endpoint || "")}</td>
        <td class="row-actions">${action}</td>
      </tr>`;
    })
    .join("");
  return `<table class="entries"><thead><tr><th>名称</th><th>应用</th><th>可见性</th><th>排序</th><th>状态</th><th>地址</th><th></th></tr></thead><tbody>${rows}</tbody></table>`;
}

// renderApplications renders the installed applications the session may see.
function renderApplications(item) {
  const applications = Array.isArray(item.value) ? item.value : [];
  if (applications.length === 0) return `<p class="empty">${EMPTY}</p>`;
  const rows = applications
    .map(
      (application) => `<tr data-application="${escapeHtml(application.name)}">
        <td class="name">${escapeHtml(application.name)}</td>
        <td class="namespace">${escapeHtml(application.namespace || "")}</td>
        <td class="phase">${escapeHtml(application.phase || "")}</td>
        <td class="health">${escapeHtml(application.health || "")}</td>
      </tr>`,
    )
    .join("");
  return `<table class="applications"><thead><tr><th>应用</th><th>命名空间</th><th>阶段</th><th>健康</th></tr></thead><tbody>${rows}</tbody></table>`;
}

// renderRecent renders the browser-local recent list; the empty state says the
// browser holds nothing yet.
function renderRecent(item) {
  const recent = Array.isArray(item.value) ? item.value : [];
  if (recent.length === 0) return `<p class="empty" data-empty="recent">${EMPTY}</p>`;
  const rows = recent
    .map(
      (entry) => `<li data-recent="${escapeHtml(entry.name)}">
        <span class="recent-name">${escapeHtml(entry.name)}</span>
        <time>${escapeHtml(formatTime(entry.openedAt))}</time>
      </li>`,
    )
    .join("");
  return `<ol class="recent">${rows}</ol>`;
}

// renderNotifications renders the notification centre from the event read
// (KOSD-C-64): the same events the object route answers, each with the
// account's read state and the watermark it last marked (DASH-C-27). The
// mark-read entry appears only for a role the action admits.
function renderNotifications(item, access) {
  const centre = item.value && typeof item.value === "object" ? item.value : null;
  const events = centre && Array.isArray(centre.events) ? centre.events : [];
  const hasReadState = Boolean(centre) && typeof centre.unread === "number";
  const unread = hasReadState ? centre.unread : 0;
  const summary = hasReadState ? renderNotificationSummary(centre) : "";
  const markRead =
    hasReadState && unread > 0 && permits(access, item.action)
      ? `<p class="item-actions">${renderActionButton(item.action, "标为已读", access)}</p>`
      : "";
  if (events.length === 0) return `${summary}${markRead}<p class="empty" data-empty="notifications">${EMPTY}</p>`;
  const rows = events
    .map(
      (event) => `<li data-event="${escapeHtml(event.name)}" data-type="${escapeHtml(event.type)}"${typeof event.read === "boolean" ? ` data-read="${event.read}"` : ""}>
        <span class="read-state" data-read="${event.read === true}">${typeof event.read === "boolean" ? (event.read ? "已读" : "未读") : ""}</span>
        <span class="event-type" data-status="${escapeHtml(event.type === "Warning" ? "warning" : "normal")}">${escapeHtml(eventTypeLabel(event.type))}</span>
        <span class="event-reason">${escapeHtml(event.reason)}</span>
        <span class="event-message">${escapeHtml(event.message)}</span>
        <span class="event-object">${escapeHtml(objectLabel(event.involvedObject))}</span>
        <time>${escapeHtml(formatTime(event.lastSeen))}</time>
        <span class="event-count">×${escapeHtml(event.count)}</span>
      </li>`,
    )
    .join("");
  return `${summary}${markRead}<ul class="events">${rows}</ul>`;
}

// renderNotificationSummary states the unread count, the watermark the account
// last marked and the read window.
function renderNotificationSummary(centre) {
  const unread = centre.unread > 0 ? `未读 ${centre.unread}` : "全部已读";
  const readThrough = centre.readThrough ? ` · 已读至 ${escapeHtml(formatTime(centre.readThrough))}` : "";
  const window = centre.window ? ` · 窗口 ${escapeHtml(centre.window)}` : "";
  return `<p class="notifications-summary" data-unread="${escapeHtml(centre.unread)}">${escapeHtml(unread)}${readThrough}${window}</p>`;
}

function objectLabel(reference) {
  if (!reference || typeof reference !== "object") return "";
  return [reference.kind, reference.namespace, reference.name].filter(Boolean).join("/");
}

// renderValue renders a value no dedicated renderer covers: a table for a list
// of records, a definition list for one record, and text otherwise.
export function renderValue(value) {
  if (value === null || value === undefined) return `<p class="empty">${EMPTY}</p>`;
  if (Array.isArray(value)) {
    if (value.length === 0) return `<p class="empty">${EMPTY}</p>`;
    if (value.every((row) => row && typeof row === "object" && !Array.isArray(row))) {
      return renderTable(value);
    }
    return `<ul class="values">${value.map((entry) => `<li>${escapeHtml(formatValue(entry))}</li>`).join("")}</ul>`;
  }
  if (typeof value === "object") {
    const rows = Object.entries(value)
      .map(([key, entry]) => `<dt>${escapeHtml(key)}</dt><dd>${escapeHtml(formatValue(entry))}</dd>`)
      .join("");
    return `<dl class="record">${rows}</dl>`;
  }
  return `<p class="scalar">${escapeHtml(formatValue(value))}</p>`;
}

function renderTable(rows) {
  const columns = Object.keys(rows[0]).slice(0, MAX_VALUE_COLUMNS);
  const head = columns.map((column) => `<th>${escapeHtml(column)}</th>`).join("");
  const body = rows
    .map((row) => `<tr>${columns.map((column) => `<td>${renderCell(row[column])}</td>`).join("")}</tr>`)
    .join("");
  return `<table class="values"><thead><tr>${head}</tr></thead><tbody>${body}</tbody></table>`;
}

// renderCell renders one table cell. A nested record keeps its field names and
// values instead of collapsing into one opaque JSON blob, so an object's status
// and conditions read as their declared fields.
function renderCell(value, depth = 0) {
  if (value === null || value === undefined) return "";
  if (Array.isArray(value)) {
    if (value.length === 0) return "";
    return `<ul class="values">${value.map((entry) => `<li>${renderCell(entry, depth + 1)}</li>`).join("")}</ul>`;
  }
  if (typeof value === "object") {
    if (depth >= NESTED_DEPTH) return escapeHtml(JSON.stringify(value));
    const rows = Object.entries(value)
      .map(([key, entry]) => `<dt>${escapeHtml(key)}</dt><dd>${renderCell(entry, depth + 1)}</dd>`)
      .join("");
    return `<dl class="record">${rows}</dl>`;
  }
  return escapeHtml(formatValue(value));
}

// refLabel renders one object reference the control plane answered.
function refLabel(reference) {
  if (!reference || typeof reference !== "object") return "";
  return [reference.group, reference.kind, reference.namespace, reference.name].filter(Boolean).join("/");
}

// renderActionAnswer states that a write was accepted and names the object it
// references (KOSD-C-13). It never claims completion: progress and the terminal
// state are read from that object's status and conditions (KOSD-C-12).
export function renderActionAnswer(answer) {
  if (!answer) return "";
  const ref = refLabel(answer.ref);
  const repeated = answer.idempotent ? "（重复提交，结果不变）" : "";
  return `<section class="accepted" data-accepted="true" data-idempotent="${Boolean(answer.idempotent)}">
    <p class="accepted-title">已接受${escapeHtml(repeated)}</p>
    ${ref ? `<p class="accepted-ref">对象：${escapeHtml(ref)}</p>` : ""}
    <p class="hint">进度与终态取自该对象的状态与条件。</p>
  </section>`;
}

function formatValue(value) {
  if (value === null || value === undefined) return "";
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}

// renderFailure renders one refusal in the control-plane envelope, so a caller
// reads the same code and stage from the page as from the API (KOSD-C-12).
function renderFailure(failure) {
  const code = failure && failure.code ? failure.code : "internal";
  const message = failure && failure.message ? failure.message : "请求失败";
  const stage = failure && failure.stage ? failure.stage : "";
  const status = failure && failure.status ? failure.status : "";
  return `<section class="failure" data-code="${escapeHtml(code)}" data-status="${escapeHtml(status)}">
    <h2>无法完成</h2>
    <p class="message">${escapeHtml(message)}</p>
    <p class="detail">${escapeHtml(code)}${stage ? ` · ${escapeHtml(stage)}` : ""}</p>
    ${failure && failure.retryable ? `<p class="retryable">可以重试</p>` : ""}
    <button type="button" data-action="retry">重试</button>
  </section>`;
}
