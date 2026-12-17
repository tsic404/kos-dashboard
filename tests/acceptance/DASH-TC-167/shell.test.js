// DASH-TC-167 from the browser side: the bottom taskbar tells a fixed
// application from an open window and marks the front one; a window follows a
// drag and a resize, and the title area snaps it to half the viewport; show
// desktop hides the windows that were visible and a second use brings exactly
// those back, never a window that was already minimized on its own; the shell
// has no global top bar (DASH-AC-75, DASH-C-74, DASH-C-77).

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { createApi } from "../../../pkg/bff/assets/shell/api.js";
import { createApp } from "../../../pkg/bff/assets/shell/app.js";
import {
  desktopPage,
  dockView,
  filesApp,
  launcherView,
  notesApp,
  openSessionFor,
  registry,
  windowOf,
} from "../../shell/fixtures.js";
import {
  elementWith,
  fakeDocument,
  fakeElement,
  fakeEventSource,
  fakeFetch,
  fakeWindow,
  memoryStorage,
  reply,
} from "../../shell/harness.js";

// chartsApp is a third installed application, pinned but never opened, so the
// bar has a fixed-only entry next to the running windows.
const chartsApp = {
  id: "charts",
  name: "图表",
  version: "1.0.0",
  icon: "assets/icon.svg",
  entry: "https://charts.apps.example.test/index.html",
  window: {
    width: 800,
    height: 600,
    minWidth: 320,
    minHeight: 240,
    resizable: true,
    mode: "multi",
    defaultState: "normal",
  },
  permissions: [],
  extension: "charts-ext",
  component: "charts",
  digest: "sha256:3333333333333333333333333333333333333333333333333333333333333333",
  surfaces: ["launcher", "dock"],
};

// archiveApp is installed and pinned but never opened either; it is the
// fixed-only entry the taskbar must not present as running.
const archiveApp = {
  ...chartsApp,
  id: "archive",
  name: "归档",
  extension: "archive-ext",
  component: "archive",
};

const appsAnswer = { items: [filesApp, notesApp, chartsApp, archiveApp], notReady: [] };
const dock = {
  ...dockView,
  pinned: ["archive"],
  applications: ["files", "notes", "charts", "archive"],
};
const launcher = {
  ...launcherView,
  applications: ["files", "notes", "charts", "archive"],
};

// sessionWith renders one window-session answer; the taskbar is the front's own
// answer for the current workspace.
function sessionWith(windows, focused = "", layout = null) {
  const marked = windows.map((window) => ({ ...window, isFocused: window.id === focused }));
  return {
    windows: marked,
    workspaces: ["main"],
    currentWorkspace: "main",
    taskbar: marked,
    address: "",
    appInstances: Object.fromEntries(marked.map((window) => [window.id, `instance-${window.instance}`])),
    ...(layout ? { layout } : {}),
  };
}

// openAnswer renders one open answer: the session, the application instance
// that mounts the frame and the signed frame address (KOSD-C-73).
function openAnswer(app, window, windows, focused) {
  const answer = openSessionFor(app, { window });
  return { ...answer, ...sessionWith(windows, focused), window, instance: answer.instance, sandbox: answer.sandbox, frame: answer.frame };
}

// surfaces answers every read the shell makes before it can open a window.
function surfaces(overrides = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "owner", role: "Owner" }),
    "GET /api/v1/pages": () => reply(200, registry),
    "GET /api/v1/desktop": () => reply(200, desktopPage),
    "POST /api/v1/desktop-entries/legacy-removal/selections:read": () => reply(200, { selections: [] }),
    "GET /api/v1/apps": () => reply(200, appsAnswer),
    "GET /api/v1/dock": () => reply(200, dock),
    "GET /api/v1/launcher": () => reply(200, launcher),
    "GET /api/v1/desktop/windows": () => reply(200, sessionWith([])),
    "PUT /api/v1/preferences/kos-dashboard/windowLayout": () => reply(204),
    ...overrides,
  };
}

