import assert from "node:assert/strict";
import test from "node:test";

import { createApi } from "../../pkg/bff/assets/shell/api.js";
import { changesPath, createApp } from "../../pkg/bff/assets/shell/app.js";
import {
  appCenterPage,
  catalogueEntry,
  desktopPage,
  installedActions,
  installedPage,
  instanceRow,
  objectRef,
  registry,
  rollbackPreview,
  uninstallChanges,
  uninstallPreview,
} from "./fixtures.js";

const ownerSession = { username: "owner", role: "Owner", mustChangePassword: false };

const appstorePage = {
  id: "appstore",
  title: "应用中心",
  location: "panel",
  readOnly: true,
  readOnlyReason: "目录来源只读",
  stale: false,
  items: [{ id: "catalogue", label: "可安装", source: "object", stale: false, value: [{ name: "media", version: "1.0.0" }] }],
};

// reportsPage is the native page the generic page tests open. It carries the
// desktop projection's items and actions, which the desktop itself no longer
// shows as cards (DASH-C-77).
const reportsPage = { ...desktopPage, id: "reports", title: "报表", location: "panel" };
const registryWithReports = {
  items: [
    ...registry.items,
    { id: "reports", title: "报表", location: "panel", sources: desktopPage.sources, items: [], actions: desktopPage.actions },
  ],
};

// reply builds the one response shape the client reads.
function reply(status, body) {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: async () => (body === undefined ? "" : JSON.stringify(body)),
  };
}

// fakeFetch answers by "METHOD PATH" and records what the shell sent.
function fakeFetch(routes) {
  const calls = [];
  const fetch = async (path, init = {}) => {
    const method = init.method || "GET";
    calls.push({ method, path, headers: init.headers || {}, body: init.body });
    const handler = routes[`${method} ${path}`];
    if (!handler) return reply(404, { error: { code: "not_found", message: "missing", stage: "read" } });
    return handler();
  };
  return { fetch, calls };
}

function memoryStorage(initial = {}) {
  const values = new Map(Object.entries(initial));
  return {
    getItem: (key) => (values.has(key) ? values.get(key) : null),
    setItem: (key, value) => values.set(key, String(value)),
  };
}

// fakeEventSource records the subscription so a case can push one frame.
function fakeEventSource() {
  const sources = [];
  class FakeEventSource {
    constructor(url) {
      this.url = url;
      this.handlers = new Map();
      this.isClosed = false;
      sources.push(this);
    }

    addEventListener(name, handler) {
      this.handlers.set(name, handler);
    }

    close() {
      this.isClosed = true;
    }

    emit(name, payload) {
      const handler = this.handlers.get(name);
      if (handler) handler({ data: JSON.stringify(payload) });
    }
  }
  return { EventSource: FakeEventSource, sources };
}

// elementWith answers closest() for the attributes one click target carries.
function elementWith(attributes) {
  return {
    closest(selector) {
      const attribute = selector.slice(1, -1);
      if (!(attribute in attributes)) return null;
      return { getAttribute: (name) => (name in attributes ? attributes[name] : null) };
    },
  };
}

// waitForHtml waits for one rendered document to satisfy a predicate; the
// shell renders after its reads settle, so the wait is what makes the
// assertion independent of scheduling.
async function waitForHtml(root, predicate, label) {
  const deadline = Date.now() + 2000;
  while (Date.now() < deadline) {
    if (predicate(root.innerHTML)) return;
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  assert.fail(`timed out waiting for ${label}`);
}

function startShell({ routes, storage = memoryStorage(), preflightPollMs = 2000, installPollMs = 2000 }) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const root = { innerHTML: "" };
  const { EventSource, sources } = fakeEventSource();
  const app = createApp({ api, root, storage, EventSource, preflightPollMs, installPollMs });
  return { app, root, calls, sources };
}

function routesFor({ pages = registryWithReports, session = () => reply(200, ownerSession), page = () => desktopPage } = {}) {
  return {
    "GET /api/v1/auth/session": session,
    "GET /api/v1/pages": () => reply(200, pages),
    "GET /api/v1/desktop": () => reply(200, page()),
    "POST /api/v1/desktop-entries/legacy-removal/selections:read": () => reply(200, { selections: [] }),
    "GET /api/v1/pages/appstore": () => reply(200, appstorePage),
    "GET /api/v1/pages/reports": () => reply(200, reportsPage),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-notes" } } }),
    "GET /api/v1/instances/apps/notes/changes": () =>
      reply(200, { observedAt: "2026-12-16T19:20:00Z", items: [] }),
    "DELETE /api/v1/resources/DesktopEntry/media-desktop?apiVersion=desktop.kos.tsic.top/v1&namespace=default": () =>
      reply(202, { accepted: true }),
    "PUT /api/v1/preferences/kos-dashboard/read": () => reply(200, { accepted: true }),
  };
}

test("会话被拒绝时显示登录表单", async () => {
  const { app, root } = startShell({
    routes: {
      "GET /api/v1/auth/session": () =>
        reply(401, { error: { code: "unauthenticated", message: "会话无效或已过期，请重新登录", stage: "authorize" } }),
    },
  });
  await app.start();
  assert.match(root.innerHTML, /data-form="login"/);
  assert.match(root.innerHTML, /name="password"/);
  assert.ok(!root.innerHTML.includes("data-nav="), "未登录就渲染了页面入口");
});

test("登录后按页面注册表渲染入口并打开桌面页", async () => {
  const { app, root, calls } = startShell({ routes: routesFor() });
  await app.start();
  // The desktop is the current surface; the launcher lists only the other pages.
  assert.doesNotMatch(root.innerHTML, /data-nav="desktop"/, "启动器重复列出桌面页");
  assert.match(root.innerHTML, /data-nav="appstore"/);
  assert.match(root.innerHTML, /data-desktop/, "没有渲染桌面");
  assert.match(root.innerHTML, /class="wallpaper"/, "桌面没有壁纸");
  assert.match(root.innerHTML, /data-shortcut="page:appstore"/, "桌面没有应用快捷方式");
  assert.doesNotMatch(root.innerHTML, /class="topbar"/, "桌面仍有全局顶栏");
  await app.handleClick({ target: elementWith({ "data-command": "tray" }) });
  assert.match(root.innerHTML, /owner · 所有者/);
  assert.ok(
    calls.some((call) => call.path === "/api/v1/desktop"),
    "桌面页没有读本产品的投影",
  );
  assert.ok(
    !calls.some((call) => call.path === "/api/v1/pages/desktop"),
    "桌面页读了控制面页面投影",
  );
});

test("注册表没列出的页面没有入口，直接导航被拒绝", async () => {
  const { app, root } = startShell({
    routes: routesFor({ pages: { items: [registry.items[0]] } }),
  });
  await app.start();
  assert.ok(!root.innerHTML.includes('data-nav="appstore"'), "注册表之外的页面出现在入口里");
  await app.navigate("appstore");
  assert.match(root.innerHTML, /data-code="page_not_found"/);
  assert.ok(!root.innerHTML.includes('data-page="appstore"'), "未列出的页面仍被渲染");
});

test("组件停用后页面入口消失", async () => {
  const { app, root } = startShell({ routes: routesFor({ pages: { items: [] } }) });
  await app.start();
  assert.ok(!root.innerHTML.includes("data-nav="), "停用组件后仍有页面入口");
  await app.navigate("desktop");
  assert.match(root.innerHTML, /data-code="page_not_found"/);
});

test("导航到另一个页面时读取该页面的投影", async () => {
  const { app, root, calls } = startShell({ routes: routesFor() });
  await app.start();
  await app.handleClick({ target: elementWith({ "data-nav": "appstore" }) });
  assert.match(root.innerHTML, /data-page="appstore"/);
  assert.match(root.innerHTML, /data-readonly="true"/);
  assert.ok(calls.some((call) => call.path === "/api/v1/pages/appstore"));
});

test("最近使用读浏览器存储，键取页面声明的 store", async () => {
  const declared = {
    ...desktopPage,
    items: desktopPage.items.map((item) => (item.id === "recent" ? { ...item, store: "desk.recent.v2" } : item)),
  };
  const storage = memoryStorage({
    "desktop.recent": JSON.stringify([{ name: "不该读到" }]),
    "desk.recent.v2": JSON.stringify([{ name: "播放器", openedAt: "2026-03-01T10:00:00Z" }]),
  });
  const routes = {
    ...routesFor({ page: () => declared }),
    "GET /api/v1/pages/reports": () => reply(200, declared),
  };
  const { app, root } = startShell({ routes, storage });
  await app.start();
  await app.navigate("reports");
  assert.match(root.innerHTML, /data-recent="播放器"/);
  assert.ok(!root.innerHTML.includes("不该读到"), "最近使用读了别的键");
});

test("事件流带来新事件后重读投影，托盘显示最新事件与陈旧状态", async () => {
  const holder = { page: desktopPage };
  const { app, root, sources, calls } = startShell({ routes: routesFor({ page: () => holder.page }) });
  await app.start();
  assert.equal(sources.length, 1, "登录后没有订阅事件流");
  assert.equal(sources[0].url, "/api/v1/stream");

  await app.handleClick({ target: elementWith({ "data-command": "tray" }) });
  assert.match(root.innerHTML, /data-event="media\.1"/);
  assert.match(root.innerHTML, /data-unread="1"/);

  const refreshed = {
    ...desktopPage,
    items: desktopPage.items.map((item) =>
      item.id === "notifications"
        ? {
            ...item,
            value: {
              ...item.value,
              unread: 2,
              events: [
                {
                  name: "media.3",
                  namespace: "default",
                  type: "Warning",
                  reason: "Failed",
                  message: "应用重启",
                  count: 1,
                  lastSeen: "2026-03-01T11:59:30Z",
                  read: false,
                  involvedObject: { kind: "Application", namespace: "default", name: "media" },
                },
                ...item.value.events,
              ],
            },
          }
        : item,
    ),
  };
  holder.page = refreshed;
  const before = calls.length;
  sources[0].emit("events", { observedAt: "2026-03-01T12:00:30Z", window: "1h", events: [] });
  for (let attempt = 0; attempt < 100; attempt += 1) {
    if (calls.slice(before).some((call) => call.method === "GET" && call.path === "/api/v1/desktop")) break;
    await new Promise((resolve) => setTimeout(resolve, 2));
  }
  assert.ok(
    calls.slice(before).some((call) => call.method === "GET" && call.path === "/api/v1/desktop"),
    "事件流到达后没有重读桌面投影",
  );

  await app.handleClick({ target: elementWith({ "data-command": "tray-close" }) });
  await app.handleClick({ target: elementWith({ "data-command": "tray" }) });
  assert.match(root.innerHTML, /data-event="media\.3"/);
  assert.match(root.innerHTML, /data-unread="2"/);

  sources[0].emit("stale", { observedAt: "2026-03-01T12:01:00Z", stale: true, reason: "控制面事件读取失败" });
  assert.match(root.innerHTML, /数据已陈旧/);
  assert.ok(root.innerHTML.includes("控制面事件读取失败"));
  assert.match(root.innerHTML, /data-event="media\.3"/, "断流后丢掉了上次观测");
});

