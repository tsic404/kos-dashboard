// The terminal host from the browser side (DASH-TC-166): the terminal page is
// recognised from the top-level `id` and KOSD-C-53 `presentation` of a successful single-page
// answer. Only `terminal-v1` mounts the shell's built-in terminal control; an
// unsupported version shows the incompatible screen without any session
// request or generic fallback; a missing marker, a malformed presentation or
// another id keeps the ordinary page rendering (DASH-C-87, DASH-AC-74,
// KOSD-C-53). An account without the page's role still sees the control
// plane's refusal unchanged, and a disabled component withdraws the entry and
// the page while another page and an open window keep working.

import assert from "node:assert/strict";
import test from "node:test";

import { createApi } from "../../../pkg/bff/assets/shell/api.js";
import { createApp } from "../../../pkg/bff/assets/shell/app.js";
import {
  dockView,
  launcherView,
  notesApp,
  openSessionFor,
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

// terminalPage is the console extension's terminal page with the KOSD-C-53
// presentation marker and the item set the control reads (target types, node
// and Pod candidates, session state and audit).
const terminalPage = (overrides = {}) => ({
  id: "terminal",
  title: "终端",
  location: "desktop",
  requiredRole: "Member",
  readOnly: false,
  presentation: "terminal-v1",
  sources: ["computed", "object", "read", "database"],
  observedAt: "2026-03-01T12:00:00Z",
  stale: false,
  items: [
    {
      id: "target-types",
      label: "目标类型与执行身份",
      source: "computed",
      observedAt: "2026-03-01T12:00:00Z",
      stale: false,
      value: {
        node: { available: true, identity: "root@node", requiredRole: "Owner" },
        pod: { available: true, requiredRole: "Member" },
      },
    },
    {
      id: "node-targets",
      label: "节点目标",
      source: "object",
      observedAt: "2026-03-01T12:00:00Z",
      stale: false,
      value: {
        items: [
          {
            targetType: "node",
            targetId: "node-1",
            targetUid: "uid-node-1",
            namespace: "",
            container: "",
            executionIdentities: ["root@node"],
            observedAt: "2026-03-01T12:00:00Z",
            stale: false,
          },
        ],
        reason: "",
        empty: "无可连接目标",
      },
    },
    {
      id: "pod-targets",
      label: "Pod 容器目标",
      source: "object",
      observedAt: "2026-03-01T12:00:00Z",
      stale: false,
      value: {
        items: [
          {
            namespace: "default",
            application: "notes",
            pod: "notes-0",
            targetUid: "uid-pod-0",
            containers: ["api", "sidecar"],
            selectedContainer: "",
            observedAt: "2026-03-01T12:00:00Z",
            stale: false,
          },
        ],
        reason: "",
        empty: "无可连接目标",
      },
    },
    { id: "session-state", label: "会话状态与占用", source: "read", value: { sessions: [], rule: "" } },
    { id: "session-audit", label: "会话审计", source: "database", value: { sessions: [], rule: "" } },
  ],
  actions: [
    { id: "terminal-create", requiredRole: "Member", entry: { method: "POST", path: "/api/v1/terminal/sessions" } },
    { id: "terminal-end", requiredRole: "Member", entry: { method: "DELETE", path: "/api/v1/terminal/sessions/{sessionId}" } },
  ],
  ...overrides,
});

// reportsPage is the independent page another component ships.
const reportsPage = {
  id: "reports",
  title: "报表",
  location: "panel",
  readOnly: false,
  sources: ["object"],
  items: [{ id: "reports", label: "报表", source: "object", value: [{ name: "ink" }] }],
  actions: [],
};

// registryOf lists the pages one session may see.
function registryOf(pages) {
  return {
    items: pages.map((page) => ({
      id: page.id,
      title: page.title,
      location: page.location,
      sources: page.sources || [],
      items: [],
      actions: page.actions || [],
    })),
  };
}

// surfaces answers the reads a shell makes at start; the registry and the
// terminal read are functions so a case can disable the component while the
// shell is running.
function surfaces({ registry = () => registryOf([terminalPage(), reportsPage]), terminal = () => reply(200, terminalPage()), overrides = {} } = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "owner", role: "Owner" }),
    "GET /api/v1/pages": () => reply(200, registry()),
    "GET /api/v1/pages/terminal": () => terminal(),
    "GET /api/v1/pages/reports": () => reply(200, reportsPage),
    "GET /api/v1/apps": () => reply(200, { items: [notesApp], notReady: [] }),
    "GET /api/v1/dock": () => reply(200, { ...dockView, pinned: [], applications: [notesApp.id] }),
    "GET /api/v1/launcher": () => reply(200, { ...launcherView, applications: [notesApp.id] }),
    "GET /api/v1/desktop/windows": () => reply(200, { windows: [], workspaces: ["main"], currentWorkspace: "main", taskbar: [] }),
    "PUT /api/v1/preferences/kos-dashboard/windowLayout": () => reply(204),
    ...overrides,
  };
}

// startShell starts the shell over fakes and hands back the calls it made.
function startShell(routes) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const root = { innerHTML: "" };
  const container = fakeElement("div");
  const { EventSource } = fakeEventSource();
  const app = createApp({
    api,
    root,
    storage: memoryStorage(),
    EventSource,
    container,
    document: fakeDocument(),
    window: fakeWindow(),
    location: { pathname: "/", origin: "https://console.example.test" },
  });
  return { app, root, container, calls };
}

