// Signed application icons stay usable in a long session with no event-stream
// frame: the shell renews the signed application list before its first address
// expires, and opening the launcher re-reads the list before showing a lazy icon
// (DASH-C-30, KOSD-C-73).

import assert from "node:assert/strict";
import test from "node:test";

import { createApi } from "../../pkg/bff/assets/shell/api.js";
import { createApp } from "../../pkg/bff/assets/shell/app.js";
import {
  desktopPage,
  dockView,
  launcherView,
  notesApp,
  registry,
} from "./fixtures.js";
import {
  elementWith,
  fakeEventSource,
  fakeFetch,
  memoryStorage,
  reply,
} from "./harness.js";

// signedNotes returns a notes entry carrying one signed address for the given
// expiry and signature.
function signedNotes(exp, signature) {
  const iconAddress = notesApp.iconAddress.replace(/kos-exp=\d+&kos-sig=[^"]*/, `kos-exp=${exp}&kos-sig=${signature}`);
  return { ...notesApp, iconAddress };
}

// routesFor answers the shell's reads with the notes application's icon list.
function routesFor({ apps, session = () => reply(200, { username: "owner", role: "Owner" }) }) {
  const { fetch, calls } = fakeFetch({
    "GET /api/v1/auth/session": session,
    "GET /api/v1/pages": () => reply(200, registry),
    "GET /api/v1/desktop": () => reply(200, desktopPage),
    "GET /api/v1/apps": () => (typeof apps === "function" ? apps() : reply(200, { items: [apps], notReady: [] })),
    "GET /api/v1/dock": () => reply(200, dockView),
    "GET /api/v1/launcher": () => reply(200, launcherView),
    "GET /api/v1/desktop/windows": () => reply(200, {
      windows: [],
      workspaces: ["main"],
      currentWorkspace: "main",
      taskbar: [],
      address: "",
      appInstances: {},
    }),
  });
  const api = createApi({ fetch, document: { cookie: "session=test" } });
  const root = { innerHTML: "" };
  const { EventSource, sources } = fakeEventSource();
  const app = createApp({
    api,
    root,
    storage: memoryStorage(),
    EventSource,
    location: { pathname: "/", origin: "https://console.example.test" },
  });
  return { app, root, calls, sources };
}

async function flush() {
  await new Promise((resolve) => setImmediate(resolve));
}

test("无事件跨过签名有效期后自动续签并替换界面里的图标地址", async (t) => {
  const now = 1800000000000;
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now });
  let reads = 0;
  const { app, root, calls, sources } = routesFor({
    apps: () => {
      reads += 1;
      const exp = now / 1000 + reads * 600;
      return reply(200, { items: [signedNotes(exp, `signature-${reads}`)], notReady: [] });
    },
  });

  await app.start();
  assert.match(root.innerHTML, /kos-sig=signature-1/, "首次加载没有使用首份签名地址");
  assert.equal(sources.length, 1, "没有订阅事件流");
  assert.equal(reads, 1);

  t.mock.timers.tick(480 * 1000);
  await flush();
  await flush();

  assert.equal(reads, 2, "有效期前没有重新读取应用列表");
  assert.match(root.innerHTML, /kos-sig=signature-2/, "续签后的地址没有进入界面");
  assert.ok(!root.innerHTML.includes("kos-sig=signature-1"), "界面仍保留过期地址");
  assert.ok(
    calls.filter((call) => call.path === "/api/v1/apps").length === 2,
    "续签没有走应用列表读取",
  );
});

