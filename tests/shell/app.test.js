import assert from "node:assert/strict";
import test from "node:test";

import { createApi } from "../../pkg/bff/assets/shell/api.js";
import { changesPath, createApp } from "../../pkg/bff/assets/shell/app.js";
import { desktopPage, installedActions, installedPage, instanceRow, registry } from "./fixtures.js";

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

function startShell({ routes, storage = memoryStorage() }) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const root = { innerHTML: "" };
  const { EventSource, sources } = fakeEventSource();
  const app = createApp({ api, root, storage, EventSource });
  return { app, root, calls, sources };
}

function routesFor({ pages = registryWithReports, session = () => reply(200, ownerSession), page = () => desktopPage } = {}) {
  return {
    "GET /api/v1/auth/session": session,
    "GET /api/v1/pages": () => reply(200, pages),
    "GET /api/v1/desktop": () => reply(200, page()),
    "GET /api/v1/pages/appstore": () => reply(200, appstorePage),
    "GET /api/v1/pages/reports": () => reply(200, reportsPage),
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
