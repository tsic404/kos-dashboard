// The taskbar and window surfaces (DASH-C-74). The taskbar lists the current
// workspace's running windows and nothing else; a window in its error state
// offers restart and close instead of a frame. Every value here comes from the
// front's window-session answer, so the browser keeps no second copy of the
// open set, the z-order or the focus.

import { escapeHtml } from "./html.js";
import { taskbarOf } from "./windows.js";

const STATE_LABELS = {
  opening: "正在打开",
  normal: "",
  minimized: "已最小化",
  maximized: "已最大化",
  fullscreen: "全屏",
  snapped: "已吸附",
  closing: "正在关闭",
  error: "错误",
};

// renderTaskbar renders the centred bottom taskbar (DASH-C-77): the start and
// search entries, the account's fixed and running applications, the current
// workspace's windows with the frontmost marked, and the tray with the clock
// and show-desktop control on the right. A window of another workspace is
// absent, so switching workspaces changes the bar without touching the windows
// themselves (DASH-C-74). mounted, when given, limits the bar to the windows
// this page mounted: a page load restores no open set.
export function renderTaskbar(
  session,
  { mounted = null, apps = [], dockHTML = "", trayOpen = false, desktopShown = false, now = new Date() } = {},
) {
  const shown = mounted === null ? null : new Set(mounted);
  const names = new Map((Array.isArray(apps) ? apps : []).map((app) => [app.id, app.name]));
  const windows = taskbarOf(session).filter((window) => shown === null || shown.has(window.id));
  const workspaces = renderWorkspaces(session);
  const items = windows
    .map(
      (window) => `
    <button type="button" class="dock-btn dock-task" data-command="window-focus" data-window="${escapeHtml(window.id)}" data-taskbar-window="${escapeHtml(window.id)}" data-app="${escapeHtml(window.application)}"
      data-state="${escapeHtml(window.state)}" data-focused="${Boolean(window.isFocused)}" title="${escapeHtml(names.get(window.application) || window.application)}" aria-label="${escapeHtml(names.get(window.application) || window.application)}${STATE_LABELS[window.state] ? ` · ${escapeHtml(STATE_LABELS[window.state])}` : ""}">
      <span class="dock-glyph" aria-hidden="true">${escapeHtml(firstCharacter(names.get(window.application) || window.application))}</span>
    </button>`,
    )
    .join("");
  const clock = clockOf(now);
  return `
<footer class="dockbar" data-dockbar data-taskbar data-workspace="${escapeHtml(workspaceOf(session))}" data-count="${windows.length}" data-desktop-shown="${Boolean(desktopShown)}">
  <div class="dockbar-side">${workspaces}</div>
  <nav class="dockbar-center" aria-label="开始与运行中的应用">
    <button type="button" class="dock-btn dock-start" data-action="launcher" data-launcher-entry="start" aria-label="开始" title="开始">
      <span class="start-mark" aria-hidden="true"><span></span><span></span><span></span><span></span></span>
    </button>
    <button type="button" class="dock-btn dock-search" data-action="search" data-search-entry aria-label="搜索" title="搜索">
      <svg viewBox="0 0 20 20" aria-hidden="true"><circle cx="8.5" cy="8.5" r="5.5" fill="none" stroke="currentColor" stroke-width="1.6"/><path d="M12.6 12.6 17 17" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>
    </button>
    ${dockHTML}
    <ul class="dock-tasks">${items}</ul>
  </nav>
  <div class="tray" aria-label="系统托盘">
    <button type="button" class="dock-btn tray-desktop" data-command="show-desktop" aria-pressed="${Boolean(desktopShown)}" aria-label="${desktopShown ? "显示窗口" : "显示桌面"}" title="${desktopShown ? "显示窗口" : "显示桌面"}"></button>
    <button type="button" class="tray-button" data-command="tray" data-tray-entry aria-expanded="${Boolean(trayOpen)}" aria-label="通知中心和快速设置">
      <svg class="tray-bell" viewBox="0 0 20 20" aria-hidden="true"><path d="M10 2.5a5 5 0 0 0-5 5v3.1l-1.3 2.2a.8.8 0 0 0 .7 1.2h11.2a.8.8 0 0 0 .7-1.2L15 10.6V7.5a5 5 0 0 0-5-5Z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/><path d="M8.2 16a1.9 1.9 0 0 0 3.6 0" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/></svg>
      <span class="tray-clock"><span>${escapeHtml(clock.time)}</span><small>${escapeHtml(clock.date)}</small></span>
    </button>
  </div>
</footer>`;
}

// clockOf renders the tray clock the prototype shows.
function clockOf(now) {
  const moment = now instanceof Date ? now : new Date();
  const pad = (value) => String(value).padStart(2, "0");
  return {
    time: `${pad(moment.getHours())}:${pad(moment.getMinutes())}`,
    date: `${moment.getFullYear()}/${pad(moment.getMonth() + 1)}/${pad(moment.getDate())}`,
  };
}

function firstCharacter(value) {
  const text = String(value ?? "").trim();
  return text ? text.slice(0, 1) : "?";
}