test("终端-v1 挂载内建控件，不渲染通用投影也不发起会话请求", async () => {
  const { app, root, container, calls } = startShell(surfaces());
  await app.start();

  assert.match(root.innerHTML, /data-terminal-step="type"/, "终端没有挂载内建控件");
  assert.match(root.innerHTML, /data-terminal-type="node"/, "节点类型不可选");
  assert.match(root.innerHTML, /data-terminal-type="pod"/, "Pod 类型不可选");
  assert.doesNotMatch(root.innerHTML, /data-page="terminal"/, "终端-v1 渲染成了通用投影");
  assert.doesNotMatch(root.innerHTML, /data-item=/, "终端-v1 渲染了通用投影条目");
  assert.doesNotMatch(root.innerHTML, /<iframe|kos-frame|data-frame=/, "页面带着宿主 frame");
  assert.equal(container.children.length, 0, "页面创建了 iframe 或窗口节点");
  assert.equal(
    calls.filter((call) => call.path.startsWith("/api/v1/terminal/")).length,
    0,
    "打开终端页面就发起了会话请求",
  );
});

test("终端-v2 合法但不支持的版本显示版本不兼容，不发请求也不显示通用投影", async () => {
  const { app, root, calls } = startShell(
    surfaces({ terminal: () => reply(200, terminalPage({ presentation: "terminal-v2" })) }),
  );
  await app.start();

  assert.match(root.innerHTML, /data-terminal-version="terminal-v2"/, "没有显示不兼容版本");
  assert.match(root.innerHTML, /版本不兼容/, "没有版本不兼容说明");
  assert.doesNotMatch(root.innerHTML, /data-terminal-step/, "不兼容版本挂载了控件");
  assert.doesNotMatch(root.innerHTML, /data-page="terminal"/, "不兼容版本渲染了通用投影");
  assert.doesNotMatch(root.innerHTML, /data-item=/, "不兼容版本渲染了通用投影条目");
  assert.equal(
    calls.filter((call) => call.path.startsWith("/api/v1/terminal/")).length,
    0,
    "不兼容版本发起了会话请求",
  );
});

test("缺少呈现标识、格式不符或 ID 不符时不启动终端，保持普通页面渲染", async () => {
  for (const overrides of [
    { presentation: undefined },
    { presentation: "terminal-v02" },
    { id: "console", presentation: "terminal-v1" },
  ]) {
    const page = { ...terminalPage(), ...overrides };
    if (overrides.presentation === undefined) delete page.presentation;
    const { app, root, calls } = startShell(surfaces({ terminal: () => reply(200, page) }));
    await app.start();

    assert.doesNotMatch(root.innerHTML, /data-terminal-step|data-terminal-version/, "普通页面启动了终端控件");
    assert.match(root.innerHTML, /data-page="(terminal|console)"/, "普通页面没有保持原渲染");
    assert.equal(
      calls.filter((call) => call.path.startsWith("/api/v1/terminal/")).length,
      0,
      "普通页面发起了会话请求",
    );
  }
});

test("无权限账号直接访问得到控制面拒绝码，不泄露目标", async () => {
  const { app, root } = startShell(
    surfaces({
      terminal: () =>
        reply(403, {
          error: { code: "permission_denied", message: "没有权限访问该终端会话", stage: "authorize" },
        }),
    }),
  );
  await app.start();

  assert.match(root.innerHTML, /data-code="permission_denied"/, "拒绝码没有保留");
  assert.ok(!root.innerHTML.includes("node-1"), "拒绝页泄露了不可见目标");
  assert.ok(!root.innerHTML.includes("uid-node-1"), "拒绝页泄露了不可见目标");
  assert.doesNotMatch(root.innerHTML, /data-terminal-step/, "拒绝页挂载了终端控件");
});

test("停用组件后入口与旧会话消失，其他页面与窗口不受影响", async () => {
  let pages = [terminalPage(), reportsPage];
  let terminalAlive = true;
  const { app, root, container } = startShell(
    surfaces({
      registry: () => registryOf(pages),
      terminal: () =>
        terminalAlive
          ? reply(200, terminalPage())
          : reply(404, { error: { code: "page_not_found", message: "页面不存在或所属组件已停用", stage: "read" } }),
      overrides: {
        "POST /api/v1/desktop/windows": () => reply(202, openSessionFor(notesApp, { window: windowOf(notesApp) })),
      },
    }),
  );

  await app.start();
  assert.match(root.innerHTML, /data-nav="terminal"/, "终端入口没有列出");
  assert.match(root.innerHTML, /data-terminal-step/, "终端没有挂载内建控件");

  await app.handleClick({ target: elementWith({ "data-open-app": "notes" }) });
  assert.equal(container.children.length, 1, "应用窗口没有打开");

  pages = [reportsPage];
  terminalAlive = false;

  // The old session's address and its page read are gone, while the other
  // component's page and the application window keep working (DASH-AC-74).
  await app.navigate("terminal");
  assert.match(root.innerHTML, /data-code="page_not_found"/, "旧会话地址仍可接入");
  assert.doesNotMatch(root.innerHTML, /data-terminal-step/, "停用后仍挂载终端控件");
  assert.equal(container.children.length, 1, "停用终端关闭了其他组件的窗口");

  await app.navigate("reports");
  assert.match(root.innerHTML, /data-page="reports"/, "其他组件的页面也消失了");

  // A reload reads the registry again: the disabled component has no entry.
  await app.start();
  assert.doesNotMatch(root.innerHTML, /data-nav="terminal"/, "停用后入口仍在");
});
