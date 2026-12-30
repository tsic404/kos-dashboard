// DASH-TC-169 from the browser side: the tray opens the notification centre,
// which lists only the events the control plane answered for this account, each
// with its source and time, and never another product's delivery record; an
// empty read says there are no visible events while a failed read keeps its
// refusal, the close entry and the appearance switch; closing returns the focus
// to the tray entry (DASH-AC-77, DASH-C-79, KOSD-C-64, NOTIFY-C-3).

import assert from "node:assert/strict";
import test from "node:test";

import { createApi } from "../../../pkg/bff/assets/shell/api.js";
import { createApp } from "../../../pkg/bff/assets/shell/app.js";
import { desktopPage, dockView, launcherView, registry } from "../../shell/fixtures.js";
import {
  fakeDocument,
  fakeElement,
  fakeEventSource,
  fakeFetch,
  fakeRoot,
  fakeWindow,
  memoryStorage,
  reply,
} from "../../shell/harness.js";

// centrePage is the desktop projection with one notifications item; the events
// are the control plane's answer for the account, already trimmed.
function centrePage(centre) {
  return {
    ...desktopPage,
    items: desktopPage.items.map((item) => (item.id === "notifications" ? { ...item, ...centre } : item)),
  };
}

// surfaces answers the reads a shell makes at start; desktop is the route the
// tray re-reads, so a case can answer it differently per read.
function surfaces(desktop, overrides = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "owner", role: "Owner" }),
    "GET /api/v1/pages": () => reply(200, registry),
    "GET /api/v1/desktop": () => reply(200, desktop),
    "POST /api/v1/desktop-entries/legacy-removal/selections:read": () => reply(200, { selections: [] }),
    "GET /api/v1/apps": () => reply(200, { items: [], notReady: [] }),
    "GET /api/v1/dock": () => reply(200, dockView),
    "GET /api/v1/launcher": () => reply(200, launcherView),
    "GET /api/v1/desktop/windows": () => reply(200, { windows: [], workspaces: ["main"], currentWorkspace: "main", taskbar: [] }),
    ...overrides,
  };
}

// startShell starts the shell over fakes and hands back the document the focus
// assertion reads.
function startShell(routes) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const document = fakeDocument();
  const root = fakeRoot(document);
  const container = fakeElement("div");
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

test("托盘只列获准的窗口内事件及其来源与时间，不出现外部投递", async () => {
  const { app, root, document } = startShell(surfaces(desktopPage));
  await app.start();

  await app.handleClick({ target: control({ "data-command": "tray", "data-tray-entry": "" }, document) });

  assert.match(root.innerHTML, /data-tray-panel/, "托盘没有打开通知中心");
  assert.match(root.innerHTML, /data-event="media\.1"[^>]*data-type="Normal"/, "缺少正常事件");
  assert.match(root.innerHTML, /data-event="media\.2"[^>]*data-type="Warning"/, "缺少告警事件");
  assert.match(root.innerHTML, /正常（Normal）/, "事件状态只能靠颜色辨认");
  assert.match(root.innerHTML, /告警（Warning）/, "事件状态只能靠颜色辨认");
  assert.match(root.innerHTML, /Application\/default\/media/, "事件没有来源");
  assert.match(root.innerHTML, /2026-03-01 1[12]:5[08]/, "事件没有时间");
  assert.ok(!root.innerHTML.includes("delivery-1"), "外部投递记录进了通知中心");
});

test("成功读取的空结果与读取失败可区分，失败仍可关闭并返回托盘", async () => {
  const empty = centrePage({
    value: { observedAt: "2026-03-01T12:00:00Z", window: "1h", readThrough: "2026-03-01T12:00:00Z", unread: 0, events: [] },
    stale: false,
  });
  const { app, root, document } = startShell(surfaces(empty));
  await app.start();

  const tray = control({ "data-command": "tray", "data-tray-entry": "" }, document);
  await app.handleClick({ target: tray });

  assert.match(root.innerHTML, /data-tray-state="empty"/, "空结果没有可读空态");
  assert.match(root.innerHTML, /没有可见的近期事件/, "空结果没有说明");
  assert.doesNotMatch(root.innerHTML, /data-code=/, "空结果被呈现为读取失败");

  await app.handleClick({ target: control({ "data-command": "tray-close" }, document) });
  assert.doesNotMatch(root.innerHTML, /data-tray-panel/, "关闭后托盘面板仍在");
  const entry = root.querySelector("[data-tray-entry]");
  assert.ok(entry, "当前渲染中没有托盘入口");
  assert.ok(document.activeElement, "关闭托盘后没有元素获得焦点");
  assert.equal(document.activeElement, entry, "关闭后焦点没有回到当前渲染的托盘入口");
});

test("事件读取失败显示控制面拒绝而不是空面板，外观入口仍可用", async () => {
  let desktopRead = () => reply(200, desktopPage);
  const routes = {
    ...surfaces(desktopPage),
    "GET /api/v1/desktop": () => desktopRead(),
  };
  const { app, root, document } = startShell(routes);
  await app.start();

  // The tray's own read fails while the page read that started the shell
  // succeeded, so the panel must show the refusal, not an empty list.
  desktopRead = () =>
    reply(503, { error: { code: "service_unavailable", message: "事件读取失败", stage: "read" } });
  await app.handleClick({ target: control({ "data-command": "tray", "data-tray-entry": "" }, document) });

  assert.match(root.innerHTML, /data-code="service_unavailable"/, "读取失败没有给出控制面代码");
  assert.match(root.innerHTML, /事件读取失败/, "读取失败没有给出原因");
  assert.match(root.innerHTML, /data-command="tray-close"/, "读取失败后不能关闭");
  assert.match(root.innerHTML, /data-command="theme"/, "读取失败后不能切换外观");
});

test("读取未完成时关闭托盘__焦点留在入口", async () => {
  const { app, root, document } = startShell(surfaces(desktopPage));
  await app.start();

  const opening = app.handleClick({ target: control({ "data-command": "tray", "data-tray-entry": "" }, document) });
  assert.match(root.innerHTML, /data-tray-state="reading"/, "托盘没有进入读取中");

  await app.handleClick({ target: control({ "data-command": "tray-close" }, document) });
  const entry = root.querySelector("[data-tray-entry]");
  assert.ok(entry, "当前渲染中没有托盘入口");
  assert.equal(document.activeElement, entry, "关闭托盘后焦点没有回到入口");

  // The in-flight read must not re-render the closed panel over the entry it
  // just focused.
  await opening;
  assert.equal(root.querySelector("[data-tray-entry]"), entry, "读取完成后托盘又被渲染");
  assert.equal(document.activeElement, entry, "读取完成后的渲染移走了焦点");
});