test("页面动作提交声明的控制面写请求并重新读取", async () => {
  const { app, calls } = startShell({ routes: routesFor() });
  await app.start();
  const before = calls.length;
  await app.handleClick({
    target: elementWith({ "data-action-id": "remove-entry", "data-name": "media-desktop", "data-namespace": "default" }),
  });
  const issued = calls.slice(before);
  const write = issued.find((call) => call.method === "DELETE");
  assert.ok(write, "移除动作没有发出写请求");
  assert.equal(
    write.path,
    "/api/v1/resources/DesktopEntry/media-desktop?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
  );
  assert.equal(write.headers["X-CSRF-Token"], "csrf-token");
  assert.ok(
    issued.some((call) => call.method === "GET" && call.path === "/api/v1/desktop"),
    "写请求后没有重新读取桌面页",
  );
});

test("标记已读提交页面声明的写入体并重读", async () => {
  const { app, root, calls } = startShell({ routes: routesFor() });
  await app.start();
  await app.navigate("reports");
  assert.match(root.innerHTML, /data-action-id="mark-notifications-read"/);
  const before = calls.length;
  await app.handleClick({ target: elementWith({ "data-action-id": "mark-notifications-read" }) });
  const issued = calls.slice(before);
  const write = issued.find((call) => call.method === "PUT");
  assert.ok(write, "标记已读没有发出写请求");
  assert.equal(write.path, "/api/v1/preferences/kos-dashboard/read");
  assert.deepEqual(JSON.parse(write.body), {
    value: '{"schemaVersion":1,"readThrough":"2026-03-01T12:00:00Z"}',
  });
  assert.equal(write.headers["X-CSRF-Token"], "csrf-token");
  assert.ok(
    issued.some((call) => call.method === "GET" && call.path === "/api/v1/pages/reports"),
    "标记已读后没有重读页面",
  );
});

test("Member 与 Guest 看不到必然被拒的入口", async () => {
  for (const [role, hasMarkRead] of [
    ["Member", true],
    ["Guest", false],
  ]) {
    const { app, root } = startShell({
      routes: routesFor({ session: () => reply(200, { username: "member", role }) }),
    });
    await app.start();
    await app.navigate("reports");
    assert.ok(!root.innerHTML.includes('data-action-id="remove-entry"'), `${role} 看到了移除入口`);
    assert.equal(
      root.innerHTML.includes('data-action-id="mark-notifications-read"'),
      hasMarkRead,
      `${role} 的标记已读入口与动作要求的角色不符`,
    );
  }
});

test("地址里的页面在启动时打开，未知页面回到默认路由", async () => {
  const { app, root } = startShell({ routes: routesFor() });
  await app.start("appstore");
  assert.match(root.innerHTML, /data-page="appstore"/);

  const fallback = startShell({ routes: routesFor() });
  await fallback.app.start("missing-page");
  assert.match(fallback.root.innerHTML, /data-desktop/);
});

test("动作被拒绝时保留当前页面并显示拒绝原因", async () => {
  const routes = routesFor();
  routes["DELETE /api/v1/resources/DesktopEntry/media-desktop?apiVersion=desktop.kos.tsic.top/v1&namespace=default"] = () =>
    reply(403, { error: { code: "permission_denied", message: "只有所有者可以删除条目", stage: "authorize" } });
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("reports");
  await app.handleClick({
    target: elementWith({ "data-action-id": "remove-entry", "data-name": "media-desktop", "data-namespace": "default" }),
  });
  assert.match(root.innerHTML, /data-code="permission_denied"/);
  assert.ok(root.innerHTML.includes("只有所有者可以删除条目"));
  assert.match(root.innerHTML, /data-page="reports"/, "动作失败后页面被清空了");
});

test("读取失败显示控制面的错误包络", async () => {
  const routes = routesFor();
  routes["GET /api/v1/desktop"] = () =>
    reply(403, { error: { code: "permission_denied", message: "没有权限读取该页面", stage: "authorize" } });
  const { app, root } = startShell({ routes });
  await app.start();
  assert.match(root.innerHTML, /data-code="permission_denied"/);
  assert.ok(root.innerHTML.includes("没有权限读取该页面"));
});

test("登录失败显示控制面的拒绝", async () => {
  const routes = routesFor({
    session: () => reply(401, { error: { code: "unauthenticated", message: "会话无效或已过期，请重新登录", stage: "authorize" } }),
  });
  routes["POST /api/v1/auth/login"] = () =>
    reply(401, { error: { code: "unauthenticated", message: "账号或口令不正确", stage: "authorize" } });
  const { app, root } = startShell({ routes });
  await app.start();
  await app.login("owner", "wrong");
  assert.ok(root.innerHTML.includes("账号或口令不正确"));
  assert.match(root.innerHTML, /data-form="login"/);

  routes["POST /api/v1/auth/login"] = () => reply(200, { ...ownerSession, csrfToken: "token" });
  await app.login("owner", "right");
  assert.match(root.innerHTML, /data-nav="appstore"/);
});

test("深链在登录后打开请求的页面", async () => {
  const routes = routesFor({
    session: () => reply(401, { error: { code: "unauthenticated", message: "会话无效或已过期，请重新登录", stage: "authorize" } }),
  });
  routes["POST /api/v1/auth/login"] = () => reply(200, { ...ownerSession, csrfToken: "token" });
  const { app, root } = startShell({ routes });
  await app.start("appstore");
  assert.match(root.innerHTML, /data-form="login"/);
  await app.login("owner", "right");
  assert.match(root.innerHTML, /data-page="appstore"/);
});

// appCenterRegistry lists the app-center page beside the desktop the shell
// already reads, so a case can open the instance rows the projection serves.
const appCenterRegistry = {
  items: [
    ...registryWithReports.items,
    { id: "app-center", title: "应用中心", location: "panel", sources: ["computed"], items: [], actions: installedActions },
  ],
};

test("行写入入口__按行入口与行标识提交并重读页面", async () => {
  const rowEntry = { method: "PUT", path: "/api/v1/resources/Application/{name}?namespace={namespace}" };
  const page = installedPage({ rows: [instanceRow({ entry: rowEntry })] });
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, page),
    "PUT /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(202, { accepted: true, ref: { kind: "Application", namespace: "apps", name: "notes" } }),
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  assert.ok(
    root.innerHTML.includes('data-row-path="/api/v1/resources/Application/{name}?namespace={namespace}"'),
    "可写行没有带上自己的入口",
  );

  const before = calls.length;
  await app.handleClick({
    target: elementWith({
      "data-row-key": "row:installed:0:entry",
      "data-row-method": "PUT",
      "data-row-path": rowEntry.path,
      "data-name": "notes",
      "data-namespace": "apps",
    }),
  });
  const issued = calls.slice(before);
  const write = issued.find((call) => call.method === "PUT");
  assert.ok(write, "行写入入口没有发出写请求");
  assert.equal(write.path, "/api/v1/resources/Application/notes?namespace=apps");
  assert.equal(write.headers["X-CSRF-Token"], "csrf-token");
  assert.ok(
    issued.some((call) => call.method === "GET" && call.path === "/api/v1/pages/app-center"),
    "行写入后没有重读页面",
  );
});

test("行写入入口被拒__显示控制面原因并保留页面", async () => {
  const rowEntry = { method: "PUT", path: "/api/v1/resources/Application/{name}?namespace={namespace}" };
  const page = installedPage({ rows: [instanceRow({ entry: rowEntry })] });
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, page),
    "PUT /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(403, { error: { code: "permission_denied", message: "当前会话无权修改该目标", stage: "authorize" } }),
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({
    target: elementWith({
      "data-row-key": "row:installed:0:entry",
      "data-row-method": "PUT",
      "data-row-path": rowEntry.path,
      "data-name": "notes",
      "data-namespace": "apps",
    }),
  });
  assert.match(root.innerHTML, /data-code="permission_denied"/);
  assert.ok(root.innerHTML.includes("当前会话无权修改该目标"));
  assert.match(root.innerHTML, /data-row="row:installed:0"/, "行写入被拒后行不见了");
});

test("查看变更记录__按行的命名空间与实例名读取记录", async () => {
  const page = installedPage({ rows: [instanceRow({ writable: false, reason: "该动作对当前角色没有修改入口" })] });
  const routes = {
    ...routesFor({
      pages: appCenterRegistry,
      session: () => reply(200, { username: "visitor", role: "Guest" }),
    }),
    "GET /api/v1/pages/app-center": () => reply(200, page),
    "GET /api/v1/instances/apps/notes/changes": () =>
      reply(200, {
        application: { kind: "Application", namespace: "apps", name: "notes" },
        observedAt: "2026-12-16T19:22:00Z",
        items: [{ kind: "userRollback", state: "ready", occurredAt: "2026-12-16T19:20:00Z" }],
      }),
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  assert.ok(root.innerHTML.includes('data-changes="changes:installed:0"'), "只读行没有记录入口");

  const before = calls.length;
  await app.handleClick({
    target: elementWith({ "data-changes": "changes:installed:0", "data-name": "notes", "data-namespace": "apps" }),
  });
  assert.ok(
    calls.slice(before).some((call) => call.method === "GET" && call.path === "/api/v1/instances/apps/notes/changes"),
    "记录读取没有按行标识发出",
  );
  assert.match(root.innerHTML, /data-changes-state="read"/);
  assert.ok(root.innerHTML.includes("userRollback"));
  assert.ok(root.innerHTML.includes("该动作对当前角色没有修改入口"), "记录读取后行原因消失了");
});

test("变更记录读取失败__显示原因并保留实例详情", async () => {
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage()),
    "GET /api/v1/instances/apps/notes/changes": () =>
      reply(503, { error: { code: "unavailable", message: "变更记录来源不可用", stage: "read" } }),
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({
    target: elementWith({ "data-changes": "changes:installed:0", "data-name": "notes", "data-namespace": "apps" }),
  });
  assert.match(root.innerHTML, /data-code="unavailable"/);
  assert.ok(root.innerHTML.includes("变更记录来源不可用"));
  assert.match(root.innerHTML, /data-row="row:installed:0"/, "记录失败后行不见了");
  assert.ok(root.innerHTML.includes("<dd>notes</dd>"), "记录失败后实例详情不见了");
});

test("记录地址__由行标识生成且缺一不读取", () => {
  assert.equal(changesPath("notes", "apps"), "/api/v1/instances/apps/notes/changes");
  assert.equal(changesPath("", "apps"), "");
  assert.equal(changesPath("notes", ""), "");
});

test("读取在途时离开页面并读取另一实例__旧响应不覆盖新结果", async () => {
  const notes = instanceRow({ name: "notes", namespace: "apps", writable: false, reason: "该动作对当前角色没有修改入口" });
  const other = instanceRow({ name: "other", namespace: "apps", writable: false, reason: "该动作对当前角色没有修改入口" });
  let page = installedPage({ rows: [notes] });
  const pending = [];
  const answer = (kind) => ({
    application: { kind: "Application", namespace: "apps", name: kind },
    observedAt: "2026-12-17T10:00:00Z",
    items: [{ kind, state: "ready" }],
  });
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, page),
    "GET /api/v1/instances/apps/notes/changes": () => new Promise((resolve) => pending.push(resolve)),
    "GET /api/v1/instances/apps/other/changes": () => new Promise((resolve) => pending.push(resolve)),
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");

  // Read A for the first instance stays in flight.
  void app.handleClick({
    target: elementWith({ "data-changes": "changes:installed:0", "data-name": "notes", "data-namespace": "apps" }),
  });
  assert.match(root.innerHTML, /正在读取变更记录/);

  // Leave the page and return to a row that reused the index for another instance.
  await app.navigate("desktop");
  page = installedPage({ rows: [other] });
  await app.navigate("app-center");
  void app.handleClick({
    target: elementWith({ "data-changes": "changes:installed:0", "data-name": "other", "data-namespace": "apps" }),
  });
  pending[1](reply(200, answer("userRollback")));
  await waitForHtml(root, (html) => html.includes("userRollback"), "新实例的记录");

  // Read A resolves late and must not overwrite the newer result.
  pending[0](reply(200, answer("autoRollback")));
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.ok(root.innerHTML.includes("userRollback"), "旧读取的响应覆盖了新结果");
  assert.ok(!root.innerHTML.includes("autoRollback"), "旧读取的响应显示在了新实例行");
});

