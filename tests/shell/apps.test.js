// The installed application list the dock and launcher render: an answer's
// entries, its refusals, the entry origin, the icon rule and the live-window
// counts (DASH-C-30, KOSD-C-73, DASH-C-74).

import assert from "node:assert/strict";
import test from "node:test";

import {
  appOrigin,
  appsOf,
  findApp,
  iconRenewalDelay,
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

test("包内图标记走签名 /app-assets 地址，未签名或跨源不加载", () => {
  const signed =
    "https://notes.apps.example.test/app-assets/notes-ext/notes/1.0.0/sha256:2222/assets/icon.svg?kos-exp=4102444800&kos-sig=signature";
  const app = { entry: "https://notes.apps.example.test/index.html", icon: "assets/icon.svg", iconAddress: signed };
  assert.equal(iconURL(app), signed, "包内相对图标记从 BFF 签发的 /app-assets 地址加载");
  const expiring = { ...app, iconAddress: signed.replace("kos-exp=4102444800", "kos-exp=1000") };
  assert.equal(iconURL(expiring, 1000 * 1000), "", "已过期的签名图标地址不渲染");
  assert.equal(iconURL(expiring, 1000 * 1000 - 1), expiring.iconAddress, "有效期内的签名图标地址加载");
  assert.equal(
    iconURL({ ...app, iconAddress: "https://other.example.test/app-assets/notes-ext/notes/1.0.0/sha256:2222/assets/icon.svg" }),
    "",
    "跨源的签名图标地址不加载",
  );
  assert.equal(
    iconURL({ ...app, iconAddress: "https://notes.apps.example.test/assets/icon.svg" }),
    "",
    "不在 /app-assets/ 下的图标地址不加载",
  );
  assert.equal(
    iconURL({ entry: "https://notes.apps.example.test/index.html", icon: "assets/icon.svg" }),
    "",
    "没有签名地址的包内图标不加载",
  );
  assert.equal(
    iconURL({ entry: "https://files.apps.example.test/index.html", icon: "https://files.apps.example.test/assets/icon.svg" }),
    "https://files.apps.example.test/assets/icon.svg",
    "同源绝对图标保持原地址",
  );
  assert.equal(iconURL({ ...app, icon: "https://other.example.test/icon.png" }), "");
  assert.equal(iconURL({ ...app, icon: "//other.example.test/icon.png" }), "");
  assert.equal(iconURL({ ...app, icon: "" }), "");
  assert.equal(iconURL({ ...app, entry: "/relative" }), "");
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

test("签名图标地址在过期前续签，过期后只等待重试", () => {
  const at = new URL("https://notes.apps.example.test/app-assets/x/icon.svg?kos-exp=1000&kos-sig=s");
  const app = { iconAddress: at.href };
  assert.equal(iconRenewalDelay([app], 1000 * 1000 - 600 * 1000), 480 * 1000, "十分钟有效期提前两分钟续签");
  assert.equal(iconRenewalDelay([app], 1000 * 1000 - 60 * 1000), 45 * 1000, "短期地址保留有效余量后续签");
  assert.equal(iconRenewalDelay([app], 1000 * 1000), 30 * 1000, "已过期时等待重试而不是立即循环");
  assert.equal(
    iconRenewalDelay([{ iconAddress: "https://notes.apps.example.test/app-assets/x/icon.svg?kos-exp=9999999999" }], 0),
    60 * 60 * 1000,
    "远未来地址不被一个极长定时器悬挂",
  );
  assert.equal(iconRenewalDelay([{ iconAddress: "https://notes.apps.example.test/icon.svg" }], 0), null);
  assert.equal(iconRenewalDelay([null, {}], 0), null);
});
