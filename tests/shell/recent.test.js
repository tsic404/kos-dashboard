// The recent list is browser-local (KOSD-C-53): it never enters a preference
// or a cluster object, and a damaged value reads as an empty list.

import assert from "node:assert/strict";
import test from "node:test";

import { readRecent, recordRecent, RECENT_STORE } from "../../pkg/bff/assets/shell/recent.js";
import { memoryStorage } from "./harness.js";

test("缺失或损坏的存储读成空列表", () => {
  assert.deepEqual(readRecent(null), []);
  assert.deepEqual(readRecent({}), []);
  assert.deepEqual(readRecent(memoryStorage({ [RECENT_STORE]: "{not json" })), []);
  assert.deepEqual(readRecent(memoryStorage({ [RECENT_STORE]: '{"name":"files"}' })), []);
});

test("读取跳过没有名称的条目并把列表截到 20 条", () => {
  const entries = Array.from({ length: 22 }, (_, index) => ({ id: `app-${index}`, name: `app-${index}` }));
  const storage = memoryStorage({
    [RECENT_STORE]: JSON.stringify([...entries, { id: "empty" }, { name: "" }, null]),
  });

  const recent = readRecent(storage);

  assert.equal(recent.length, 20);
  assert.deepEqual(recent[0], { id: "app-0", name: "app-0" });
  assert.equal(recent.every((entry) => typeof entry.name === "string" && entry.name !== ""), true);
});

test("没有可用存储时不记录，空名称保持原列表", () => {
  assert.deepEqual(recordRecent(null, { name: "files" }), []);
  assert.deepEqual(recordRecent({}, { name: "files" }), []);

  const storage = memoryStorage({ [RECENT_STORE]: JSON.stringify([{ id: "files", name: "files" }]) });
  assert.deepEqual(recordRecent(storage, { id: "notes" }), [{ id: "files", name: "files" }]);
});

test("同一应用只出现一次，最新打开排在最前", () => {
  const storage = memoryStorage();
  const openedAt = "2026-03-01T12:00:00Z";

  recordRecent(storage, { id: "files", name: "files", openedAt });
  recordRecent(storage, { id: "notes", name: "notes", openedAt });
  const recent = recordRecent(storage, { id: "files", name: "files", openedAt: "2026-03-01T13:00:00Z" });

  assert.deepEqual(recent, [
    { id: "files", name: "files", openedAt: "2026-03-01T13:00:00Z" },
    { id: "notes", name: "notes", openedAt },
  ]);
  assert.deepEqual(readRecent(storage), recent);
});

test("没有标识时按名称去重，并补上打开时间", () => {
  const storage = memoryStorage({ [RECENT_STORE]: JSON.stringify([{ name: "files", openedAt: "old" }]) });

  const recent = recordRecent(storage, { name: "files" });

  assert.equal(recent.length, 1);
  assert.equal(recent[0].name, "files");
  assert.notEqual(recent[0].openedAt, "old");
  assert.match(recent[0].openedAt, /^\d{4}-\d{2}-\d{2}T/);
  assert.equal("id" in recent[0], false);
});

test("最近列表最多保留 20 条并写入自己的存储键", () => {
  const storage = memoryStorage();
  for (let index = 0; index < 25; index++) {
    recordRecent(storage, { id: `app-${index}`, name: `app-${index}`, openedAt: "2026-03-01T12:00:00Z" });
  }

  const stored = JSON.parse(storage.getItem(RECENT_STORE));
  assert.equal(stored.length, 20);
  assert.equal(stored[0].id, "app-24");
  assert.equal(stored[19].id, "app-5");
});