test("旧读取在新读取仍进行中返回__不清理新读取状态且不显示旧记录", async () => {
  const notes = instanceRow({ name: "notes", namespace: "apps", writable: false, reason: "该动作对当前角色没有修改入口" });
  const other = instanceRow({ name: "other", namespace: "apps", writable: false, reason: "该动作对当前角色没有修改入口" });
  let page = installedPage({ rows: [notes] });
  const pending = [];
  const answer = (kind) => ({
    application: { kind: "Application", namespace: "apps", name: kind },
    observedAt: "2026-12-17T10:00:00Z",
    items: [{ kind, state: "ready" }],
  });
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, page),
    "GET /api/v1/instances/apps/notes/changes": () => new Promise((resolve) => pending.push(resolve)),
    "GET /api/v1/instances/apps/other/changes": () => new Promise((resolve) => pending.push(resolve)),
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");

  // Read A for the first instance stays in flight.
  void app.handleClick({
    target: elementWith({ "data-changes": "changes:installed:0", "data-name": "notes", "data-namespace": "apps" }),
  });
  await app.navigate("desktop");
  page = installedPage({ rows: [other] });
  await app.navigate("app-center");
  void app.handleClick({
    target: elementWith({ "data-changes": "changes:installed:0", "data-name": "other", "data-namespace": "apps" }),
  });
  assert.match(root.innerHTML, /正在读取变更记录/);

  // A resolves while B is still pending: B's reading state must survive.
  pending[0](reply(200, answer("autoRollback")));
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.match(root.innerHTML, /正在读取变更记录/, "A 返回后 B 的读取状态被清掉");
  assert.match(root.innerHTML, /data-changes="changes:installed:0"[^>]*disabled/, "B 的读取入口不再处于读取中");
  assert.ok(!root.innerHTML.includes("autoRollback"), "A 的记录显示在了 B 的行");

  // B resolves and shows its own record; A's record never appears.
  pending[1](reply(200, answer("userRollback")));
  await waitForHtml(root, (html) => html.includes("userRollback"), "B 的记录");
  assert.ok(!root.innerHTML.includes("autoRollback"), "A 的记录显示在了 B 的行");
});

const rollbackTrigger = {
  "data-row-preflight": "rollback",
  "data-preflight-row": "row:installed:0",
  "data-row-path": "/api/v1/instances/apps/notes/rollback-preflight",
  "data-name": "notes",
  "data-namespace": "apps",
};

const uninstallTrigger = {
  "data-row-preflight": "uninstall",
  "data-preflight-row": "row:installed:0",
  "data-row-path": "/api/v1/instances/apps/notes/uninstall-preflight",
  "data-name": "notes",
  "data-namespace": "apps",
};

test("回滚预检取消与确认__取消不提交，确认提交所选实例摘要并读回结果", async () => {
  let currentPage = installedPage();
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/rollback-preflight": () => reply(200, rollbackPreview()),
    "POST /api/v1/action-requests": () => {
      const completed = instanceRow();
      completed.value.rollback = {
        target: "sha256:notes-zero",
        baseline: "sha256:notes-one",
        acceptedAt: "2026-12-16T19:22:00Z",
        completedAt: "2026-12-16T19:23:00Z",
      };
      currentPage = installedPage({ rows: [completed] });
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");

  await app.handleClick({ target: elementWith(rollbackTrigger) });
  assert.ok(
    calls.some((call) => call.method === "POST" && call.path === "/api/v1/instances/apps/notes/rollback-preflight"),
    "回滚预检请求没有发出",
  );
  assert.ok(root.innerHTML.includes("目标版本：0.9.0"));
  assert.ok(root.innerHTML.includes("不恢复卷数据"));

  const beforeCancel = calls.length;
  await app.handleClick({ target: elementWith({ "data-preflight-cancel": "row:installed:0:rollback" }) });
  assert.equal(calls.length, beforeCancel, "取消发出了请求");
  assert.ok(!root.innerHTML.includes("data-preflight-plan"), "取消后预检仍显示");
  assert.ok(root.innerHTML.includes("row:installed:0"), "取消后实例详情消失");

  await app.handleClick({ target: elementWith(rollbackTrigger) });
  const beforeConfirm = calls.length;
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:rollback" }) });
  const issued = calls.slice(beforeConfirm);
  const write = issued.find((call) => call.method === "POST" && call.path === "/api/v1/action-requests");
  assert.ok(write, "确认没有提交动作请求");
  assert.equal(write.headers["X-CSRF-Token"], "csrf-token");
  assert.deepEqual(JSON.parse(write.body), {
    kind: "Application",
    namespace: "apps",
    name: "notes",
    action: "rollback",
    targetDigest: "sha256:render-zero",
    baselineDigest: "sha256:notes-one",
  });
  assert.ok(
    issued.some((call) => call.method === "GET" && call.path === "/api/v1/pages/app-center"),
    "确认后没有重读页面",
  );
  assert.ok(root.innerHTML.includes("已受理"));
  assert.ok(root.innerHTML.includes("手动回滚成功"), "没有读回回滚结果");
  assert.match(root.innerHTML, /data-outcome="rollback" data-outcome-state="ready"/);
});

test("卸载预检确认__先读回阻塞，行移除后从变更记录读回终态", async () => {
  let currentPage = installedPage();
  let confirmed = false;
  let pageEmpty = false;
  const blockedRow = instanceRow({ writable: false, links: false, reason: "该实例正在卸载" });
  blockedRow.value.phase = "Uninstalling";
  blockedRow.value.uninstall = {
    blocked: [objectRef("Endpoint", "apps", "notes-web")],
    blockedSince: "2026-12-16T19:24:00Z",
    stalled: true,
  };
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
      currentPage = installedPage({ rows: [blockedRow] });
      confirmed = true;
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
    "GET /api/v1/instances/apps/notes/changes": () =>
      reply(200, pageEmpty
        ? uninstallChanges({ instanceUID: "uid-new" })
        : { observedAt: "2026-12-16T19:25:00Z", items: [] }),
  };
  const { app, root, calls, sources } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");

  await app.handleClick({ target: elementWith(uninstallTrigger) });
  assert.ok(root.innerHTML.includes("完成时移除该实例的快捷方式"));
  assert.ok(root.innerHTML.includes("Endpoint/apps/notes-legacy"));

  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }) });
  const write = calls.find(
    (call) => call.method === "DELETE" && call.path === "/api/v1/resources/Application/notes?namespace=apps",
  );
  assert.ok(write, "确认没有提交卸载删除");
  assert.equal(write.headers["If-Match"], "17");
  assert.equal(write.body, undefined);
  assert.ok(root.innerHTML.includes("已受理"));
  assert.ok(root.innerHTML.includes("卸载阻塞，尚未完成"), "受理后没有显示执行阻塞");
  assert.ok(root.innerHTML.includes("未完成项：Endpoint/apps/notes-web"), "阻塞没有列出未完成项");
  assert.ok(!root.innerHTML.includes("卸载完成"), "阻塞被显示为卸载完成");
  assert.match(root.innerHTML, /data-preflight-result="pending"/);

  currentPage = installedPage({ rows: [] });
  pageEmpty = true;
  sources[0].emit("events", { observedAt: "2026-12-16T19:27:00Z", window: "1h", events: [] });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="ready"'), "卸载终态记录");
  assert.ok(root.innerHTML.includes("暂无已安装程序"), "卸载后没有显示空列表");
  assert.ok(root.innerHTML.includes('class="preflight-standalone"'), "实例离开后结果区消失");
  assert.ok(root.innerHTML.includes("卸载完成"), "没有从变更记录读回卸载终态");
  assert.ok(root.innerHTML.includes('data-preflight-result-record="uninstall/ready"'));
  assert.ok(root.innerHTML.includes("记录：卸载 · 就绪"));
  assert.ok(
    calls.some((call) => call.method === "GET" && call.path === "/api/v1/instances/apps/notes/changes"),
    "行移除后没有读取该实例的变更记录",
  );
});

test("卸载记录来源失败__显示原因并可重试读取终态", async () => {
  let currentPage = installedPage();
  let baselineRead = false;
  let failRead = true;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
      currentPage = installedPage({ rows: [] });
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
    "GET /api/v1/instances/apps/notes/changes": () => {
      if (!baselineRead) {
        baselineRead = true;
        return reply(200, uninstallChanges({ id: "change-old", instanceUID: "uid-old" }));
      }
      return failRead
        ? reply(503, { error: { code: "unavailable", message: "卸载记录来源不可用", stage: "read" } })
        : reply(200, uninstallChanges({ id: "change-new", instanceUID: "uid-new" }));
    },
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(uninstallTrigger) });
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }) });

  assert.match(root.innerHTML, /data-preflight-result="read-failed" data-preflight-result-failure="true" data-code="unavailable"/);
  assert.ok(root.innerHTML.includes("卸载记录来源不可用"), "记录失败没有显示原因");
  assert.ok(!root.innerHTML.includes("卸载完成"), "记录失败被显示为完成");
  assert.ok(
    root.innerHTML.includes('data-preflight-result-retry="row:installed:0:uninstall"'),
    "记录失败没有重新读取入口",
  );

  failRead = false;
  const beforeRetry = calls.length;
  await app.handleClick({
    target: elementWith({ "data-preflight-result-retry": "row:installed:0:uninstall" }),
  });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="ready"'), "重试后的卸载终态");
  assert.equal(
    calls.slice(beforeRetry).filter((call) => call.path === "/api/v1/instances/apps/notes/changes").length,
    1,
    "重试没有重新读取一次记录",
  );
  assert.ok(root.innerHTML.includes("卸载完成"));
});

