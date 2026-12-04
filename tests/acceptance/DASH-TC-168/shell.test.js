// DASH-TC-168 from the browser side: the start menu and the search list only
// the applications the account may launch; a second selection of a single
// instance focuses the one window instead of adding another; an application the
// account may not launch is absent from both lists; no match is readable; and
// closing a panel the user did not launch from returns the focus to the
// control that opened it (DASH-AC-76, DASH-C-78).

import assert from "node:assert/strict";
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
  fakeRoot,
  fakeWindow,
  memoryStorage,
  reply,
} from "../../shell/harness.js";

// surfaces answers the reads a shell makes before an application can open. The
// application answer omits notes: the account may not start it, and the shell
// is never handed it in the first place (DASH-C-78).
function surfaces(overrides = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "member", role: "Member" }),
    "GET /api/v1/pages": () => reply(200, registry),
    "GET /api/v1/desktop": () => reply(200, desktopPage),
    "GET /api/v1/apps": () => reply(200, { items: [filesApp], notReady: [] }),
    "GET /api/v1/dock": () => reply(200, { ...dockView, pinned: [], applications: [filesApp.id] }),
    "GET /api/v1/launcher": () => reply(200, { ...launcherView, applications: [filesApp.id] }),
    "GET /api/v1/desktop/windows": () => reply(200, sessionWith([])),
    "PUT /api/v1/preferences/kos-dashboard/windowLayout": () => reply(204),
    ...overrides,
  };
}

// sessionWith renders one window-session answer; the taskbar is the front's own
// answer for the current workspace.
function sessionWith(windows, focused = "") {
  const marked = windows.map((window) => ({ ...window, isFocused: window.id === focused }));
  return {
    windows: marked,
    workspaces: ["main"],
    currentWorkspace: "main",
    taskbar: marked,
    address: "",
    appInstances: Object.fromEntries(marked.map((window) => [window.id, `instance-${window.instance}`])),
  };
}

// openAnswer renders one open answer for the single-instance application: the
// session, the instance the layer mounts and the signed frame address.
function openAnswer(window, windows, focused, isNew = true) {
  const answer = openSessionFor(filesApp, { window });
  return { ...answer, ...sessionWith(windows, focused), isNew, window, instance: answer.instance };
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
  return { app, root, container, document, calls };
}

// control renders one clickable element carrying the attributes a case clicks.
function control(attributes, document) {
  const element = fakeElement("button");
  element.ownerDocument = document;
  for (const [name, value] of Object.entries(attributes)) element.setAttribute(name, value);
  return element;
}

const files = windowOf(filesApp, { id: "w-files", instance: 1 });

test("搜索完整显示名打开唯一实例，再次选择只置前", async () => {
  const answers = [openAnswer(files, [files], "w-files"), openAnswer(files, [files], "w-files", false)];
  const { app, root, container, document } = startShell(
    surfaces({
      "POST /api/v1/desktop/windows": () => reply(202, answers.shift()),
    }),
  );

  await app.start();
  await app.handleClick({ target: control({ "data-action": "search", "data-search-entry": "" }, document) });
  app.searchLauncher("文件");
  await app.handleClick({ target: elementWith({ "data-open-app": "files" }) });

  assert.equal(container.children.length, 1, "获准应用没有打开一个窗口");
  assert.match(root.innerHTML, /data-taskbar-window="w-files" data-app="files"\s+data-state="normal" data-focused="true"/);

  await app.handleClick({ target: elementWith({ "data-open-app": "files" }) });

  assert.equal(container.children.length, 1, "第二次选择又开了一个实例");
  assert.equal(container.children[0].getAttribute("data-focused"), "true", "已有实例没有置前");
});

