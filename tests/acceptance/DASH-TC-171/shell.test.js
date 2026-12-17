// DASH-TC-171 from the browser side: every state carries a word, not only a
// colour; a stale item keeps its last value and the moment it was observed; an
// unknown item names why it cannot be decided; a refusal shows the control
// plane's code without the invisible object; a read that fails on one section
// leaves the other sections readable; switching the appearance changes the
// desktop and leaves the session account and the cluster objects alone
// (DASH-AC-79, DASH-C-81, DASH-C-79).

import assert from "node:assert/strict";
import test from "node:test";

import { createApi } from "../../../pkg/bff/assets/shell/api.js";
import { createApp } from "../../../pkg/bff/assets/shell/app.js";
import { desktopPage, dockView, launcherView, notesApp, registry } from "../../shell/fixtures.js";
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

// staleCentre is the notification centre of a read that stopped: the last
// events stay, the item is marked stale and carries the observation time.
const staleCentre = {
  observedAt: "2026-03-01T11:40:00Z",
  window: "1h",
  readThrough: "2026-03-01T11:35:00Z",
  unread: 1,
  events: [
    {
      name: "media.1",
      namespace: "default",
      type: "Normal",
      reason: "Created",
      message: "应用已创建",
      count: 1,
      lastSeen: "2026-03-01T11:35:00Z",
      read: true,
      involvedObject: { kind: "Application", namespace: "default", name: "media" },
    },
    {
      name: "media.2",
      namespace: "default",
      type: "Warning",
      reason: "Failed",
      message: "应用重试中",
      count: 2,
      lastSeen: "2026-03-01T11:39:00Z",
      read: false,
      involvedObject: { kind: "Application", namespace: "default", name: "media" },
    },
  ],
};

// statusPage is the desktop projection with one readable, one stale, one
// unknown and one empty section.
function statusPage() {
  return {
    ...desktopPage,
    id: "reports",
    title: "报表",
    location: "panel",
    items: [
      ...desktopPage.items.filter((item) => item.id !== "notifications"),
      {
        id: "notifications",
        label: "通知中心",
        source: "object",
        observedAt: "2026-03-01T11:40:00Z",
        stale: true,
        reason: "事件流已断开",
        value: { ...staleCentre, observedAt: "2026-03-01T11:40:00Z" },
      },
      {
        id: "probes",
        label: "探测",
        source: "probe",
        observedAt: "2026-03-01T11:40:00Z",
        stale: false,
        reason: "没有可用的探测结果",
        value: null,
      },
      {
        id: "empty",
        label: "空区段",
        source: "object",
        observedAt: "2026-03-01T11:40:00Z",
        stale: false,
        value: [],
      },
    ],
  };
}

// statusRegistry lists the status page the shell opens for these checks.
const statusRegistry = {
  items: [
    ...registry.items,
    { id: "reports", title: "报表", location: "panel", sources: desktopPage.sources, items: [], actions: [] },
  ],
};

// surfaces answers the reads a shell makes at start.
function surfaces(desktop, overrides = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "owner", role: "Owner" }),
    "GET /api/v1/pages": () => reply(200, statusRegistry),
    "GET /api/v1/desktop": () => reply(200, desktop),
    "POST /api/v1/desktop-entries/legacy-removal/selections:read": () => reply(200, { selections: [] }),
    "GET /api/v1/pages/reports": () => reply(200, statusPage()),
    "GET /api/v1/apps": () => reply(200, { items: [notesApp], notReady: [] }),
    "GET /api/v1/dock": () => reply(200, { ...dockView, pinned: [], applications: [notesApp.id] }),
    "GET /api/v1/launcher": () => reply(200, { ...launcherView, applications: [notesApp.id] }),
    "GET /api/v1/desktop/windows": () => reply(200, { windows: [], workspaces: ["main"], currentWorkspace: "main", taskbar: [] }),
    ...overrides,
  };
}

// startShell starts the shell over fakes and hands back the document the focus
// assertion reads.
function startShell(routes) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const root = { innerHTML: "" };
  const container = fakeElement("div");
  const document = fakeDocument();
  const { EventSource } = fakeEventSource();
  const app = createApp({
    api,
    root,
    storage: memoryStorage(),
    EventSource,
    container,
    document,
    window: fakeWindow(),
    location: { pathname: "/", origin: "https://console.example.test" },
  });
  return { app, root, document, calls };
}

// control renders one clickable element carrying the attributes a case clicks.
function control(attributes, document) {
  const element = fakeElement("button");
  element.ownerDocument = document;
  for (const [name, value] of Object.entries(attributes)) element.setAttribute(name, value);
  return element;
}