test("卸载终态归属__旧同名 ready 不算本次，新 accepted 继续读回", async () => {
  let currentPage = installedPage();
  const old = uninstallChanges({ id: "change-old", instanceUID: "uid-old", occurredAt: "2026-12-16T19:20:00Z" }).items[0];
  const accepted = uninstallChanges({
    id: "change-new-accepted",
    instanceUID: "uid-new",
    state: "accepted",
    occurredAt: "2026-12-16T19:26:00Z",
  }).items[0];
  const ready = uninstallChanges({
    id: "change-new-ready",
    instanceUID: "uid-new",
    occurredAt: "2026-12-16T19:27:00Z",
  }).items[0];
  let phase = "baseline";
  let resultReads = 0;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
      currentPage = installedPage({ rows: [] });
      phase = "empty";
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
    "GET /api/v1/instances/apps/notes/changes": () => {
      resultReads += 1;
      if (phase === "accepted") return reply(200, { observedAt: "2026-12-16T19:26:00Z", items: [old, accepted] });
      if (phase === "ready") return reply(200, { observedAt: "2026-12-16T19:27:00Z", items: [old, accepted, ready] });
      if (phase === "empty") return reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [old] });
      return reply(200, { observedAt: "2026-12-16T19:24:00Z", items: [] });
    },
  };
  const { app, root, calls, sources } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(uninstallTrigger) });
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }) });

  assert.match(root.innerHTML, /data-preflight-result="pending"/);
  assert.ok(root.innerHTML.includes("尚未读到卸载记录，不能确认完成"), "旧记录被当成本次结果");
  assert.ok(!root.innerHTML.includes("卸载完成"), "只有旧记录时显示为完成");
  assert.equal(resultReads, 2, "预检基线或本次结果读取次数不符");

  phase = "accepted";
  const beforeAccepted = resultReads;
  sources[0].emit("events", { observedAt: "2026-12-16T19:26:00Z", window: "1h", events: [] });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="accepted"'), "本次 accepted 记录");
  assert.ok(root.innerHTML.includes("卸载已受理，执行中"));
  assert.ok(!root.innerHTML.includes("卸载完成"), "执行中显示为完成");
  assert.ok(resultReads > beforeAccepted, "accepted 后停止自动读回");

  phase = "ready";
  const beforeReady = resultReads;
  sources[0].emit("events", { observedAt: "2026-12-16T19:27:00Z", window: "1h", events: [] });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="ready"'), "本次 ready 记录");
  assert.ok(root.innerHTML.includes('data-preflight-result-record="uninstall/ready"'));
  assert.ok(root.innerHTML.includes("卸载完成"));
  assert.ok(resultReads > beforeReady, "ready 后没有读取本次终态");
  assert.ok(calls.some((call) => call.path === "/api/v1/instances/apps/notes/changes"));
});

test("卸载终态归属__新 failed 显示失败原因", async () => {
  let currentPage = installedPage();
  const old = uninstallChanges({ id: "change-old", instanceUID: "uid-old" }).items[0];
  const failed = uninstallChanges({
    id: "change-new-failed",
    instanceUID: "uid-new",
    state: "failed",
    reason: "入口仍被引用",
    occurredAt: "2026-12-16T19:27:00Z",
  }).items[0];
  let confirmed = false;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
      currentPage = installedPage({ rows: [] });
      confirmed = true;
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
    "GET /api/v1/instances/apps/notes/changes": () =>
      reply(200, { observedAt: "2026-12-16T19:27:00Z", items: confirmed ? [old, failed] : [old] }),
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(uninstallTrigger) });
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }) });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="failed"'), "本次 failed 记录");
  assert.ok(root.innerHTML.includes("卸载失败"));
  assert.ok(root.innerHTML.includes("入口仍被引用"));
  assert.ok(!root.innerHTML.includes("卸载完成"), "失败被显示为完成");
});

test("预检归属依据读取中__不显示确认且不发写请求", async () => {
  let resolveBaseline;
  const baseline = new Promise((resolve) => {
    resolveBaseline = resolve;
  });
  let postCount = 0;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage()),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => {
      postCount += 1;
      return reply(200, uninstallPreview());
    },
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "GET /api/v1/instances/apps/notes/changes": () => baseline,
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  const opening = app.handleClick({ target: elementWith(uninstallTrigger) });
  await waitForHtml(root, (html) => html.includes('data-preflight-provenance="reading"'), "归属依据读取中");
  assert.ok(!root.innerHTML.includes("data-preflight-confirm="), "归属依据读取中仍显示确认");

  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }) });
  assert.ok(
    !calls.some((call) => call.method === "DELETE" && call.path === "/api/v1/resources/Application/notes?namespace=apps"),
    "归属依据读取中提交了确认",
  );

  resolveBaseline(reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] }));
  await opening;
  await waitForHtml(root, (html) => html.includes("data-preflight-confirm="), "确认入口");
  assert.equal(postCount, 1, "重试或轮询重复发送了预检");
});

test("预检归属依据读取失败__显示原因且重试后恢复确认", async () => {
  let failBaseline = true;
  let baselineCalls = 0;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage()),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "GET /api/v1/instances/apps/notes/changes": () => {
      baselineCalls += 1;
      return failBaseline
        ? reply(503, { error: { code: "unavailable", message: "变更记录来源不可用", stage: "read" } })
        : reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] });
    },
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(uninstallTrigger) });

  assert.match(root.innerHTML, /data-preflight-provenance="failed"/);
  assert.ok(root.innerHTML.includes("变更记录来源不可用"));
  assert.ok(root.innerHTML.includes('data-preflight-provenance-retry="row:installed:0:uninstall"'));
  assert.ok(!root.innerHTML.includes("data-preflight-confirm="), "归属依据失败仍显示确认");

  const beforeConfirm = calls.length;
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }) });
  assert.ok(
    !calls.slice(beforeConfirm).some((call) => call.method === "DELETE"),
    "归属依据失败仍提交了确认",
  );

  failBaseline = false;
  await app.handleClick({
    target: elementWith({ "data-preflight-provenance-retry": "row:installed:0:uninstall" }),
  });
  await waitForHtml(root, (html) => html.includes("data-preflight-confirm="), "重试后确认入口");
  assert.ok(baselineCalls >= 2, "重试没有重新读取归属基线");
  assert.ok(!root.innerHTML.includes('data-preflight-provenance="failed"'), "重试后仍显示归属失败");
});

test("卸载终态__阻塞行仍在时不报完成且无事件更新列表与结果", async () => {
  let reads = 0;
  let pageReadsAfterDelete = 0;
  let uninstallStarted = false;
  const blockedRow = instanceRow({ writable: false, links: false, reason: "该实例正在卸载" });
  blockedRow.value.phase = "Uninstalling";
  blockedRow.value.uninstall = {
    blocked: [objectRef("Endpoint", "apps", "notes-web")],
    blockedSince: "2026-12-16T19:24:00Z",
    stalled: true,
  };
  const leadRow = instanceRow({ name: "lead" });
  let currentPage = installedPage({ rows: [leadRow, instanceRow()] });
  const accepted = uninstallChanges({ id: "change-new-accepted", instanceUID: "uid-new", state: "accepted" }).items[0];
  const ready = uninstallChanges({ id: "change-new-ready", instanceUID: "uid-new" }).items[0];
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => {
      if (uninstallStarted) pageReadsAfterDelete += 1;
      return reply(200, uninstallStarted && pageReadsAfterDelete >= 3 ? installedPage({ rows: [] }) : currentPage);
    },
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
      uninstallStarted = true;
      currentPage = installedPage({ rows: [blockedRow] });
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
    "GET /api/v1/instances/apps/notes/changes": () => {
      reads += 1;
      if (reads === 1) return reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] });
      if (reads === 2) return reply(200, { observedAt: "2026-12-16T19:26:00Z", items: [accepted] });
      return reply(200, { observedAt: "2026-12-16T19:27:00Z", items: [accepted, ready] });
    },
  };
  const { app, root } = startShell({ routes, preflightPollMs: 20 });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({
    target: elementWith({ ...uninstallTrigger, "data-preflight-row": "row:installed:1" }),
  });
  await app.handleClick({
    target: elementWith({ "data-preflight-confirm": "row:installed:1:uninstall" }),
  });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="accepted"'), "首次读取本次 accepted");
  await waitForHtml(
    root,
    (html) => html.includes('data-preflight-result="pending"') && html.includes('data-preflight-result-record="uninstall/ready"'),
    "阻塞行保留 ready 记录",
  );
  assert.ok(root.innerHTML.includes('data-row="row:installed:0"'), "前一行消失后目标没有换位到首行");
  const shiftedRowStart = root.innerHTML.indexOf('data-row="row:installed:0"');
  const shiftedRowEnd = root.innerHTML.indexOf("</li>", shiftedRowStart);
  assert.ok(
    shiftedRowStart >= 0 && shiftedRowEnd > shiftedRowStart
      && root.innerHTML.slice(shiftedRowStart, shiftedRowEnd).includes('data-preflight-accepted="true"'),
    "换位后的目标行没有承载本次预检面板",
  );
  assert.ok(!root.innerHTML.includes("preflight-standalone"), "目标行仍在时把预检当成已移除显示");
  assert.ok(root.innerHTML.includes("该实例正在卸载"), "换位后的阻塞原因未显示");
  assert.ok(root.innerHTML.includes("卸载阻塞，尚未完成"));
  assert.ok(!root.innerHTML.includes("卸载完成"), "阻塞行仍存在时报告了卸载完成");

  await waitForHtml(root, (html) => html.includes('data-preflight-result="ready"'), "无事件更新列表与终态");
  assert.ok(root.innerHTML.includes("暂无已安装程序"), "实例移除后没有更新列表");
  assert.ok(root.innerHTML.includes("卸载完成"));
  assert.ok(root.innerHTML.includes('data-preflight-result-record="uninstall/ready"'));
  assert.ok(pageReadsAfterDelete >= 3, "没有轮询页面投影以更新列表");
  assert.ok(reads >= 4, "没有继续读取本次终态");
});

test("双 item 同实例__预检只挂在发起 item 且该行移除后读回终态", async () => {
  let reads = 0;
  const accepted = uninstallChanges({ id: "change-new-accepted", instanceUID: "uid-new", state: "accepted" }).items[0];
  const ready = uninstallChanges({ id: "change-new-ready", instanceUID: "uid-new" }).items[0];
  let currentPage = appCenterPage({
    installedRows: [instanceRow()],
    upgradesRows: [instanceRow()],
  });
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") }),
    "GET /api/v1/instances/apps/notes/changes": () => {
      reads += 1;
      if (reads === 1) return reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] });
      if (reads === 2) return reply(200, { observedAt: "2026-12-16T19:26:00Z", items: [accepted] });
      return reply(200, { observedAt: "2026-12-16T19:27:00Z", items: [accepted, ready] });
    },
  };
  const { app, root } = startShell({ routes, preflightPollMs: 200 });
  await app.start();
  await app.navigate("app-center");
  assert.ok(root.innerHTML.includes('data-row="row:installed:0"'), "页面没有安装列表行");
  assert.ok(root.innerHTML.includes('data-row="row:upgrades:0"'), "页面没有可升级列表行");

  await app.handleClick({ target: elementWith(uninstallTrigger) });
  await app.handleClick({
    target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }),
  });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="accepted"'), "首次读取本次 accepted");
  assert.equal((root.innerHTML.match(/data-preflight-kind="/g) || []).length, 1, "双 item 同实例页面为同一预检渲染了多个面板");
  const installedPos = root.innerHTML.indexOf('data-row="row:installed:0"');
  const upgradesPos = root.innerHTML.indexOf('data-row="row:upgrades:0"');
  const panelPos = root.innerHTML.indexOf('data-preflight-kind="uninstall"');
  assert.ok(panelPos > installedPos && panelPos < upgradesPos, "预检面板没有只挂在发起 item 的实例行");

  currentPage = appCenterPage({
    installedRows: [],
    upgradesRows: [instanceRow()],
  });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="ready"'), "发起 item 行移除后读回终态");
  assert.ok(root.innerHTML.includes('data-row="row:upgrades:0"'), "可升级列表的同实例行不应消失");
  assert.ok(!root.innerHTML.includes('data-row="row:installed:'), "发起 item 的实例行未移除");
  assert.ok(root.innerHTML.includes('class="preflight-standalone"'), "发起行移除后结果没有独立保留");
  assert.ok(root.innerHTML.includes("卸载完成"));
  assert.equal((root.innerHTML.match(/data-preflight-kind="/g) || []).length, 1, "终态面板重复");
  assert.ok(reads >= 3, "没有读取本次终态记录");
});

test("卸载终态归属__同毫秒 ready 排在 accepted 前仍取终态", async () => {
  let currentPage = installedPage();
  const accepted = uninstallChanges({
    id: "768e0e0000000000000000000000000000000000000000000000000000000000",
    instanceUID: "uid-new",
    state: "accepted",
    occurredAt: "2026-12-16T19:27:00Z",
  }).items[0];
  const ready = uninstallChanges({
    id: "1cf1730000000000000000000000000000000000000000000000000000000000",
    instanceUID: "uid-new",
    occurredAt: "2026-12-16T19:27:00Z",
  }).items[0];
  let reads = 0;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
      currentPage = installedPage({ rows: [] });
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
    "GET /api/v1/instances/apps/notes/changes": () => {
      reads += 1;
      if (reads === 1) return reply(200, { observedAt: "2026-12-16T19:26:00Z", items: [] });
      return reply(200, { observedAt: "2026-12-16T19:27:00Z", items: [ready, accepted] });
    },
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(uninstallTrigger) });
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }) });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="ready"'), "同毫秒真实顺序的终态");
  assert.ok(root.innerHTML.includes("卸载完成"));
  assert.ok(!root.innerHTML.includes('data-preflight-result="accepted"'), "终态被 accepted 覆盖");
});