// renderWorkspaces renders the session's workspaces as the taskbar's switcher;
// the current one is marked, and switching only changes which windows the bar
// lists (DASH-C-74). The trailing button creates a workspace, so the workspace
// grouping is reachable from the shell and not only from the API.
function renderWorkspaces(session) {
  const workspaces = Array.isArray(session && session.workspaces) ? session.workspaces : [];
  const current = workspaceOf(session);
  // One workspace needs no switcher: the prototype's bar shows none, and the
  // create entry lives in the tray's quick settings (DASH-C-74).
  if (workspaces.length <= 1) return "";
  const entries = workspaces
    .map(
      (workspace) => `<button type="button" class="taskbar-workspace" data-command="workspace" data-workspace="${escapeHtml(workspace)}"${workspace === current ? ' aria-current="true"' : ""}>${escapeHtml(workspace)}</button>`,
    )
    .join("");
  const create = `<button type="button" class="taskbar-workspace-new" data-command="workspace-create" title="新建工作区" aria-label="新建工作区">＋</button>`;
  return `<nav class="taskbar-workspaces" aria-label="工作区">${entries}${create}</nav>`;
}

// renderWindowChrome is the content of one window's bar: its title, the
// transitions DASH-C-74 allows from its state, and the workspace the window is
// grouped into. A state offers no transition it cannot take. Pinning is a
// layout attribute, so the bar offers it in every live state (DASH-C-27).
export function renderWindowChrome(window, app = null, workspaces = []) {
  if (!window || window.state === "error") return "";
  const title = (app && app.name) || window.application;
  const commands = windowCommands(window).join("");
  const pin = `<button type="button" class="window-pin" data-command="window-pin" data-window="${escapeHtml(window.id)}" aria-pressed="${Boolean(window.isPinned)}">${window.isPinned ? "取消固定" : "固定"}</button>`;
  const close = `<button type="button" class="window-close" data-command="window-close" data-window="${escapeHtml(window.id)}">关闭${window.isUnsaved ? "（未保存）" : ""}</button>`;
  return `<span class="window-title">${escapeHtml(title)}</span>${renderWindowWorkspace(window, workspaces)}${commands}${pin}${close}`;
}

// renderWindowWorkspace is the control that moves one window into a workspace.
// The list is the session's; a window is grouped by one of its values only
// (DASH-C-74).
function renderWindowWorkspace(window, workspaces) {
  const names = Array.isArray(workspaces) ? workspaces : [];
  if (names.length === 0) return "";
  const options = names
    .map(
      (workspace) => `<option value="${escapeHtml(workspace)}"${workspace === window.workspace ? " selected" : ""}>${escapeHtml(workspace)}</option>`,
    )
    .join("");
  return `<select class="window-workspace" data-window-workspace="${escapeHtml(window.id)}" aria-label="工作区">${options}</select>`;
}

// windowCommands lists the transitions one state allows (DASH-C-74): normal and
// minimized and maximized convert into each other through normal, and a normal,
// maximized or fullscreen window may fill the display (DASH-C-74). Offering a
// transition the front refuses would leave the window unchanged.
function windowCommands(window) {
  const windowId = escapeHtml(window.id);
  const restore = `<button type="button" class="window-restore" data-command="window-restore" data-window="${windowId}">恢复</button>`;
  const minimize = `<button type="button" class="window-minimize" data-command="window-minimize" data-window="${windowId}">最小化</button>`;
  const maximize = `<button type="button" class="window-maximize" data-command="window-maximize" data-window="${windowId}">最大化</button>`;
  const fullscreen = `<button type="button" class="window-fullscreen" data-command="window-fullscreen" data-window="${windowId}">全屏</button>`;
  const snapLeft = `<button type="button" class="window-snap" data-command="window-snap" data-edge="left" data-window="${windowId}">吸附左半</button>`;
  const snapRight = `<button type="button" class="window-snap" data-command="window-snap" data-edge="right" data-window="${windowId}">吸附右半</button>`;
  switch (window.state) {
    case "normal":
      return [minimize, maximize, fullscreen, snapLeft, snapRight];
    case "minimized":
      return [restore];
    case "maximized":
      return [restore, fullscreen];
    case "fullscreen":
      return [restore, snapLeft, snapRight];
    case "snapped":
      return [restore];
    default:
      return [];
  }
}

// renderWindowErrorBody is the body of an error window: why it stopped, and the
// restart and close commands (DASH-C-74). A window that crashed or missed its
// heartbeat never disappears silently.
export function renderWindowErrorBody(window) {
  const reason = (window && window.errorReason) || "窗口已停止运行";
  const windowId = escapeHtml(window && window.id);
  return `<p class="window-error" data-window-error="true">${escapeHtml(reason)}</p>
  <button type="button" class="window-restart" data-command="window-restart" data-window="${windowId}">重启</button>
  <button type="button" class="window-close" data-command="window-close" data-window="${windowId}">关闭</button>`;
}

// workspaceOf names the workspace the session shows.
function workspaceOf(session) {
  return session && typeof session.currentWorkspace === "string" ? session.currentWorkspace : "";
}
