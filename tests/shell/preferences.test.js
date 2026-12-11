// The dock and launcher layouts are account preferences (DASH-C-27): the shell
// reads them from the front and writes back only the stored fields.

import assert from "node:assert/strict";
import test from "node:test";

import {
  DESKTOP_LAYOUT_PATH,
  DOCK_LAYOUT_PATH,
  DOCK_PATH,
  LAUNCHER_LAYOUT_PATH,
  LAUNCHER_PATH,
  WINDOW_LAYOUT_PATH,
  dockLayoutOf,
  encodeWindowLayout,
  launcherLayoutOf,
  readDock,
  readLauncher,
  readWindowLayout,
  saveDock,
  saveLauncher,
  saveWindowLayout,
  windowLayoutQuery,
  withAutoHide,
  withDockPosition,
  withPinned,
  withSort,
} from "../../pkg/bff/assets/shell/preferences.js";

// recorder answers reads and writes and records the calls in order.
function recorder(reads = {}) {
  const calls = [];
  return {
    calls,
    get: async (path) => {
      calls.push({ method: "GET", path });
      return reads[path] ?? {};
    },
    write: async (method, path, body) => {
      calls.push({ method, path, body });
      return {};
    },
  };
}

test("dock 布局只保留存储字段，派生应用列表与标记不写回", () => {
  const view = {
    schemaVersion: 2,
    position: "left",
    autoHide: 1,
    pinned: ["files"],
    applications: ["files", "notes"],
    isStored: true,
  };
  assert.deepEqual(dockLayoutOf(view), {
    schemaVersion: 2,
    position: "left",
    autoHide: true,
    pinned: ["files"],
  });
  assert.deepEqual(dockLayoutOf(null), {
    schemaVersion: 1,
    position: "bottom",
    autoHide: false,
    pinned: [],
  });
  const copied = dockLayoutOf(view);
  copied.pinned.push("notes");
  assert.deepEqual(view.pinned, ["files"]);
});

test("launcher 布局只保留存储字段并提供默认值", () => {
  assert.deepEqual(launcherLayoutOf({ schemaVersion: 3, sort: "category", categories: ["media"] }), {
    schemaVersion: 3,
    sort: "category",
    categories: ["media"],
  });
  assert.deepEqual(launcherLayoutOf({}), { schemaVersion: 1, sort: "name", categories: [] });
});

test("布局修改函数返回新对象且不改原值", () => {
  const dock = { position: "bottom", autoHide: false, pinned: ["files", "notes"] };
  assert.deepEqual(withPinned(dock, "files", false), { ...dock, pinned: ["notes"] });
  assert.deepEqual(withPinned(dock, "media", true), { ...dock, pinned: ["files", "notes", "media"] });
  assert.deepEqual(withDockPosition(dock, "right"), { ...dock, position: "right" });
  assert.deepEqual(withAutoHide(dock, true), { ...dock, autoHide: true });
  assert.deepEqual(dock, { position: "bottom", autoHide: false, pinned: ["files", "notes"] });

  const launcher = { sort: "name", categories: ["media"] };
  assert.deepEqual(withSort(launcher, "category"), { sort: "category", categories: ["media"] });
});

test("窗口布局查询报告视口与完整显示集，缺视口时仍声明显示集", () => {
  assert.equal(windowLayoutQuery({ width: 1440, height: 900 }), "?viewport=1440x900&display=");
  assert.equal(windowLayoutQuery({ width: 0, height: 900 }), "?display=");
  assert.equal(windowLayoutQuery(null), "?display=");
});

test("窗口布局编码只保留版本与记录", () => {
  assert.equal(
    encodeWindowLayout({ schemaVersion: 1, records: [{ id: "window-1" }], extra: true }),
    '{"schemaVersion":1,"records":[{"id":"window-1"}]}',
  );
  assert.equal(encodeWindowLayout(null), '{"schemaVersion":null,"records":[]}');
});

test("读取窗口布局带上浏览器视口，保存写回编码后的值", async () => {
  const api = recorder({ [DESKTOP_LAYOUT_PATH + "?viewport=800x600&display="]: { records: [] } });
  assert.deepEqual(await readWindowLayout(api, { viewport: { width: 800, height: 600 } }), { records: [] });
  assert.deepEqual(api.calls[0], { method: "GET", path: DESKTOP_LAYOUT_PATH + "?viewport=800x600&display=" });

  await saveWindowLayout(api, { schemaVersion: 1, records: [{ id: "window-1" }] });
  assert.deepEqual(api.calls[1], {
    method: "PUT",
    path: WINDOW_LAYOUT_PATH,
    body: { value: '{"schemaVersion":1,"records":[{"id":"window-1"}]}' },
  });
});

test("dock 与 launcher 读取各自的前端路由", async () => {
  const api = recorder({ [DOCK_PATH]: { applications: [] }, [LAUNCHER_PATH]: { applications: [] } });
  assert.deepEqual(await readDock(api), { applications: [] });
  assert.deepEqual(await readLauncher(api), { applications: [] });
  assert.deepEqual(api.calls, [
    { method: "GET", path: DOCK_PATH },
    { method: "GET", path: LAUNCHER_PATH },
  ]);
});

test("保存 dock 与 launcher 先写偏好再读回，界面以后读为准", async () => {
  const readBack = { applications: ["files"] };
  const api = recorder({ [DOCK_PATH]: readBack, [LAUNCHER_PATH]: readBack });
  const layer = { position: "left", pinned: [] };
  const listing = { sort: "category", categories: [] };

  assert.deepEqual(await saveDock(api, layer), readBack);
  assert.deepEqual(await saveLauncher(api, listing), readBack);

  assert.deepEqual(api.calls, [
    { method: "PUT", path: DOCK_LAYOUT_PATH, body: { value: JSON.stringify(layer) } },
    { method: "GET", path: DOCK_PATH },
    { method: "PUT", path: LAUNCHER_LAYOUT_PATH, body: { value: JSON.stringify(listing) } },
    { method: "GET", path: LAUNCHER_PATH },
  ]);
});