test("旧面板的晚到刷新__不关闭新面板的轮询", async () => {
  const rowA = instanceRow({ name: "a" });
  const rowB = instanceRow({ name: "b" });
  let currentPage = installedPage({ rows: [rowA, rowB] });
  let holdPage = false;
  let resolveARefresh;
  const aRefresh = new Promise((resolve) => {
    resolveARefresh = resolve;
  });
  let readsB = 0;
  let bReady = false;
  const acceptedB = uninstallChanges({ id: "change-b-accepted", name: "b", instanceUID: "uid-b", state: "accepted" }).items[0];
  const readyB = uninstallChanges({ id: "change-b-ready", name: "b", instanceUID: "uid-b" }).items[0];
  const triggerA = {
    ...uninstallTrigger,
    "data-row-path": "/api/v1/instances/apps/a/uninstall-preflight",
    "data-name": "a",
    "data-preflight-row": "row:installed:0",
  };
  const triggerB = {
    ...uninstallTrigger,
    "data-row-path": "/api/v1/instances/apps/b/uninstall-preflight",
    "data-name": "b",
    "data-preflight-row": "row:installed:1",
  };
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => {
      if (holdPage) {
        holdPage = false;
        return aRefresh;
      }
      return reply(200, currentPage);
    },
    "POST /api/v1/instances/apps/a/uninstall-preflight": () => reply(200, uninstallPreview()),
    "POST /api/v1/instances/apps/b/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/a?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-a" } } }),
    "GET /api/v1/resources/Application/b?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-b" } } }),
    "DELETE /api/v1/resources/Application/a?namespace=apps": () =>
      reply(202, { accepted: true, ref: objectRef("Application", "apps", "a") }),
    "DELETE /api/v1/resources/Application/b?namespace=apps": () => {
      currentPage = installedPage({ rows: [] });
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "b") });
    },
    "GET /api/v1/instances/apps/a/changes": () => reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] }),
    "GET /api/v1/instances/apps/b/changes": () => {
      readsB += 1;
      if (readsB === 1) return reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] });
      if (!bReady) return reply(200, { observedAt: "2026-12-16T19:26:00Z", items: [acceptedB] });
      return reply(200, { observedAt: "2026-12-16T19:27:00Z", items: [acceptedB, readyB] });
    },
  };
  const { app, root } = startShell({ routes, preflightPollMs: 100 });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(triggerA) });
  holdPage = true;
  const confirmingA = app.handleClick({
    target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }),
  });
  await waitForHtml(root, (html) => html.includes('data-preflight-accepted="true"'), "A 受理");
  await app.handleClick({
    target: elementWith({ "data-preflight-cancel": "row:installed:0:uninstall" }),
  });
  await app.handleClick({ target: elementWith(triggerB) });
  await app.handleClick({
    target: elementWith({ "data-preflight-confirm": "row:installed:1:uninstall" }),
  });
  await waitForHtml(root, (html) => html.includes('data-preflight-result="accepted"'), "B 首次 accepted");
  resolveARefresh(reply(200, currentPage));
  await confirmingA;
  bReady = true;
  await waitForHtml(root, (html) => html.includes('data-preflight-result="ready"'), "B 仍能轮询终态");
  assert.ok(root.innerHTML.includes("卸载完成"));
});

for (const scenario of [
  { status: 200, label: "迟到成功" },
  { status: 401, label: "迟到 401" },
]) {
  test(`轮询页面刷新${scenario.label}__不影响重新登录会话`, async () => {
    let currentPage = installedPage();
    let holdPage = false;
    let resolvePollPage;
    let markPollStarted;
    const pollPage = new Promise((resolve) => {
      resolvePollPage = resolve;
    });
    const pollStarted = new Promise((resolve) => {
      markPollStarted = resolve;
    });
    const accepted = uninstallChanges({ id: "change-poll-accepted", instanceUID: "uid-new", state: "accepted" }).items[0];
    let reads = 0;
    const routes = {
      ...routesFor({ pages: appCenterRegistry }),
      "GET /api/v1/pages/app-center": () => {
        if (holdPage) {
          holdPage = false;
          markPollStarted();
          return pollPage;
        }
        return reply(200, currentPage);
      },
      "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
      "GET /api/v1/resources/Application/notes?namespace=apps": () =>
        reply(200, { object: { metadata: { uid: "uid-new" } } }),
      "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
        currentPage = installedPage({ rows: [] });
        return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
      },
      "GET /api/v1/instances/apps/notes/changes": () => {
        reads += 1;
        if (reads === 1) return reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] });
        return reply(200, { observedAt: "2026-12-16T19:26:00Z", items: [accepted] });
      },
      "POST /api/v1/auth/logout": () => reply(200, { ok: true }),
      "POST /api/v1/auth/login": () =>
        reply(200, { username: "owner", role: "Owner", mustChangePassword: false }),
    };
    const { app, root } = startShell({ routes, preflightPollMs: 80 });
    await app.start();
    await app.navigate("app-center");
    await app.handleClick({ target: elementWith(uninstallTrigger) });
    await app.handleClick({
      target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }),
    });
    holdPage = true;
    await pollStarted;

    await app.logout();
    currentPage = installedPage({ rows: [instanceRow({ name: "new-session-row" })] });
    await app.login("owner", "secret");
    await app.navigate("app-center");
    await waitForHtml(root, (html) => html.includes("new-session-row"), "重新登录后的投影");
    resolvePollPage(
      scenario.status === 200
        ? reply(200, installedPage({ rows: [instanceRow({ name: "old-session-row" })] }))
        : reply(401, { error: { code: "unauthenticated", message: "旧会话失效", stage: "authorize" } }),
    );
    await new Promise((resolve) => setTimeout(resolve, 0));
    assert.ok(app.state.session, `旧轮询 ${scenario.status} 清掉了重新登录后的会话`);
    assert.ok(root.innerHTML.includes("new-session-row"), `旧轮询 ${scenario.status} 覆盖了新会话的同页投影`);
    assert.ok(!root.innerHTML.includes("old-session-row"), "旧轮询写入了旧页面的行");
  });
}

test("轮询页面刷新当前会话 401__仍退出登录", async () => {
  let currentPage = installedPage();
  let failPage = false;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () =>
      failPage
        ? reply(401, { error: { code: "unauthenticated", message: "会话失效", stage: "authorize" } })
        : reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "GET /api/v1/instances/apps/notes/changes": () =>
      reply(200, { observedAt: "2026-12-16T19:25:00Z", items: [] }),
    "DELETE /api/v1/resources/Application/notes?namespace=apps": () => {
      currentPage = installedPage({ rows: [] });
      failPage = true;
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") });
    },
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(uninstallTrigger) });
  await app.handleClick({
    target: elementWith({ "data-preflight-confirm": "row:installed:0:uninstall" }),
  });
  await waitForHtml(root, (html) => html.includes('data-form="login"'), "当前会话 401 退出登录");
  assert.ok(!app.state.session, "当前会话 401 没有退出登录");
});

test("归属依据旧会话 401__不清掉重新登录会话而当前会话 401 仍退出", async () => {
  let resolveBaseline;
  let firstBaseline = true;
  const pending = new Promise((resolve) => {
    resolveBaseline = resolve;
  });
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage()),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, uninstallPreview()),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-new" } } }),
    "GET /api/v1/instances/apps/notes/changes": () => {
      if (firstBaseline) {
        firstBaseline = false;
        return pending;
      }
      return reply(401, { error: { code: "unauthenticated", message: "会话无效", stage: "authorize" } });
    },
    "POST /api/v1/auth/logout": () => reply(200, { ok: true }),
    "POST /api/v1/auth/login": () =>
      reply(200, { username: "owner", role: "Owner", mustChangePassword: false }),
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  const opening = app.handleClick({ target: elementWith(uninstallTrigger) });
  await waitForHtml(root, (html) => html.includes('data-preflight-provenance="reading"'), "归属读取中");
  await app.logout();
  await app.login("owner", "secret");
  assert.ok(app.state.session, "重新登录没有会话");
  resolveBaseline(reply(401, { error: { code: "unauthenticated", message: "旧会话失效", stage: "authorize" } }));
  await opening;
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.ok(app.state.session, "旧 401 清掉了重新登录后的会话");
  assert.ok(root.innerHTML.includes("应用中心"), "旧 401 清掉了重新登录后的页面");

  await app.handleClick({ target: elementWith(uninstallTrigger) });
  assert.ok(!app.state.session, "当前会话 401 没有退出登录");
  assert.match(root.innerHTML, /data-form="login"/);
});

test("预检后行失去写权__撤下确认且旧入口不发请求", async () => {
  let currentPage = installedPage();
  const routes = {
    ...routesFor({
      pages: appCenterRegistry,
      session: () => reply(200, { username: "member", role: "Member", mustChangePassword: false }),
    }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/instances/apps/notes/rollback-preflight": () => reply(200, rollbackPreview()),
    "POST /api/v1/action-requests": () =>
      reply(202, { accepted: true, ref: objectRef("Application", "apps", "notes") }),
  };
  const { app, root, calls, sources } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(rollbackTrigger) });
  assert.ok(root.innerHTML.includes('data-preflight-confirm="row:installed:0:rollback"'), "可写行没有确认入口");

  currentPage = installedPage({
    rows: [instanceRow({ writable: false, reason: "当前会话无权修改该目标", links: false })],
  });
  sources[0].emit("events", { observedAt: "2026-12-16T19:28:00Z", window: "1h", events: [] });
  await waitForHtml(root, (html) => html.includes('data-preflight-readonly="true"'), "只读预检");
  assert.ok(root.innerHTML.includes("当前会话无权修改该目标"), "只读原因丢失");
  assert.ok(!root.innerHTML.includes("data-preflight-confirm="), "行失去写权后仍显示确认");
  assert.ok(!root.innerHTML.includes("data-preflight-retry="), "行失去写权后仍显示预检重试");
  assert.ok(root.innerHTML.includes('data-changes="changes:installed:0"'), "只读行的记录入口丢失");

  const beforeConfirm = calls.length;
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:rollback" }) });
  assert.ok(
    !calls.slice(beforeConfirm).some((call) => call.path === "/api/v1/action-requests"),
    "旧预检仍向失去写权的行提交确认",
  );
});