// startShell starts the shell over fakes at one browser viewport.
function startShell(routes, { width = 1280, height = 900 } = {}) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const root = { innerHTML: "" };
  const container = fakeElement("div");
  const window = fakeWindow({ innerWidth: width, innerHeight: height });
  const document = fakeDocument();
  const { EventSource } = fakeEventSource();
  const app = createApp({
    api,
    root,
    storage: memoryStorage(),
    EventSource,
    container,
    document,
    window,
    location: { pathname: "/", origin: "https://console.example.test" },
  });
  return { app, root, container, window, document, calls };
}

function click(attributes) {
  return { target: elementWith(attributes) };
}

// waitFor waits for one settled piece of the shell's work.
async function waitFor(predicate, label) {
  const deadline = Date.now() + 2000;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  assert.fail(`timed out waiting for ${label}`);
}

// nodeOf resolves one mounted window node by its session id.
function nodeOf(container, id) {
  return container.children.find((node) => node.getAttribute("data-window") === id) || null;
}

test("桌面有壁纸与快捷方式，底栏是横向居中条且 dock 内联不折叠", async () => {
  const { app, root } = startShell(surfaces());
  await app.start();

  assert.match(root.innerHTML, /data-desktop/, "没有桌面");
  assert.match(root.innerHTML, /class="wallpaper"/, "桌面没有壁纸");
  assert.match(root.innerHTML, /data-shortcut="app:files"/, "桌面没有已安装应用的快捷方式");
  assert.match(root.innerHTML, /data-shortcut="page:appstore"/, "桌面没有页面快捷方式");

  const bar = root.innerHTML.match(/<footer class="dockbar"[\s\S]*?<\/footer>/);
  assert.ok(bar, "没有底部任务栏");
  const markup = bar[0];
  assert.match(markup, /data-dockbar/, "任务栏缺少底栏标记");
  const center = markup.match(/<nav class="dockbar-center"[\s\S]*?<\/nav>/);
  assert.ok(center, "任务栏没有居中的横向分组");
  assert.match(center[0], /data-launcher-entry="start"/, "开始入口不在中间分组");
  assert.match(center[0], /data-search-entry/, "搜索入口不在中间分组");
  assert.match(center[0], /data-dock/, "dock 不在中间分组里");
  assert.match(center[0], /dock-tasks/, "窗口按钮不在中间分组里");
  assert.match(markup, /class="tray"/, "托盘不在底栏右侧");
  assert.doesNotMatch(root.innerHTML, /class="taskbar"/, "仍渲染旧的独立任务栏");

  // The three groups read left to right: start/search, then the dock and the
  // windows, then the tray.
  const start = markup.indexOf("data-launcher-entry");
  const dock = markup.indexOf("data-dock ");
  const tray = markup.indexOf('class="tray"');
  assert.ok(start >= 0 && dock > start && tray > dock, "底栏分组顺序不是横向的");
});

test("任务栏区分仅固定、已打开与前台，且桌面没有全局顶栏", async () => {
  const files = windowOf(filesApp, { id: "w-files", instance: 1 });
  const notes = windowOf(notesApp, { id: "w-notes", instance: 1 });
  const charts = windowOf(chartsApp, { id: "w-charts", instance: 1, state: "minimized" });
  const answers = [
    openAnswer(filesApp, files, [files], "w-files"),
    openAnswer(notesApp, notes, [files, notes], "w-notes"),
    openAnswer(chartsApp, charts, [files, notes, charts], "w-notes"),
  ];
  const { app, root, calls } = startShell(
    surfaces({
      "POST /api/v1/desktop/windows": () => reply(202, answers.shift()),
    }),
  );

  await app.start();
  await app.handleClick(click({ "data-open-app": "files" }));
  await app.handleClick(click({ "data-open-app": "notes" }));
  await app.handleClick(click({ "data-open-app": "charts" }));

  assert.ok(calls.some((call) => call.path === "/api/v1/desktop/windows"), "没有经窗口会话打开应用");
  assert.doesNotMatch(root.innerHTML, /class="topbar"/, "桌面仍有全局顶栏");
  assert.match(
    root.innerHTML,
    /data-dock-app="archive" data-pinned="true" data-running="false"/,
    "仅固定的应用没有单独标出",
  );
  assert.match(
    root.innerHTML,
    new RegExp(`data-taskbar-window="w-notes"[^>]*data-focused="true"`),
    "前台窗口没有在任务栏标出",
  );
  assert.match(
    root.innerHTML,
    new RegExp(`data-taskbar-window="w-files"[^>]*data-focused="false"`),
    "后台窗口被误标为前台",
  );
  assert.match(
    root.innerHTML,
    new RegExp(`data-taskbar-window="w-charts"[^>]*data-state="minimized"`),
    "最小化窗口没有显示状态",
  );
});