test("各状态有文字，陈旧带最近值与观测时间，未知带原因，空数据可读", async () => {
  const { app, root } = startShell(surfaces(statusPage()));
  await app.start();
  await app.navigate("reports");

  assert.match(root.innerHTML, /正常（Normal）/, "正常状态只靠颜色表达");
  assert.match(root.innerHTML, /告警（Warning）/, "告警状态只靠颜色表达");
  assert.match(root.innerHTML, /data-stale="true"/, "陈旧没有标记");
  assert.match(root.innerHTML, /数据已陈旧/, "陈旧没有可读文字");
  assert.match(root.innerHTML, /观测于 2026-03-01 11:40/, "陈旧没有保留观测时间");
  assert.match(root.innerHTML, /Application\/default\/media/, "陈旧没有保留最近值");
  assert.match(root.innerHTML, /data-unknown="true"/, "未知没有标记");
  assert.match(root.innerHTML, /未知：没有可用的探测结果/, "未知没有给出原因");
  assert.match(root.innerHTML, /暂无数据/, "空数据没有可读空态");
  assert.match(root.innerHTML, /data-item="entries"/, "一个区段的状态挤掉了可读区段");
});

test("局部读取失败保留其他可读区段，拒绝显示控制面代码而不泄露目标", async () => {
  const { app, root } = startShell(surfaces(statusPage()));
  await app.start();
  await app.navigate("reports");

  // The stale notification centre is the section whose read stopped; the
  // entries and the other sections stay readable next to it.
  assert.match(root.innerHTML, /事件流已断开/, "局部失败没有给出原因");
  assert.match(root.innerHTML, /data-item="entries"/, "局部失败丢掉了其他区段");
  assert.match(root.innerHTML, /媒体/, "局部失败丢掉了可读条目");

  const refused = startShell(
    surfaces(statusPage(), {
      "GET /api/v1/pages/reports": () =>
        reply(403, { error: { code: "permission_denied", message: "没有权限读取该页面", stage: "authorize" } }),
    }),
  );
  await refused.app.start();
  await refused.app.navigate("reports");

  assert.match(refused.root.innerHTML, /data-code="permission_denied"/, "拒绝码没有显示");
  assert.match(refused.root.innerHTML, /authorize/, "拒绝阶段没有显示");
  assert.ok(!refused.root.innerHTML.includes("secret-node"), "拒绝页泄露了不可见目标");
});

test("切换主题只改桌面外观，不改会话账号与集群对象", async () => {
  const { app, root, document, calls } = startShell(surfaces(statusPage()));
  await app.start();

  const before = calls.length;
  await app.handleClick({ target: control({ "data-command": "tray" }, document) });
  assert.match(root.innerHTML, /data-current-theme="light"/, "当前外观不可读");

  await app.handleClick({ target: control({ "data-command": "theme", "data-theme": "dark" }, document) });

  assert.match(root.innerHTML, /data-theme="dark"/, "桌面没有切换外观");
  assert.match(root.innerHTML, /data-current-theme="dark"/, "当前选择不可读");
  assert.match(root.innerHTML, /data-username="owner"/, "切换外观改变了会话账号");
  assert.match(root.innerHTML, /data-role="Owner"/, "切换外观改变了会话角色");
  assert.ok(
    calls.slice(before).every((call) => call.method === "GET"),
    "切换外观发出了写请求",
  );

  await app.handleClick({ target: elementWith({ "data-command": "theme", "data-theme": "light" }) });
  assert.match(root.innerHTML, /data-theme="light"/, "没有切回浅色");
});

test("读取未完成时给出读取中状态，与空态和失败态可区分", async () => {
  let releaseRead = null;
  let reads = 0;
  const routes = {
    ...surfaces(statusPage()),
    "GET /api/v1/desktop": () => {
      reads += 1;
      if (reads === 1) return reply(200, statusPage());
      return new Promise((resolve) => {
        releaseRead = () => resolve(reply(200, statusPage()));
      });
    },
  };
  const { app, root, document } = startShell(routes);
  await app.start();

  const opening = app.handleClick({ target: control({ "data-command": "tray", "data-tray-entry": "" }, document) });

  assert.match(root.innerHTML, /data-tray-state="reading"/, "读取未完成时没有读取中标记");
  assert.match(root.innerHTML, /正在读取近期事件/, "读取未完成时没有可读文案");
  assert.doesNotMatch(root.innerHTML, /data-tray-state="empty"/, "读取中被呈现为空态");
  assert.doesNotMatch(root.innerHTML, /data-code=/, "读取中被呈现为失败态");

  releaseRead();
  await opening;

  assert.doesNotMatch(root.innerHTML, /data-tray-state="reading"/, "读取完成后仍停在读取中");
  assert.match(root.innerHTML, /data-tray-state="events"/, "读取完成后没有呈现事件");
});