test("确认被拒__就地显示原因并保留预检与实例行", async () => {
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage()),
    "POST /api/v1/instances/apps/notes/rollback-preflight": () => reply(200, rollbackPreview()),
    "POST /api/v1/action-requests": () =>
      reply(403, { error: { code: "permission_denied", message: "当前会话无权回滚该实例", stage: "authorize" } }),
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(rollbackTrigger) });
  const beforeConfirm = calls.length;
  await app.handleClick({ target: elementWith({ "data-preflight-confirm": "row:installed:0:rollback" }) });
  assert.ok(
    !calls.slice(beforeConfirm).some((call) => call.method === "GET" && call.path === "/api/v1/pages/app-center"),
    "被拒的确认仍重读了页面",
  );
  assert.match(root.innerHTML, /data-preflight-confirm-failure="true" data-code="permission_denied"/);
  assert.ok(root.innerHTML.includes("当前会话无权回滚该实例"));
  assert.ok(root.innerHTML.includes("目标版本：0.9.0"), "确认失败后预检计划丢失");
  assert.ok(!root.innerHTML.includes('data-preflight-accepted="true"'), "被拒的确认显示了受理");
});

test("预检读取失败__就地显示原因并可重试", async () => {
  let fail = true;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage()),
    "POST /api/v1/instances/apps/notes/rollback-preflight": () =>
      fail
        ? reply(503, { error: { code: "unavailable", message: "回滚预检来源不可用", stage: "read" } })
        : reply(200, rollbackPreview()),
  };
  const { app, root, calls } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");
  await app.handleClick({ target: elementWith(rollbackTrigger) });
  assert.match(root.innerHTML, /data-preflight-failure="true" data-code="unavailable"/);
  assert.ok(root.innerHTML.includes("回滚预检来源不可用"));
  assert.ok(!root.innerHTML.includes("data-preflight-confirm="), "读取失败后提供了确认");

  fail = false;
  const beforeRetry = calls.length;
  await app.handleClick({ target: elementWith({ "data-preflight-retry": "row:installed:0:rollback" }) });
  assert.equal(
    calls.slice(beforeRetry).filter((call) => call.path === "/api/v1/instances/apps/notes/rollback-preflight").length,
    1,
    "重试没有重新发送一次预检",
  );
  assert.ok(root.innerHTML.includes("目标版本：0.9.0"));
  assert.ok(root.innerHTML.includes('data-preflight-confirm="row:installed:0:rollback"'));
});

test("预检迟到响应__取消或另开预检后不覆盖当前结果", async () => {
  const pending = [];
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage()),
    "POST /api/v1/instances/apps/notes/rollback-preflight": () =>
      new Promise((resolve) => pending.push(resolve)),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () =>
      new Promise((resolve) => pending.push(resolve)),
  };
  const { app, root } = startShell({ routes });
  await app.start();
  await app.navigate("app-center");

  void app.handleClick({ target: elementWith(rollbackTrigger) });
  assert.match(root.innerHTML, /data-preflight-state="loading"/);
  await app.handleClick({ target: elementWith({ "data-preflight-cancel": "row:installed:0:rollback" }) });
  assert.ok(!root.innerHTML.includes("data-preflight-kind"), "取消后仍显示预检");

  void app.handleClick({ target: elementWith(uninstallTrigger) });
  pending[1](reply(200, uninstallPreview()));
  await waitForHtml(root, (html) => html.includes('data-preflight-plan="uninstall"'), "当前卸载预检");
  pending[0](reply(200, rollbackPreview()));
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.ok(root.innerHTML.includes('data-preflight-plan="uninstall"'), "迟到响应覆盖了当前预检");
  assert.ok(!root.innerHTML.includes("目标版本：0.9.0"), "旧回滚响应显示在当前结果上");
});

test("首次 Owner 登录必须改密__改密前不读取页面、应用或事件流", async () => {
  const routes = {
    ...routesFor(),
    "GET /api/v1/auth/session": () =>
      reply(200, { username: "owner", role: "Owner", mustChangePassword: true }),
  };
  const { app, root, calls, sources } = startShell({ routes });
  await app.start("app-center");
  assert.match(root.innerHTML, /data-form="change-password"/);
  assert.ok(root.innerHTML.includes("首次登录必须修改口令"));
  assert.ok(!root.innerHTML.includes("data-desktop"), "改密前进入了桌面");
  assert.deepEqual(calls.map((call) => call.path), ["/api/v1/auth/session"]);
  assert.equal(sources.length, 0, "改密前订阅了事件流");
});

test("一次性口令登录后停在改密门禁__不读取桌面与页面", async () => {
  const routes = {
    ...routesFor(),
    "GET /api/v1/auth/session": () =>
      reply(401, { error: { code: "unauthenticated", message: "请先登录", stage: "authorize" } }),
    "POST /api/v1/auth/login": () =>
      reply(200, { username: "owner", role: "Owner", mustChangePassword: true }),
  };
  const { app, root, calls, sources } = startShell({ routes });
  await app.start();
  assert.match(root.innerHTML, /data-form="login"/);
  await app.login("owner", "one-time");
  assert.match(root.innerHTML, /data-form="change-password"/);
  assert.ok(!root.innerHTML.includes("data-desktop"));
  assert.ok(!calls.some((call) => call.path.startsWith("/api/v1/pages")), "改密前读取了页面投影");
  assert.ok(!calls.some((call) => call.path === "/api/v1/desktop"), "改密前读取了桌面");
  assert.equal(sources.length, 0, "改密前订阅了事件流");
});

test("首次改密提交__校验错误就地提示且成功重读会话后才进入桌面", async () => {
  let mustChange = true;
  let refuseCurrent = false;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/auth/session": () =>
      reply(200, { username: "owner", role: "Owner", mustChangePassword: mustChange }),
    "PUT /api/v1/auth/password": () =>
      refuseCurrent
        ? reply(400, { error: { code: "invalid_field", message: "当前口令不正确", stage: "validate" } })
        : reply(204),
    "GET /api/v1/pages/app-center": () => reply(200, appCenterPage()),
  };
  const { app, root, calls, sources } = startShell({ routes });
  await app.start("app-center");
  assert.match(root.innerHTML, /data-form="change-password"/);

  await app.changePassword("", "new-pass", "new-pass");
  assert.ok(root.innerHTML.includes("请输入当前口令"));
  await app.changePassword("old-pass", "new-pass", "different");
  assert.ok(root.innerHTML.includes("两次输入的新口令不一致"));
  assert.equal(calls.filter((call) => call.method === "PUT").length, 0, "本地校验失败仍提交了改密");

  refuseCurrent = true;
  await app.changePassword("wrong-pass", "new-pass", "new-pass");
  assert.ok(root.innerHTML.includes("当前口令不正确"));
  assert.ok(!calls.some((call) => call.path === "/api/v1/pages/app-center"), "改密被拒仍进入桌面");
  assert.equal(app.state.passwordPending, false);
  refuseCurrent = false;

  // The control plane still answers mustChangePassword while it has not
  // cleared the flag, so the shell keeps the gate and explains why.
  await app.changePassword("old-pass", "new-pass", "new-pass");
  assert.ok(root.innerHTML.includes("口令修改尚未生效，请重试"));
  assert.match(root.innerHTML, /data-form="change-password"/);
  assert.ok(!calls.some((call) => call.path === "/api/v1/pages/app-center"), "会话仍要求改密时打开了桌面");

  mustChange = false;
  await app.changePassword("old-pass", "new-pass", "new-pass");
  assert.match(root.innerHTML, /data-page="app-center"/);
  const puts = calls.filter((call) => call.method === "PUT" && call.path === "/api/v1/auth/password");
  assert.equal(puts.length, 3);
  assert.equal(puts.at(-1).headers["X-CSRF-Token"], "csrf-token");
  assert.deepEqual(JSON.parse(puts.at(-1).body), { currentPassword: "old-pass", newPassword: "new-pass" });
  assert.equal(sources.length, 1, "改密成功后没有打开事件流");
  assert.ok(calls.some((call) => call.path === "/api/v1/pages/app-center"));
});

for (const scenario of [
  {
    label: "503",
    reread: () =>
      reply(503, {
        error: { code: "unavailable", message: "控制面暂不可用，无法确认会话", stage: "read", retryable: true },
      }),
    code: "unavailable",
    message: "控制面暂不可用，无法确认会话",
  },
  {
    label: "网络错误",
    reread: () => Promise.reject(new Error("网络不可达")),
    code: "internal",
    message: "网络不可达",
  },
  {
    label: "响应未确认门禁已解除",
    reread: () => reply(200, { username: "owner", role: "Owner" }),
    code: "invalid_field",
    message: "口令修改尚未生效，请重试",
  },
]) {
  test(`首次改密后会话复读${scenario.label}__保持改密门禁且不读取页面或订阅事件流`, async () => {
    let sessionReads = 0;
    const routes = {
      ...routesFor({ pages: appCenterRegistry }),
      "GET /api/v1/auth/session": () => {
        sessionReads += 1;
        return sessionReads === 1
          ? reply(200, { username: "owner", role: "Owner", mustChangePassword: true })
          : scenario.reread();
      },
      "PUT /api/v1/auth/password": () => reply(204),
      "GET /api/v1/pages/app-center": () => reply(200, appCenterPage()),
    };
    const { app, root, calls, sources } = startShell({ routes });
    await app.start("app-center");
    assert.match(root.innerHTML, /data-form="change-password"/);

    await app.changePassword("old-pass", "new-pass", "new-pass");

    assert.equal(sessionReads, 2, "改密成功后没有重读会话");
    assert.match(root.innerHTML, /data-form="change-password"/, "会话门禁无法确认时离开了改密界面");
    assert.match(root.innerHTML, new RegExp(`data-code="${scenario.code}"`));
    assert.ok(root.innerHTML.includes(scenario.message));
    assert.ok(!root.innerHTML.includes("data-desktop"), "会话门禁无法确认时进入了桌面");
    assert.deepEqual(
      calls.map((call) => `${call.method} ${call.path}`),
      ["GET /api/v1/auth/session", "PUT /api/v1/auth/password", "GET /api/v1/auth/session"],
      "会话复读失败后仍发出了其他请求",
    );
    assert.equal(sources.length, 0, "会话门禁无法确认时订阅了事件流");
    assert.equal(app.state.passwordPending, false);
    assert.equal(app.state.session.mustChangePassword, true, "会话门禁被乐观清除了");
  });
}

function installForm(key, { name = "demo", namespace = "apps", fields = {} } = {}) {
  const metaElement = (meta, value) => ({
    type: "text",
    value,
    getAttribute: (attribute) => (attribute === "data-install-meta" ? meta : null),
  });
  const fieldElement = (field, value) => {
    const isSwitch = typeof value === "boolean";
    return {
      type: isSwitch ? "checkbox" : "text",
      value: isSwitch ? "on" : String(value),
      checked: isSwitch ? value : false,
      getAttribute: (attribute) => {
        if (attribute === "data-install-field") return field;
        if (attribute === "data-install-control") return isSwitch ? "switch" : "text";
        return null;
      },
    };
  };
  return {
    elements: [
      metaElement("name", name),
      metaElement("namespace", namespace),
      ...Object.entries(fields).map(([field, value]) => fieldElement(field, value)),
    ],
    getAttribute: (attribute) => (attribute === "data-install-form" ? key : null),
  };
}