test("显示桌面隐藏可见窗口，第二次只恢复原先的可见窗口", async () => {
  const files = windowOf(filesApp, { id: "w-files", instance: 1 });
  const notes = windowOf(notesApp, { id: "w-notes", instance: 1 });
  const charts = windowOf(chartsApp, { id: "w-charts", instance: 1, state: "minimized" });
  const answers = [
    openAnswer(filesApp, files, [files], "w-files"),
    openAnswer(notesApp, notes, [files, notes], "w-notes"),
    openAnswer(chartsApp, charts, [files, notes, charts], "w-notes"),
  ];
  const { app, root, container } = startShell(
    surfaces({
      "POST /api/v1/desktop/windows": () => reply(202, answers.shift()),
    }),
  );

  await app.start();
  await app.handleClick(click({ "data-open-app": "files" }));
  await app.handleClick(click({ "data-open-app": "notes" }));
  await app.handleClick(click({ "data-open-app": "charts" }));

  await app.handleClick(click({ "data-command": "show-desktop" }));

  assert.equal(nodeOf(container, "w-files").getAttribute("data-hidden"), "true", "可见窗口没有被隐藏");
  assert.equal(nodeOf(container, "w-notes").getAttribute("data-hidden"), "true", "可见窗口没有被隐藏");
  assert.equal(nodeOf(container, "w-charts").getAttribute("data-hidden"), "false", "已最小化窗口被再次隐藏");
  assert.match(root.innerHTML, /data-desktop-shown="true"/);

  await app.handleClick(click({ "data-command": "show-desktop" }));

  assert.equal(nodeOf(container, "w-files").getAttribute("data-hidden"), "false", "原可见窗口没有恢复");
  assert.equal(nodeOf(container, "w-notes").getAttribute("data-hidden"), "false", "原可见窗口没有恢复");
  assert.equal(nodeOf(container, "w-charts").getAttribute("data-state"), "minimized", "单独最小化的窗口被恢复");
  assert.match(root.innerHTML, /data-desktop-shown="false"/);
});

test("标题区吸附按视口半幅提交，节点几何取自会话答案", async () => {
  const files = windowOf(filesApp, { id: "w-files", instance: 1 });
  const snapped = { ...files, state: "snapped", bounds: { x: 0, y: 0, width: 640, height: 900 } };
  const { app, root, container, calls } = startShell(
    surfaces({
      "POST /api/v1/desktop/windows": () => reply(202, openAnswer(filesApp, files, [files], "w-files")),
      "PUT /api/v1/desktop/windows/w-files/state": (call) => {
        assert.deepEqual(JSON.parse(call.body), {
          state: "snapped",
          edge: "left",
          viewport: { x: 0, y: 0, width: 1280, height: 900 },
        });
        return reply(200, sessionWith([snapped], "w-files"));
      },
    }),
  );

  await app.start();
  await app.handleClick(click({ "data-open-app": "files" }));
  const chrome = nodeOf(container, "w-files").children[0];
  assert.match(chrome.innerHTML, /data-command="window-snap" data-edge="left"/, "标题区没有贴靠入口");

  await app.handleClick(click({ "data-command": "window-snap", "data-edge": "left", "data-window": "w-files" }));

  assert.ok(
    calls.some((call) => call.method === "PUT" && call.path === "/api/v1/desktop/windows/w-files/state"),
    "贴靠没有写入窗口会话",
  );
  const node = nodeOf(container, "w-files");
  assert.equal(node.getAttribute("data-state"), "snapped");
  assert.equal(node.style.values.get("--window-width"), "640px", "节点没有占半幅");
});

