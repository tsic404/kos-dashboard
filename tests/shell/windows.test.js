// The window session client: every operation adopts the front's answer as the
// whole session, and the client keeps no second source of truth (DASH-C-74).

import assert from "node:assert/strict";
import test from "node:test";

import { Failure } from "../../pkg/bff/assets/shell/api.js";
import {
  addressOf,
  createWindowSession,
  emptySession,
  taskbarOf,
  windowById,
  windowsOf,
} from "../../pkg/bff/assets/shell/windows.js";

// recorder answers the reads and writes a case drives and records what the
// client sent, so each route and body can be checked.
function recorder({ read = {}, write = null } = {}) {
  const calls = [];
  return {
    calls,
    get: async (path) => {
      calls.push({ method: "GET", path });
      return read[path] ?? {};
    },
    write: async (method, path, body) => {
      calls.push({ method, path, body });
      return write ? write(method, path, body) : {};
    },
  };
}

test("空会话给出来自前端的默认工作区、任务栏与地址", () => {
  assert.deepEqual(emptySession(), {
    windows: [],
    workspaces: ["main"],
    currentWorkspace: "main",
    taskbar: [],
    address: "",
    appInstances: {},
  });
});

test("窗口查询跳过没有标识的条目，任务栏只列当前工作区的活动窗口", () => {
  const session = {
    windows: [{ id: "window-1" }, { application: "files" }, null],
    currentWorkspace: "main",
    taskbar: [
      { id: "window-1", workspace: "main", state: "normal" },
      { id: "window-2", workspace: "other", state: "normal" },
      { id: "window-3", workspace: "main", state: "error" },
      { id: "window-4", workspace: "main", state: "minimized" },
      null,
    ],
    address: "/apps/files",
  };
  assert.deepEqual(windowsOf(session), [{ id: "window-1" }]);
  assert.deepEqual(windowsOf(null), []);
  assert.deepEqual(windowById(session, "window-1"), { id: "window-1" });
  assert.equal(windowById(session, "missing"), null);
  assert.deepEqual(taskbarOf(session).map((window) => window.id), ["window-1", "window-4"]);
  assert.equal(taskbarOf({ currentWorkspace: "main" }).length, 0);
  assert.equal(addressOf(session), "/apps/files");
  assert.equal(addressOf({}), "");
});

test("加载会话采用前端回答的整个会话", async () => {
  const answer = { windows: [{ id: "window-1" }], currentWorkspace: "work", address: "/apps/files" };
  const api = recorder({ read: { "/api/v1/desktop/windows": answer } });
  const layer = createWindowSession({ api });

  const loaded = await layer.load();

  assert.deepEqual(loaded, { ...emptySession(), ...answer });
  assert.deepEqual(layer.current(), loaded);
  assert.deepEqual(api.calls, [{ method: "GET", path: "/api/v1/desktop/windows" }]);
});

test("打开窗口只发送调用方给出的深链、工作区与显示", async () => {
  const api = recorder({
    read: {},
    write: (method, path, body) => ({ windows: [{ id: "window-1", body }] }),
  });
  const layer = createWindowSession({ api });

  await layer.open("files", { path: "/files/notes", workspace: "work", display: "display-2" });
  await layer.open("files");

  assert.deepEqual(api.calls[0], {
    method: "POST",
    path: "/api/v1/desktop/windows",
    body: { app: "files", path: "/files/notes", workspace: "work", display: "display-2" },
  });
  assert.deepEqual(api.calls[1], {
    method: "POST",
    path: "/api/v1/desktop/windows",
    body: { app: "files" },
  });
  assert.equal(layer.current().windows.length, 1);
});

test("深链先解析应用；没有应用声明时拒绝且不发建窗请求", async () => {
  const resolved = { app: "files" };
  const api = recorder({
    read: { "/api/v1/deep-links?path=%2Ffiles%2Fnotes": resolved },
    write: () => ({ windows: [{ id: "window-1" }] }),
  });
  const layer = createWindowSession({ api });

  await layer.openDeepLink("/files/notes", { workspace: "work" });

  assert.deepEqual(api.calls[0], { method: "GET", path: "/api/v1/deep-links?path=%2Ffiles%2Fnotes" });
  assert.deepEqual(api.calls[1].body, { app: "files", workspace: "work", path: "/files/notes" });

  const missing = createWindowSession({ api: recorder({ read: {} }) });
  await assert.rejects(
    () => missing.openDeepLink("/missing"),
    (failure) => failure instanceof Failure && failure.status === 404,
  );
});