function installRow(phase, health, conditions = [], name = "demo") {
  const row = instanceRow({ name, namespace: "apps", writable: false, links: false });
  row.value.phase = phase;
  row.value.health = health;
  row.value.currentVersion = "1.10.0";
  row.value.conditions = conditions;
  return row;
}

test("安装向导__生成表单、预检计划、确认提交并读回进度与就绪结果", async () => {
  const key = "kos-appstore::whoami";
  const secret = "install-secret";
  const secretField = {
    name: "apiToken",
    description: "安装口令",
    type: "string",
    control: "text",
    required: true,
    sensitive: true,
    default: "must-not-be-used",
  };
  const entry = catalogueEntry({
    permissions: ["notifications"],
    dependencies: [{ name: "postgres", version: ">= 15" }],
    config: [...catalogueEntry().config, secretField],
  });
  let currentPage = appCenterPage({ entries: [entry], installedRows: [] });
  let planRequests = 0;
  let confirmRequests = 0;
  const installingRow = installRow("Installing", "Progressing", [
    { type: "Ready", status: "False", reason: "PodsReady", message: "等待副本就绪" },
  ]);
  const readyRow = installRow("Ready", "Healthy", [
    { type: "Ready", status: "True", reason: "Ready" },
  ]);
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/plan-requests": () => {
      planRequests += 1;
      return reply(200, {
        plan: {
          summary: `创建 demo 并写入参数（含 ${secret}）`,
          create: [objectRef("Deployment", "apps", "demo")],
          warnings: [{ code: "volumes-kept", message: "安装不创建卷" }],
        },
        refusal: null,
      });
    },
    "POST /api/v1/resources/Application?namespace=apps": () => {
      confirmRequests += 1;
      currentPage = appCenterPage({ entries: [entry], installedRows: [installingRow] });
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "demo") });
    },
  };
  const { app, root, calls } = startShell({ routes, installPollMs: 20 });
  await app.start("app-center");
  assert.match(root.innerHTML, /data-catalogue-entry="kos-appstore::whoami"/);
  assert.match(root.innerHTML, /data-install-form="kos-appstore::whoami"/);
  assert.match(root.innerHTML, /data-install-control="switch"/);
  assert.ok(root.innerHTML.includes('type="password"'));
  assert.ok(!root.innerHTML.includes("must-not-be-used"), "敏感字段默认值进入表单");

  await app.submitInstallForm(installForm(key, {
    fields: { replicas: "9", image: "custom/image", verbose: true, apiToken: secret },
  }));
  assert.equal(planRequests, 0, "校验失败仍发送预检");
  assert.match(root.innerHTML, /data-install-error="replicas"[^>]*>请修正：取值超出允许范围（1–3）/);
  assert.ok(root.innerHTML.includes('value="9"'));
  assert.ok(root.innerHTML.includes('value="custom/image"'));
  assert.ok(!root.innerHTML.includes(secret), "校验失败回显了敏感输入");

  await app.submitInstallForm(installForm(key, {
    fields: { replicas: "2", image: "custom/image", verbose: true, apiToken: secret },
  }));
  assert.equal(planRequests, 1);
  const planCall = calls.filter((call) => call.path === "/api/v1/plan-requests").at(-1);
  assert.equal(planCall.method, "POST");
  assert.equal(planCall.headers["X-CSRF-Token"], "csrf-token");
  assert.deepEqual(JSON.parse(planCall.body), {
    objects: [{
      apiVersion: "kos.tsic.top/v1beta1",
      kind: "Application",
      metadata: { name: "demo", namespace: "apps", labels: { "managed-by": "kosd" } },
      spec: {
        definitionRef: "whoami",
        namespace: "apps",
        config: { replicas: 2, image: "custom/image", verbose: true, apiToken: secret },
      },
    }],
  });
  assert.match(root.innerHTML, /data-install-stage="plan"/);
  assert.match(root.innerHTML, /data-install-state="passed"/);
  assert.match(root.innerHTML, /data-install-target-namespace="apps"/);
  assert.ok(root.innerHTML.includes("apps/demo · owner"));
  assert.ok(root.innerHTML.includes("2（整数）"));
  assert.ok(root.innerHTML.includes("custom/image（文本）"));
  assert.ok(root.innerHTML.includes("是（布尔）"));
  assert.ok(root.innerHTML.includes("已设置（不回显）"));
  assert.ok(root.innerHTML.includes("notifications"));
  assert.ok(root.innerHTML.includes("postgres &gt;= 15"));
  assert.ok(root.innerHTML.includes("安装不创建卷"));
  assert.ok(root.innerHTML.includes("Deployment"));
  assert.ok(root.innerHTML.includes("***"), "计划摘要未对敏感值脱敏");
  assert.ok(!root.innerHTML.includes(secret), "计划或确认页回显了敏感值");
  assert.ok(root.innerHTML.includes('data-install-confirm="kos-appstore::whoami"'));

  const beforeConfirm = calls.length;
  await app.handleClick({ target: elementWith({ "data-install-confirm": key }) });
  assert.equal(confirmRequests, 1);
  const confirmCall = calls.slice(beforeConfirm).find((call) => call.path === "/api/v1/resources/Application?namespace=apps");
  assert.ok(confirmCall, "确认没有提交到安装入口");
  assert.equal(confirmCall.method, "POST");
  assert.equal(confirmCall.headers["X-CSRF-Token"], "csrf-token");
  assert.deepEqual(JSON.parse(confirmCall.body).spec.config, {
    replicas: 2,
    image: "custom/image",
    verbose: true,
    apiToken: secret,
  });
  assert.ok(calls.slice(beforeConfirm).some((call) => call.method === "GET" && call.path === "/api/v1/pages/app-center"));
  assert.match(root.innerHTML, /data-install-accepted="true"/);
  assert.ok(root.innerHTML.includes("受理不等于成功"));
  assert.match(root.innerHTML, /data-install-result="pending"/);
  assert.match(root.innerHTML, /data-install-phase="Installing"/);
  assert.ok(root.innerHTML.includes("等待副本就绪"));
  assert.ok(root.innerHTML.includes("尚未读到就绪结果"));
  assert.ok(!root.innerHTML.includes("安装完成：已就绪"), "受理被当成安装成功");
  assert.ok(root.innerHTML.includes('data-install-retry-read="kos-appstore::whoami"'));
  assert.ok(!root.innerHTML.includes(secret), "受理后页面仍带有敏感值");
  assert.equal(app.state.install.manifest, null);
  assert.equal(app.state.install.typedConfig, null);
  assert.ok(!("apiToken" in app.state.install.draft.fields));

  currentPage = appCenterPage({ entries: [entry], installedRows: [readyRow] });
  await waitForHtml(root, (html) => html.includes('data-install-result="ready"'), "安装就绪终态");
  assert.match(root.innerHTML, /data-install-result="ready"/);
  assert.ok(root.innerHTML.includes("安装完成：已就绪"));
  assert.ok(root.innerHTML.includes("1.10.0"));
  assert.ok(!root.innerHTML.includes(secret));
});

test("安装预检被拒或读取失败__显示原因且无确认入口，可重试或返回修改", async () => {
  const key = "kos-appstore::whoami";
  const entry = catalogueEntry();
  let planCalls = 0;
  let failPreflight = false;
  let refuse = true;
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () =>
      reply(200, appCenterPage({ entries: [entry], installedRows: [] })),
    "POST /api/v1/plan-requests": () => {
      planCalls += 1;
      if (failPreflight) {
        return reply(503, { error: { code: "unavailable", message: "计划服务暂不可用", stage: "read" } });
      }
      if (refuse) {
        return reply(200, {
          plan: null,
          refusal: { code: "capabilityUnavailable", message: "缺少运行依赖 compute.gpu" },
        });
      }
      return reply(200, {
        plan: { create: [objectRef("Deployment", "apps", "demo")] },
        refusal: null,
      });
    },
  };
  const { app, root, calls } = startShell({ routes });
  await app.start("app-center");
  const draft = { name: "demo", namespace: "apps", fields: { replicas: "2", image: "custom/image", verbose: false } };
  await app.preflightInstall(key, draft);
  assert.match(root.innerHTML, /data-install-refusal="capabilityUnavailable"/);
  assert.ok(root.innerHTML.includes("缺少运行依赖 compute.gpu"));
  assert.ok(!root.innerHTML.includes("data-install-confirm="), "预检被拒仍提供确认");

  const beforeConfirm = calls.length;
  await app.confirmInstall(key);
  assert.equal(calls.length, beforeConfirm, "预检被拒仍发送写请求");
  assert.match(root.innerHTML, /data-form-failure="install-confirm"/);

  await app.editInstall(key);
  assert.match(root.innerHTML, /data-install-form="kos-appstore::whoami"/);
  assert.ok(root.innerHTML.includes('value="custom/image"'));
  assert.ok(root.innerHTML.includes('value="2"'));

  failPreflight = true;
  refuse = false;
  await app.preflightInstall(key, draft);
  assert.equal(planCalls, 2);
  assert.match(root.innerHTML, /data-install-stage="preflight-failed"/);
  assert.ok(root.innerHTML.includes("计划服务暂不可用"));
  assert.ok(root.innerHTML.includes('data-install-retry-preflight="kos-appstore::whoami"'));
  assert.ok(!root.innerHTML.includes("data-install-confirm="));

  failPreflight = false;
  await app.retryPreflightInstall(key);
  assert.equal(planCalls, 3);
  assert.match(root.innerHTML, /data-install-stage="plan"/);
  assert.ok(root.innerHTML.includes('data-install-confirm="kos-appstore::whoami"'));

  await app.cancelInstall(key);
  assert.ok(!root.innerHTML.includes("data-install-plan"));
  assert.match(root.innerHTML, /data-install-form="kos-appstore::whoami"/);
});