test("打开启动器先重新读取应用列表再显示，不渲染旧签名地址", async () => {
  let release = null;
  const pending = new Promise((resolve) => {
    release = resolve;
  });
  let reads = 0;
  const { app, root, calls } = routesFor({
    apps: async () => {
      reads += 1;
      if (reads === 1) return reply(200, { items: [signedNotes(1, "expired")], notReady: [] });
      await pending;
      return reply(200, { items: [signedNotes(4102444800, "fresh")], notReady: [] });
    },
  });

  await app.start();
  assert.ok(!root.innerHTML.includes("kos-sig=expired"), "初始渲染就加载了已过期地址");
  assert.match(root.innerHTML, /class="app-icon app-icon-text/);
  const opening = app.handleClick({ target: elementWith({ "data-action": "launcher" }) });
  await flush();
  assert.equal(reads, 2, "打开启动器没有先读取应用列表");
  assert.match(root.innerHTML, /data-open="false" hidden/, "续签完成前就显示了启动器");

  release();
  await opening;
  assert.match(root.innerHTML, /data-open="true"/, "启动器没有打开");
  assert.match(root.innerHTML, /kos-sig=fresh/, "启动器使用了续签后的地址");
  assert.ok(!root.innerHTML.includes("kos-sig=expired"), "启动器仍渲染旧签名地址");
  assert.equal(calls.filter((call) => call.path === "/api/v1/apps").length, 2);
});

test("清单读取失败时移除过期图标，恢复后使用新签名", async (t) => {
  const now = 1800000000000;
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now });
  let reads = 0;
  const stale = signedNotes(now / 1000 + 1, "stale");
  const { app, root, calls } = routesFor({
    apps: () => {
      reads += 1;
      if (reads === 1) return reply(200, { items: [stale], notReady: [] });
      if (reads < 4) return reply(503, { error: { code: "unavailable", message: "清单暂不可用" } });
      return reply(200, { items: [signedNotes(now / 1000 + 600, "fresh")], notReady: [] });
    },
  });

  await app.start();
  assert.match(root.innerHTML, /kos-sig=stale/, "首份签名地址没有进入界面");

  t.mock.timers.tick(750);
  await flush();
  await flush();
  assert.equal(reads, 2, "有效期前没有填写续签读取");
  assert.match(root.innerHTML, /kos-sig=stale/, "未过期的地址在失败回退时被丢弃");

  t.mock.timers.tick(30000);
  await flush();
  await flush();
  assert.equal(reads, 3, "清单失败后没有安排重试");
  assert.ok(!root.innerHTML.includes("kos-sig=stale"), "清单失败后仍渲染已过期地址");
  assert.ok(!root.innerHTML.includes("src=\"https://notes.apps.example.test/app-assets/"), "过期地址仍在 img 中");
  assert.match(root.innerHTML, /class="app-icon app-icon-text/, "过期地址没有回退为文字图标");

  t.mock.timers.tick(30000);
  await flush();
  await flush();
  assert.equal(reads, 4, "恢复后没有再次读取清单");
  assert.match(root.innerHTML, /kos-sig=fresh/, "恢复后没有用新签名渲染图标");
  assert.ok(!root.innerHTML.includes("kos-sig=stale"), "恢复后仍保留旧签名地址");
  assert.equal(calls.filter((call) => call.path === "/api/v1/apps").length, 4);
});

test("清单读取过慢时不无限期拦住启动器，迟到答复仍更新界面", async (t) => {
  const now = 1800000000000;
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now });
  let release = null;
  const pending = new Promise((resolve) => {
    release = resolve;
  });
  let reads = 0;
  const { app, root, calls } = routesFor({
    apps: async () => {
      reads += 1;
      if (reads === 1) return reply(200, { items: [signedNotes(now / 1000 + 1, "initial")], notReady: [] });
      await pending;
      return reply(200, { items: [signedNotes(now / 1000 + 601, "late")], notReady: [] });
    },
  });

  await app.start();
  assert.match(root.innerHTML, /kos-sig=initial/);
  const opening = app.handleClick({ target: elementWith({ "data-action": "launcher" }) });
  await flush();
  assert.equal(reads, 2, "打开启动器没有读取应用列表");
  assert.match(root.innerHTML, /data-open="false" hidden/, "慢请求期间启动器提前显示了");

  t.mock.timers.tick(1500);
  await flush();
  await opening;
  assert.match(root.innerHTML, /data-open="true"/, "慢请求无限期拦住了启动器");
  assert.ok(!root.innerHTML.includes("kos-sig=initial"), "超时打开时仍渲染已过期地址");
  assert.match(root.innerHTML, /class="app-icon app-icon-text/, "超时打开时没有回退为文字图标");

  release();
  await flush();
  await flush();
  assert.match(root.innerHTML, /kos-sig=late/, "迟到的清单答复没有更新界面");
  assert.match(root.innerHTML, /data-open="true"/, "迟到答复后启动器被关闭");
  assert.equal(calls.filter((call) => call.path === "/api/v1/apps").length, 2, "慢请求被重复发出");
});