test("无权应用不出现在开始与搜索结果，无匹配可读", async () => {
  const { app, root } = startShell(surfaces());
  await app.start();

  await app.handleClick({ target: elementWith({ "data-action": "search" }) });
  app.searchLauncher("笔记");

  assert.match(root.innerHTML, /未找到匹配结果/, "无匹配没有可读说明");
  assert.ok(!root.innerHTML.includes(`data-launcher-app="${notesApp.id}"`), "无权应用出现在搜索结果");
});

test("关闭未启动应用的面板后焦点回到打开面板的入口", async () => {
  const { app, root, document } = startShell(surfaces());
  await app.start();

  const search = control({ "data-action": "search", "data-search-entry": "" }, document);
  await app.handleClick({ target: search });
  assert.match(root.innerHTML, /data-launcher-search/, "搜索面板没有打开");

  await app.handleClick({ target: elementWith({ "data-action": "launcher-close" }) });

  assert.match(root.innerHTML, /data-open="false" hidden/, "关闭后启动器仍展开");
  const entry = root.querySelector("[data-search-entry]");
  assert.ok(entry, "当前渲染中没有搜索入口");
  assert.ok(document.activeElement, "关闭面板后没有元素获得焦点");
  assert.equal(document.activeElement, entry, "关闭面板后焦点没有回到当前渲染的入口");
});

test("托盘全局搜索__关闭启动器后焦点回到托盘入口", async () => {
  const { app, root, document } = startShell(surfaces());
  await app.start();

  await app.handleClick({ target: control({ "data-command": "tray", "data-tray-entry": "" }, document) });
  assert.match(root.innerHTML, /data-search-entry="tray"/, "托盘没有可聚焦的全局搜索入口");

  await app.handleClick({ target: control({ "data-action": "search", "data-search-entry": "tray" }, document) });
  assert.match(root.innerHTML, /data-launcher-search/, "托盘搜索没有打开启动器");

  await app.handleClick({ target: elementWith({ "data-action": "launcher-close" }) });
  assert.match(root.innerHTML, /data-open="false" hidden/, "关闭后启动器仍展开");

  const entry = root.querySelector('[data-search-entry="tray"]');
  assert.ok(entry, "当前渲染中没有托盘搜索入口");
  assert.ok(document.activeElement, "关闭启动器后没有元素获得焦点");
  assert.equal(document.activeElement, entry, "关闭启动器后焦点没有回到托盘搜索入口");
});

test("入口子元素__关闭面板后焦点回到入口", async () => {
  const { app, root, document } = startShell(surfaces());
  await app.start();

  const entries = [
    { action: "search", marker: "data-search-entry", value: "" },
    { action: "launcher", marker: "data-launcher-entry", value: "start" },
  ];
  for (const entry of entries) {
    // A real pointer lands on the icon or span inside the button, never on the
    // button itself. The entry marker lives on the button, one level up.
    const button = fakeElement("button");
    button.ownerDocument = document;
    button.setAttribute("data-action", entry.action);
    button.setAttribute(entry.marker, entry.value);
    const glyph = fakeElement("span");
    glyph.ownerDocument = document;
    button.appendChild(glyph);

    await app.handleClick({ target: glyph });
    assert.match(root.innerHTML, /data-launcher-search/, "入口子元素没有打开启动器");

    await app.handleClick({ target: elementWith({ "data-action": "launcher-close" }) });
    assert.match(root.innerHTML, /data-open="false" hidden/, "关闭后启动器仍展开");

    const selector = entry.value ? `[${entry.marker}="${entry.value}"]` : `[${entry.marker}]`;
    const current = root.querySelector(selector);
    assert.ok(current, "当前渲染中没有入口");
    assert.ok(document.activeElement, "关闭面板后没有元素获得焦点");
    assert.equal(document.activeElement, current, "点击入口子元素后焦点没有回到入口");

    // A late render (a read, a stream tick) must keep the entry focused.
    app.searchLauncher("");
    const afterRender = root.querySelector(selector);
    assert.equal(document.activeElement, afterRender, "无关渲染移走了入口焦点");
  }
});