test("安装确认被拒__就地显示原因并保留计划，重试后读回失败结果与条件", async () => {
  const key = "kos-appstore::whoami";
  const entry = catalogueEntry();
  let deny = true;
  let currentPage = appCenterPage({ entries: [entry], installedRows: [] });
  const failedRow = installRow("Failed", "Degraded", [
    { type: "Sync", status: "True", reason: "ImagePullBackOff", message: "镜像拉取失败：请检查镜像地址与仓库凭据" },
  ]);
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => reply(200, currentPage),
    "POST /api/v1/plan-requests": () =>
      reply(200, { plan: { create: [objectRef("Deployment", "apps", "demo")] }, refusal: null }),
    "POST /api/v1/resources/Application?namespace=apps": () => {
      if (deny) {
        return reply(403, { error: { code: "permission_denied", message: "当前会话无权安装该应用", stage: "authorize" } });
      }
      currentPage = appCenterPage({ entries: [entry], installedRows: [failedRow] });
      return reply(202, { accepted: true, ref: objectRef("Application", "apps", "demo") });
    },
  };
  const { app, root, calls } = startShell({ routes, installPollMs: 20 });
  await app.start("app-center");
  await app.preflightInstall(key, { name: "demo", namespace: "apps", fields: { replicas: "2", image: "custom/image", verbose: false } });

  const beforeDenied = calls.length;
  await app.handleClick({ target: elementWith({ "data-install-confirm": key }) });
  assert.match(root.innerHTML, /data-form-failure="install-confirm" data-code="permission_denied"/);
  assert.ok(root.innerHTML.includes("当前会话无权安装该应用"));
  assert.ok(!calls.slice(beforeDenied).some((call) => call.method === "GET" && call.path === "/api/v1/pages/app-center"), "被拒的确认仍重读页面");
  assert.ok(root.innerHTML.includes('data-install-confirm="kos-appstore::whoami"'), "确认被拒后未保留确认入口");
  assert.ok(root.innerHTML.includes('data-install-plan="true"'), "确认被拒后丢失预检计划");

  deny = false;
  const beforeAccepted = calls.length;
  await app.handleClick({ target: elementWith({ "data-install-confirm": key }) });
  assert.ok(calls.slice(beforeAccepted).some((call) => call.method === "GET" && call.path === "/api/v1/pages/app-center"));
  assert.match(root.innerHTML, /data-install-result="failed"/);
  assert.match(root.innerHTML, /data-install-phase="Failed"/);
  assert.ok(root.innerHTML.includes("安装失败"));
  assert.ok(root.innerHTML.includes("镜像拉取失败：请检查镜像地址与仓库凭据"));
  assert.ok(root.innerHTML.includes('data-condition-type="Sync"'));
  assert.ok(!root.innerHTML.includes('data-install-retry-read="kos-appstore::whoami"'), "失败终态仍提供进度轮询");
});

test("安装结果读取失败__显示可操作原因并可从重试读回就绪", async () => {
  const key = "kos-appstore::whoami";
  const entry = catalogueEntry();
  let pageReads = 0;
  let failRead = true;
  const initialPage = appCenterPage({ entries: [entry], installedRows: [] });
  const readyPage = appCenterPage({
    entries: [entry],
    installedRows: [installRow("Ready", "Healthy")],
  });
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () => {
      pageReads += 1;
      if (pageReads === 1) return reply(200, initialPage);
      if (failRead) return reply(503, { error: { code: "unavailable", message: "页面读取暂不可用", stage: "read" } });
      return reply(200, readyPage);
    },
    "POST /api/v1/plan-requests": () => reply(200, { plan: {}, refusal: null }),
    "POST /api/v1/resources/Application?namespace=apps": () =>
      reply(202, { accepted: true, ref: objectRef("Application", "apps", "demo") }),
  };
  const { app, root, calls } = startShell({ routes, installPollMs: 20 });
  await app.start("app-center");
  await app.preflightInstall(key, { name: "demo", namespace: "apps", fields: { replicas: "2", image: "custom/image", verbose: false } });
  await app.handleClick({ target: elementWith({ "data-install-confirm": key }) });
  assert.match(root.innerHTML, /data-install-result="read-failed"/);
  assert.match(root.innerHTML, /data-code="unavailable"/);
  assert.ok(root.innerHTML.includes("页面读取暂不可用"));
  assert.ok(root.innerHTML.includes('data-install-retry-read="kos-appstore::whoami"'));
  assert.ok(!root.innerHTML.includes("安装完成：已就绪"));

  failRead = false;
  const beforeRetry = calls.length;
  await app.handleClick({ target: elementWith({ "data-install-retry-read": key }) });
  assert.equal(
    calls.slice(beforeRetry).filter((call) => call.method === "GET" && call.path === "/api/v1/pages/app-center").length,
    1,
    "重试没有重新读取一次页面",
  );
  assert.match(root.innerHTML, /data-install-result="ready"/);
  assert.ok(root.innerHTML.includes("安装完成：已就绪"));
});

test("安装表单输入__刷新后保留尚未提交的非敏感输入", async () => {
  const key = "kos-appstore::whoami";
  const entry = catalogueEntry();
  const routes = {
    ...routesFor({ pages: appCenterRegistry }),
    "GET /api/v1/pages/app-center": () =>
      reply(200, appCenterPage({ entries: [entry], installedRows: [] })),
  };
  const { app, root, sources } = startShell({ routes });
  await app.start("app-center");
  const target = (field, value) => ({
    value,
    checked: false,
    type: "text",
    closest: (selector) =>
      selector === "[data-install-form]"
        ? { getAttribute: (attribute) => (attribute === "data-install-form" ? key : null) }
        : null,
    getAttribute: (attribute) => {
      if (attribute === "data-install-field") return field;
      if (attribute === "data-install-control") return "text";
      return null;
    },
  });
  app.handleInput({ target: target("image", "custom/image") });
  app.handleInput({ target: target("replicas", "2") });
  sources[0].emit("events", { observedAt: "2026-12-16T19:20:00Z", window: "1h", events: [] });
  await waitForHtml(root, (html) => html.includes('value="custom/image"'), "刷新后的表单值");
  assert.ok(root.innerHTML.includes('value="2"'));
  assert.deepEqual(app.state.install.draft.fields, { image: "custom/image", replicas: "2" });
});

test("终端输出帧原地更新，保留未提交草稿、焦点与光标", async () => {
  const START = Date.parse("2026-03-01T12:00:00Z");
  const view = (overrides = {}) => ({
    sessionId: "s1",
    targetType: "node",
    targetId: "node-1",
    targetUid: "uid-node-1",
    namespace: "",
    container: "",
    executionIdentity: "root@node",
    state: "connecting",
    expiresAt: new Date(START + 5 * 60 * 1000).toISOString(),
    idleTimeoutMinutes: 10,
    limits: { account: 3, target: 2 },
    usage: { account: 1, target: 1 },
    ...overrides,
  });
  const page = {
    id: "terminal",
    title: "终端",
    location: "desktop",
    requiredRole: "Member",
    presentation: "terminal-v1",
    sources: ["computed", "object", "read", "database"],
    items: [
      {
        id: "target-types",
        label: "目标类型",
        source: "computed",
        value: {
          node: { available: true, identity: "root@node", requiredRole: "Owner" },
          pod: { available: true, requiredRole: "Member" },
        },
      },
      {
        id: "node-targets",
        label: "节点",
        source: "object",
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
        label: "Pod",
        source: "object",
        value: { items: [], reason: "", empty: "无可连接目标" },
      },
      { id: "session-state", label: "会话状态", source: "read", value: { sessions: [], rule: "" } },
      { id: "session-audit", label: "会话审计", source: "database", value: { sessions: [], rule: "" } },
    ],
    actions: [],
  };
  const doc = { activeElement: null, documentElement: { setAttribute() {} } };
  const input = {
    value: "",
    selectionStart: 0,
    selectionEnd: 0,
    getAttribute: (name) => (name === "data-terminal-input" ? "" : null),
    focus() {
      doc.activeElement = input;
    },
    setSelectionRange(start, end) {
      input.selectionStart = start;
      input.selectionEnd = end;
    },
  };
  const output = { textContent: "", scrollTop: 0, scrollHeight: 80 };
  let html = "";
  let renders = 0;
  const root = {
    get innerHTML() {
      return html;
    },
    set innerHTML(value) {
      html = String(value);
      renders += 1;
    },
    querySelector(selector) {
      if (selector === "[data-terminal-input]") return html.includes("data-terminal-input") ? input : null;
      if (selector === "[data-terminal-output]") return html.includes("data-terminal-output") ? output : null;
      return null;
    },
  };
  const chunks = [];
  let pending = null;
  const encoder = new TextEncoder();
  const stream = {
    push(text) {
      chunks.push(text);
      if (pending) {
        const { resolve } = pending;
        pending = null;
        resolve({ done: false, value: encoder.encode(chunks.shift()) });
      }
    },
    body: {
      getReader() {
        return {
          read() {
            if (chunks.length > 0) return Promise.resolve({ done: false, value: encoder.encode(chunks.shift()) });
            return new Promise((resolve) => {
              pending = { resolve };
            });
          },
          cancel() {
            return Promise.resolve();
          },
        };
      },
      cancel() {
        return Promise.resolve();
      },
    },
  };
  let nextTimer = 1;
  const clock = {
    now: () => START,
    setTimeout: () => nextTimer++,
    clearTimeout() {},
  };
  const calls = [];
  const api = {
    async get(path) {
      calls.push({ method: "GET", path });
      if (path === "/api/v1/pages/terminal") return page;
      if (path === "/api/v1/desktop") return { items: [] };
      throw new Error(`unexpected GET ${path}`);
    },
    async write(method, path, body, headers) {
      calls.push({ method, path, body, headers });
      if (path === "/api/v1/terminal/sessions") return { sessionId: "s1", token: "tok", view: view() };
      throw new Error(`unexpected write ${method} ${path}`);
    },
    async raw(method, path, options = {}) {
      calls.push({ method, path, options });
      if (path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
        return {
          ok: true,
          status: 200,
          headers: { get: (name) => (name.toLowerCase() === "content-type" ? "application/x-ndjson" : null) },
          body: stream.body,
          text: async () => "",
        };
      }
      throw new Error(`unexpected raw ${method} ${path}`);
    },
  };
  const app = createApp({
    api,
    root,
    storage: memoryStorage(),
    EventSource: fakeEventSource().EventSource,
    document: doc,
    terminalClock: clock,
  });
  app.state.session = ownerSession;
  app.state.registry = {
    items: [{ id: "terminal", title: "终端", location: "desktop", sources: page.sources, items: [], actions: [] }],
  };
  const flush = async () => {
    for (let index = 0; index < 20; index += 1) await Promise.resolve();
  };
  await app.navigate("terminal");
  await app.handleClick({ target: elementWith({ "data-terminal-type": "node" }) });
  await app.handleClick({ target: elementWith({ "data-terminal-node": "0" }) });
  await app.handleClick({ target: elementWith({ "data-terminal-confirm": "true" }) });
  await flush();
  assert.ok(
    calls.some((call) => call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")),
    "会话没有进入 NDJSON 接入",
  );
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: view({ state: "connected" }) })}\n`);
  await flush();
  assert.ok(html.includes("data-terminal-output"), "connected 首帧后没有渲染终端输出区域");

  doc.activeElement = input;
  input.value = "half typed";
  input.selectionStart = 2;
  input.selectionEnd = 5;
  const rendersBefore = renders;
  stream.push(`${JSON.stringify({ type: "output", sessionId: "s1", data: Buffer.from("hello").toString("base64") })}\n`);
  await flush();
  assert.equal(renders, rendersBefore, "输出帧触发了整页重渲染");
  assert.equal(doc.activeElement, input, "输出帧丢失输入焦点");
  assert.equal(input.value, "half typed", "输出帧丢失未提交草稿");
  assert.equal(input.selectionStart, 2, "输出帧丢失选区起点");
  assert.equal(input.selectionEnd, 5, "输出帧丢失选区终点");
  assert.equal(output.textContent, "hello", "输出帧没有写入输出节点");

  await app.handleClick({ target: elementWith({ "data-command": "tray" }) });
  assert.ok(renders > rendersBefore, "无关面板操作没有重渲染");
  assert.equal(doc.activeElement, input, "重渲染后焦点没有回到终端输入");
  assert.equal(input.value, "half typed", "重渲染后未提交草稿丢失");
  assert.equal(input.selectionStart, 2, "重渲染后选区起点丢失");
  assert.equal(input.selectionEnd, 5, "重渲染后选区终点丢失");
});