test("聚焦、状态迁移与吸附都把整份回答作为会话", async () => {
  const api = recorder({
    write: (method, path) => ({ windows: [], address: path }),
  });
  const layer = createWindowSession({ api });

  await layer.focus("window/1");
  await layer.setState("window-1", "snapped", { edge: "left", viewport: { width: 800, height: 600 } });
  await layer.minimize("window-1");
  await layer.restore("window-1");
  await layer.maximize("window-1");
  await layer.fullscreen("window-1");
  await layer.snap("window-1", "right", { width: 800, height: 600 });

  assert.deepEqual(api.calls[0], {
    method: "POST",
    path: "/api/v1/desktop/windows/window%2F1/focus",
    body: undefined,
  });
  assert.deepEqual(api.calls[1].body, {
    state: "snapped",
    edge: "left",
    viewport: { width: 800, height: 600 },
  });
  assert.deepEqual(
    api.calls.slice(2).map((call) => call.body),
    [
      { state: "minimized" },
      { state: "normal" },
      { state: "maximized" },
      { state: "fullscreen" },
      { state: "snapped", edge: "right", viewport: { width: 800, height: 600 } },
    ],
  );
  assert.equal(api.calls[1].path, "/api/v1/desktop/windows/window-1/state");
});

test("边界、固定、工作区、未保存、心跳、崩溃与重启各走自己的路由", async () => {
  const api = recorder({ write: () => ({ windows: [] }) });
  const layer = createWindowSession({ api });
  const bounds = { x: 1, y: 2, width: 800, height: 600 };

  await layer.setBounds("window-1", bounds);
  await layer.setPinned("window-1", true);
  await layer.moveToWorkspace("window-1", "work");
  await layer.markUnsaved("window-1", true);
  await layer.heartbeat("window-1");
  await layer.crash("window-1", "renderer exited");
  await layer.restart("window-1");

  assert.deepEqual(api.calls.map((call) => [call.method, call.path, call.body]), [
    ["PUT", "/api/v1/desktop/windows/window-1/bounds", bounds],
    ["PUT", "/api/v1/desktop/windows/window-1/pinned", { pinned: true }],
    ["PUT", "/api/v1/desktop/windows/window-1/workspace", { workspace: "work" }],
    ["PUT", "/api/v1/desktop/windows/window-1/unsaved", { unsaved: true }],
    ["POST", "/api/v1/desktop/windows/window-1/heartbeat", undefined],
    ["POST", "/api/v1/desktop/windows/window-1/crash", { reason: "renderer exited" }],
    ["POST", "/api/v1/desktop/windows/window-1/restart", undefined],
  ]);
});

test("关闭采用前端回答；未保存的否决保留会话而不当作失败", async () => {
  const adopted = { windows: [{ id: "window-1" }] };
  const api = recorder({
    write: (method) => {
      if (method === "DELETE") return { windows: [] };
      throw new Error("unexpected write");
    },
  });
  const layer = createWindowSession({ api });
  const closed = await layer.close("window-1");
  assert.deepEqual(closed, { vetoed: false, session: { ...emptySession(), windows: [] } });

  const vetoed = createWindowSession({
    api: recorder({
      write: () => {
        throw new Failure(409, { error: { code: "close_vetoed", message: "尚未保存" } });
      },
    }),
  });
  const veto = await vetoed.close("window-1");
  assert.equal(veto.vetoed, true);
  assert.deepEqual(veto.session, emptySession());
  assert.equal(adopted.windows.length, 1);
});

test("关闭的其他失败原样抛出", async () => {
  const layer = createWindowSession({
    api: recorder({
      write: () => {
        throw new Failure(500, { error: { code: "internal", message: "控制面失败" } });
      },
    }),
  });
  await assert.rejects(
    () => layer.close("window-1"),
    (failure) => failure instanceof Failure && failure.status === 500,
  );
});

test("切换工作区发送目标工作区并采用回答", async () => {
  const api = recorder({ write: () => ({ currentWorkspace: "work", workspaces: ["main", "work"] }) });
  const layer = createWindowSession({ api });

  await layer.switchWorkspace("work");

  assert.deepEqual(api.calls[0], {
    method: "POST",
    path: "/api/v1/desktop/workspaces",
    body: { workspace: "work" },
  });
  assert.equal(layer.current().currentWorkspace, "work");
});

test("地址同步只在路径确实变化时改浏览器历史", async () => {
  const api = recorder({ read: { "/api/v1/desktop/windows": { address: "/apps/files" } } });
  const layer = createWindowSession({ api });
  await layer.load();

  const pushed = [];
  const history = { pushState: (state, title, path) => pushed.push({ state, path }) };

  assert.equal(layer.syncAddress({ pathname: "/apps/files", search: "" }, history), "/apps/files");
  assert.deepEqual(pushed, []);

  assert.equal(layer.syncAddress({ pathname: "/", search: "?x=1" }, history), "/apps/files");
  assert.deepEqual(pushed, [{ state: { kosAddress: "/apps/files" }, path: "/apps/files" }]);

  assert.equal(layer.syncAddress(null, history), "/apps/files");
  assert.equal(layer.syncAddress({ pathname: "/" }, {}), "/apps/files");
});
