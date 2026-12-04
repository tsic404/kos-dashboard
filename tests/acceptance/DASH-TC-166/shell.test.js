// DASH-TC-166 from the browser side: the terminal is a native page the shell
// renders in the page area, never an iframe and never a frame host; the target,
// the session identity and the state are readable and each item carries the
// source type DASH-C-52 assigns it; an account without the page's role sees the
// control plane's refusal unchanged; disabling the component withdraws the
// entry and the old session's address while another page and an open window
// keep working (DASH-AC-74, DASH-C-22, DASH-C-52, KOSD-C-53).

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

// terminalPage is the console extension's native page: the target is an object
// source, the session state and the stream are read sources, and the audit
// trail is a database source (DASH-C-52).
const terminalPage = {
  id: "terminal",
  title: "终端",
  location: "native",
  requiredRole: "Member",
  readOnly: false,
  sources: ["object", "read", "database"],
  observedAt: "2026-03-01T12:00:00Z",
  stale: false,
  items: [
    {
      id: "targets",
      label: "目标",
      source: "object",
      observedAt: "2026-03-01T12:00:00Z",
      stale: false,
      value: [{ name: "node-1", namespace: "default", kind: "Node" }],
    },
    {
      id: "session",
      label: "会话",
      source: "read",
      observedAt: "2026-03-01T12:00:00Z",
      stale: false,
      value: { target: "node-1", identity: "root", status: "connected" },
    },
    {
      id: "audit",
      label: "审计",
      source: "database",
      observedAt: "2026-03-01T11:59:00Z",
      stale: false,
      value: [{ name: "audit-1", action: "shell.open", target: "node-1" }],
    },
  ],
  actions: [
    {
      id: "connect",
      requiredRole: "Member",
      entry: { method: "POST", path: "/api/v1/resources/TerminalSession?namespace={namespace}" },
    },
  ],
};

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
function surfaces({ registry = () => registryOf([terminalPage, reportsPage]), terminal = () => reply(200, terminalPage), overrides = {} } = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "owner", role: "Member" }),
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

// startShell starts the shell over fakes and hands back the event source so a
// case can deliver one stream frame.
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

test("终端是原生页：可辨认目标、身份与状态，逐项带来源，不创建 iframe", async () => {
  const { app, root, container } = startShell(surfaces());
  await app.start();

  assert.match(root.innerHTML, /data-page="terminal"/, "终端没有按原生页渲染");
  assert.match(root.innerHTML, /data-item="targets" data-source="object"/, "目标没有标对象源");
  assert.match(root.innerHTML, /data-item="session" data-source="read"/, "状态没有标读取源");
  assert.match(root.innerHTML, /data-item="audit" data-source="database"/, "审计没有标数据库源");
  assert.match(root.innerHTML, /对象源/, "对象源没有可读名称");
  assert.match(root.innerHTML, /读取源/, "读取源没有可读名称");
  assert.match(root.innerHTML, /数据库源/, "数据库源没有可读名称");
  assert.match(root.innerHTML, /node-1/, "目标不可辨认");
  assert.match(root.innerHTML, /identity/, "身份不可辨认");
  assert.match(root.innerHTML, /root/, "身份值不可辨认");
  assert.match(root.innerHTML, /connected/, "状态不可辨认");
  assert.equal(container.children.length, 0, "页面创建了 iframe 或窗口节点");
  assert.doesNotMatch(root.innerHTML, /<iframe|kos-frame|data-frame=/, "页面带着宿主 frame");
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
  assert.ok(!root.innerHTML.includes("secret-node"), "拒绝页泄露了不可见目标");
});

test("停用组件后入口与旧会话消失，其他页面与窗口不受影响", async () => {
  let pages = [terminalPage, reportsPage];
  let terminalAlive = true;
  const { app, root, container } = startShell(
    surfaces({
      registry: () => registryOf(pages),
      terminal: () =>
        terminalAlive
          ? reply(200, terminalPage)
          : reply(404, { error: { code: "page_not_found", message: "页面不存在或所属组件已停用", stage: "read" } }),
      overrides: {
        "POST /api/v1/desktop/windows": () => reply(202, openSessionFor(notesApp, { window: windowOf(notesApp) })),
      },
    }),
  );

  await app.start();
  assert.match(root.innerHTML, /data-nav="terminal"/, "终端入口没有列出");

  await app.handleClick({ target: elementWith({ "data-open-app": "notes" }) });
  assert.equal(container.children.length, 1, "应用窗口没有打开");


  pages = [reportsPage];
  terminalAlive = false;

  // The old session's address and its page read are gone, while the other
  // component's page and the application window keep working (DASH-AC-74).
  await app.navigate("terminal");
  assert.match(root.innerHTML, /data-code="page_not_found"/, "旧会话地址仍可接入");
  assert.equal(container.children.length, 1, "停用终端关闭了其他组件的窗口");

  await app.navigate("reports");
  assert.match(root.innerHTML, /data-page="reports"/, "其他组件的页面也消失了");

  // A reload reads the registry again: the disabled component has no entry.
  await app.start();
  assert.doesNotMatch(root.innerHTML, /data-nav="terminal"/, "停用后入口仍在");
});
