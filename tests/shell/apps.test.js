// The installed application list the dock and launcher render: an answer's
// entries, its refusals, the entry origin, the icon rule and the live-window
// counts (DASH-C-30, KOSD-C-73, DASH-C-74).

import assert from "node:assert/strict";
import test from "node:test";

import {
  appOrigin,
  appsOf,
  findApp,
  iconURL,
  refusalsOf,
  windowCounts,
} from "../../pkg/bff/assets/shell/apps.js";

test("应用列表只保留有标识的条目，拒绝项原样给出", () => {
  const answer = {
    items: [{ id: "files" }, { id: "" }, { name: "no-id" }, null, { id: "notes" }],
    notReady: [{ name: "broken", reason: "缺必填项" }],
  };
  assert.deepEqual(appsOf(answer), [{ id: "files" }, { id: "notes" }]);
  assert.deepEqual(appsOf(null), []);
  assert.deepEqual(refusalsOf(answer), [{ name: "broken", reason: "缺必填项" }]);
  assert.deepEqual(refusalsOf({}), []);
});

test("按标识解析应用，未知标识给出 null", () => {
  const apps = [{ id: "files" }, { id: "notes" }];
  assert.deepEqual(findApp(apps, "notes"), { id: "notes" });
  assert.equal(findApp(apps, "missing"), null);
  assert.equal(findApp(null, "files"), null);
});

test("入口 origin 只在入口是绝对地址时给出", () => {
  assert.equal(appOrigin({ entry: "https://files.apps.example.test/app/" }), "https://files.apps.example.test");
  assert.equal(appOrigin({ entry: "/relative" }), "");
  assert.equal(appOrigin({ entry: "" }), "");
  assert.equal(appOrigin({}), "");
  assert.equal(appOrigin(null), "");
});

test("图标必须与入口同源，跨源或无效地址不加载", () => {
  const app = { entry: "https://files.apps.example.test/app/", icon: "icon.png" };
  assert.equal(iconURL(app), "https://files.apps.example.test/icon.png", "包图标从应用 origin 根解析");
  assert.equal(
    iconURL({ entry: "https://app-center.kos.tsic.top/assets/index.html", icon: "assets/icon.svg" }),
    "https://app-center.kos.tsic.top/assets/icon.svg",
    "入口在 /assets/ 下时不产生 /assets/assets/",
  );
  assert.equal(
    iconURL({ entry: "https://files.apps.example.test/index.html", icon: "https://files.apps.example.test/assets/icon.svg" }),
    "https://files.apps.example.test/assets/icon.svg",
    "同源绝对图标保持原地址",
  );
  assert.equal(iconURL({ ...app, icon: "https://other.example.test/icon.png" }), "");
  assert.equal(iconURL({ ...app, icon: "//other.example.test/icon.png" }), "");
  assert.equal(iconURL({ ...app, icon: "" }), "");
  assert.equal(iconURL({ ...app, entry: "/relative", icon: "icon.png" }), "");
  assert.equal(iconURL(null), "");
});

test("窗口计数只算活动状态，错误态窗口不计入运行数", () => {
  const counts = windowCounts([
    { application: "files", state: "normal" },
    { application: "files", state: "minimized" },
    { application: "files", state: "error" },
    { application: "notes", state: "opening" },
    { state: "normal" },
    null,
  ]);
  assert.equal(counts.get("files"), 2);
  assert.equal(counts.get("notes"), 1);
  assert.equal(counts.has("missing"), false);
  assert.equal(windowCounts(null).size, 0);
});
