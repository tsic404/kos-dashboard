// DASH-TC-170 from the browser side: a narrow browser presents one window
// while both stay mounted with their page state; the taskbar still switches
// between them and the focus stays readable; minimizing the front window moves
// the focus to the one still visible; widening restores the arrangement the
// account chose, and no step of the degradation writes the layout preference
// (DASH-AC-78, DASH-C-27, DASH-C-74, DASH-C-80).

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
  fakeWindow,
  memoryStorage,
  reply,
} from "../../shell/harness.js";

// sessionWith renders one window-session answer; the taskbar is the front's own
// answer for the current workspace.
function sessionWith(windows, focused, address = "") {
  const marked = windows.map((window) => ({ ...window, isFocused: window.id === focused }));
  return {
    windows: marked,
    workspaces: ["main"],
    currentWorkspace: "main",
    taskbar: marked,
    address,
    appInstances: Object.fromEntries(marked.map((window) => [window.id, `instance-${window.instance}`])),
  };
}

// openAnswer renders one open answer for an application.
function openAnswer(app, window, windows, focused, address = "") {
  const answer = openSessionFor(app, { window });
  return { ...answer, ...sessionWith(windows, focused, address), window, instance: answer.instance };
}

// surfaces answers the reads the shell makes before it can open a window.
function surfaces(overrides = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, { username: "owner", role: "Owner" }),
    "GET /api/v1/pages": () => reply(200, registry),
    "GET /api/v1/desktop": () => reply(200, desktopPage),
    "POST /api/v1/desktop-entries/legacy-removal/selections:read": () => reply(200, { selections: [] }),
    "GET /api/v1/apps": () => reply(200, { items: [filesApp, notesApp], notReady: [] }),
    "GET /api/v1/dock": () => reply(200, { ...dockView, pinned: [], applications: ["files", "notes"] }),
    "GET /api/v1/launcher": () => reply(200, { ...launcherView, applications: ["files", "notes"] }),
    "GET /api/v1/desktop/windows": () => reply(200, sessionWith([], "")),
    "PUT /api/v1/preferences/kos-dashboard/windowLayout": () => reply(204),
    ...overrides,
  };
}

// startShell starts the shell over fakes at one browser viewport.
function startShell(routes, { width = 600, height = 900 } = {}) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const root = { innerHTML: "" };
  const container = fakeElement("div");
  const window = fakeWindow({ innerWidth: width, innerHeight: height });
  const { EventSource } = fakeEventSource();
  const app = createApp({
    api,
    root,
    storage: memoryStorage(),
    EventSource,
    container,
    document: fakeDocument(),
    window,
    location: { pathname: "/", origin: "https://console.example.test" },
  });
  return { app, root, container, window, calls };
}

function click(attributes) {
  return { target: elementWith(attributes) };
}

function nodeOf(container, id) {
  return container.children.find((node) => node.getAttribute("data-window") === id) || null;
}

// layoutWrites counts the layout preferences the shell stored.
function layoutWrites(calls) {
  return calls.filter((call) => call.method === "PUT" && call.path === "/api/v1/preferences/kos-dashboard/windowLayout");
}

test("窄屏只有一个前台窗口，其余保持挂载且不写布局", async () => {
  const files = windowOf(filesApp, { id: "w-files", instance: 1, address: "/files/one" });
  const notes = windowOf(notesApp, { id: "w-notes", instance: 1, address: "/notes/two" });
  files.isUnsaved = true;
  const answers = [
    openAnswer(filesApp, files, [files], "w-files", "/files/one"),
    openAnswer(notesApp, notes, [files, notes], "w-notes", "/notes/two"),
  ];
  const { app, root, container, window, calls } = startShell(
    surfaces({
      "POST /api/v1/desktop/windows": () => reply(202, answers.shift()),
    }),
  );

  await app.start();
  await app.handleClick(click({ "data-open-app": "files" }));
  await app.handleClick(click({ "data-open-app": "notes" }));

  assert.match(root.innerHTML, /data-narrow="true"/, "窄屏没有进入单前台呈现");
  assert.equal(container.children.length, 2, "窄屏卸载了一个窗口");
  assert.equal(nodeOf(container, "w-files").getAttribute("data-hidden"), "true", "后台窗口仍可见");
  assert.equal(nodeOf(container, "w-notes").getAttribute("data-hidden"), "false", "前台窗口没有被呈现");
  assert.equal(nodeOf(container, "w-notes").getAttribute("data-focused"), "true", "前台标识不明");
  assert.match(root.innerHTML, /data-taskbar-window="w-files"/, "窄屏任务栏丢失了另一个窗口");
  assert.match(root.innerHTML, /data-taskbar-window="w-notes"/, "窄屏任务栏丢失了前台窗口");

  // The session keeps the address and the unsaved form state of both windows.
  assert.equal(app.state.windowSession.windows[0].address, "/files/one");
  assert.equal(app.state.windowSession.windows[0].isUnsaved, true);

  const before = layoutWrites(calls).length;
  window.resize(500);
  window.resize(1400);

  assert.match(root.innerHTML, /data-narrow="false"/, "恢复宽度后仍是窄屏呈现");
  assert.equal(nodeOf(container, "w-files").getAttribute("data-hidden"), "false", "恢复宽度后窗口没有回来");
  assert.equal(layoutWrites(calls).length, before, "窗口降级或恢复写了布局偏好");
});

test("任务栏切回窗口保留地址，最小化前台后焦点落到可见窗口", async () => {
  const files = windowOf(filesApp, { id: "w-files", instance: 1, address: "/files/one" });
  const notes = windowOf(notesApp, { id: "w-notes", instance: 1, address: "/notes/two" });
  const focusedFiles = { ...files, isFocused: true };
  const focusedNotes = { ...notes, isFocused: true };
  const minimized = { ...files, state: "minimized", isFocused: false };
  const answers = [
    openAnswer(filesApp, files, [files], "w-files", "/files/one"),
    openAnswer(notesApp, notes, [files, notes], "w-notes", "/notes/two"),
  ];
  const { app, root, container } = startShell(
    surfaces({
      "POST /api/v1/desktop/windows": () => reply(202, answers.shift()),
      "POST /api/v1/desktop/windows/w-files/focus": () =>
        reply(200, sessionWith([focusedFiles, notes], "w-files", "/files/one")),
      "PUT /api/v1/desktop/windows/w-files/state": () =>
        reply(200, sessionWith([minimized, focusedNotes], "w-notes", "/notes/two")),
    }),
  );

  await app.start();
  await app.handleClick(click({ "data-open-app": "files" }));
  await app.handleClick(click({ "data-open-app": "notes" }));

  await app.handleClick(click({ "data-command": "window-focus", "data-window": "w-files" }));
  assert.equal(nodeOf(container, "w-files").getAttribute("data-hidden"), "false", "切回的窗口没有呈现");
  assert.equal(nodeOf(container, "w-notes").getAttribute("data-hidden"), "true", "切回后旧前台仍呈现");
  assert.match(root.innerHTML, /data-taskbar-window="w-files"[^>]*data-focused="true"/, "前台标识没有随切换变化");

  await app.handleClick(click({ "data-command": "window-minimize", "data-window": "w-files" }));

  assert.equal(nodeOf(container, "w-files").getAttribute("data-state"), "minimized");
  assert.equal(nodeOf(container, "w-notes").getAttribute("data-hidden"), "false", "焦点没有落到可见窗口");
  assert.match(root.innerHTML, /data-taskbar-window="w-notes"[^>]*data-focused="true"/, "可见窗口没有成为前台");
});
