// The keyboard closes the shell's overlays: the browser entry maps Escape to
// closeOverlays, which must close the tray panel and give the focus back to
// the tray entry instead of leaving it on the removed panel or on BODY
// (DASH-C-79, DASH-C-80).

import assert from "node:assert/strict";
import test from "node:test";

import { createApi } from "../../pkg/bff/assets/shell/api.js";
import { createApp } from "../../pkg/bff/assets/shell/app.js";
import { desktopPage, dockView, launcherView, registry } from "./fixtures.js";
import {
  fakeDocument,
  fakeElement,
  fakeEventSource,
  fakeFetch,
  fakeRoot,
  fakeWindow,
  memoryStorage,
  reply,
} from "./harness.js";

// surfaces answers the reads a shell makes at start; the tray re-reads the
// desktop projection, so it is the route a case can answer differently.
function surfaces(overrides = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "owner", role: "Owner" }),
    "GET /api/v1/pages": () => reply(200, registry),
    "GET /api/v1/desktop": () => reply(200, desktopPage),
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

test("按 Esc 关闭托盘__面板关闭且焦点回到托盘入口", async () => {
  const { app, root, document } = startShell(surfaces());
  await app.start();

  await app.handleClick({ target: control({ "data-command": "tray", "data-tray-entry": "" }, document) });
  assert.match(root.innerHTML, /data-tray-panel/, "托盘没有打开通知中心");

  app.closeOverlays();

  assert.doesNotMatch(root.innerHTML, /data-tray-panel/, "按 Esc 后托盘面板仍打开");
  assert.match(root.innerHTML, /data-tray-entry[^>]*aria-expanded="false"/, "托盘入口仍标为展开");
  const entry = root.querySelector("[data-tray-entry]");
  assert.ok(entry, "关闭后当前渲染中没有托盘入口");
  assert.equal(document.activeElement, entry, "按 Esc 关闭后焦点没有回到托盘入口");
});

test("按 Esc 关闭托盘__焦点从面板内的控件回到托盘入口", async () => {
  const { app, root, document } = startShell(surfaces());
  await app.start();

  await app.handleClick({ target: control({ "data-command": "tray", "data-tray-entry": "" }, document) });
  assert.match(root.innerHTML, /data-tray-panel/, "托盘没有打开通知中心");

  // The browser keeps the panel's last focused control as activeElement; the
  // render that closes the panel removes that node, so a focus left behind
  // would fall to BODY.
  const panelControl = control({ "data-command": "tray-close" }, document);
  panelControl.focus();
  assert.equal(document.activeElement, panelControl, "面板控件没有获得焦点");

  app.closeOverlays();

  const entry = root.querySelector("[data-tray-entry]");
  assert.ok(entry, "关闭后当前渲染中没有托盘入口");
  assert.equal(document.activeElement, entry, "焦点没有从面板控件回到托盘入口");
  assert.notEqual(document.activeElement, panelControl, "焦点留在被替换的面板控件上");
});