test("拖动标题改变位置，拖动角柄改变大小，松手后提交给窗口会话", async () => {
  const files = windowOf(filesApp, { id: "w-files", instance: 1 });
  const moved = { ...files, bounds: { x: 60, y: 40, width: 800, height: 600 } };
  const resized = { ...files, bounds: { x: 60, y: 40, width: 900, height: 700 } };
  const { app, container, window, calls } = startShell(
    surfaces({
      "POST /api/v1/desktop/windows": () => reply(202, openAnswer(filesApp, files, [files], "w-files")),
      "PUT /api/v1/desktop/windows/w-files/bounds": (call) => {
        const body = JSON.parse(call.body);
        if (body.width === 900) return reply(200, sessionWith([resized], "w-files"));
        assert.deepEqual(body, { x: 60, y: 40, width: 800, height: 600 }, "拖动提交的矩形不对");
        return reply(200, sessionWith([moved], "w-files"));
      },
    }),
  );

  await app.start();
  await app.handleClick(click({ "data-open-app": "files" }));
  const node = nodeOf(container, "w-files");
  const bar = node.children[0];
  const handle = node.children[2];

  bar.dispatch("pointerdown", { button: 0, clientX: 100, clientY: 100 });
  window.dispatch("pointermove", { clientX: 160, clientY: 140 });
  window.dispatch("pointerup", {});
  await waitFor(
    () => calls.some((call) => call.method === "PUT" && call.path.endsWith("/bounds")),
    "拖动后的窗口矩形",
  );
  assert.equal(node.style.values.get("--window-x"), "60px", "拖动没有改变节点位置");

  handle.dispatch("pointerdown", { button: 0, clientX: 800, clientY: 600 });
  window.dispatch("pointermove", { clientX: 900, clientY: 700 });
  window.dispatch("pointerup", {});
  await waitFor(
    () => node.style.values.get("--window-width") === "900px",
    "缩放后的窗口大小",
  );
  assert.equal(node.style.values.get("--window-height"), "700px", "缩放没有改变节点大小");
});

// cssRules extracts the flat rule blocks of the stylesheet. The shell ships one
// plain stylesheet, so the cascade can be checked without a browser.
function cssRules(source) {
  const text = source.replace(/\/\*[\s\S]*?\*\//g, "");
  const rules = [];
  const pattern = /([^{}]+)\{([^{}]*)\}/g;
  let match = null;
  while ((match = pattern.exec(text)) !== null) {
    rules.push({ selector: match[1].trim(), body: match[2], index: match.index });
  }
  return rules;
}

test("布局样式__开始面板与底栏 dock 留在可视区域内", () => {
  const rules = cssRules(readFileSync(new URL("../../../pkg/bff/assets/app.css", import.meta.url), "utf8"));

  // The base .launcher rule centred itself with translateX(-50%). The new
  // placement must clear that transform, or a 480px panel sits half off-screen.
  const launcher = rules.filter((rule) => rule.selector === ".launcher").at(-1);
  assert.ok(launcher, "没有开始面板样式");
  assert.match(launcher.body, /inset:\s*auto auto 64px 16px/, "开始面板没有桌面式定位");
  assert.match(launcher.body, /transform:\s*none/, "开始面板仍带旧的 translateX(-50%)");

  // The dock's position and auto-hide variants set their own transforms. The
  // bar's reset must win the cascade, so it is checked to come after them.
  const variants = rules.filter((rule) => /^\.dock\[data-(position|autohide)/.test(rule.selector));
  assert.ok(variants.length > 0, "没有 dock 位置或自动隐藏样式");
  const reset = rules.find((rule) => rule.selector === ".dockbar .dockbar-center .dock[data-position]");
  assert.ok(reset, "底栏没有针对 dock 位置变体的重置");
  assert.match(reset.body, /position:\s*static/, "底栏 dock 没有改为静态定位");
  assert.match(reset.body, /transform:\s*none/, "底栏 dock 没有清除位置变体的位移");
  assert.ok(
    reset.index > Math.max(...variants.map((rule) => rule.index)),
    "底栏 dock 的重置位于位置变体之前，会被覆盖",
  );
});
