import assert from "node:assert/strict";
import test from "node:test";

import {
  renderItem,
  renderPage,
  renderValue,
  roleAllows,
  sourceLabel,
} from "../../pkg/bff/assets/shell/render.js";
import { desktopPage, installedPage, instanceRow } from "./fixtures.js";

// itemOf returns one item of the desktop page by identity.
function itemOf(id) {
  return desktopPage.items.find((item) => item.id === id);
}

// accessOf is what one render knows about the caller: the declared actions and
// the session role.
function accessOf(role) {
  return { actions: desktopPage.actions, role };
}

test("桌面页渲染 DASH-C-52 的四类展示项，逐项带来源", () => {
  const html = renderPage(desktopPage, { role: "Owner" });
  for (const [id, source, label] of [
    ["entries", "object", "对象源"],
    ["applications", "object", "对象源"],
    ["recent", "local", "本地源"],
    ["notifications", "object", "对象源"],
  ]) {
    assert.match(html, new RegExp(`data-item="${id}" data-source="${source}"`), `条目 ${id} 未带来源 ${source}`);
    assert.ok(html.includes(label), `条目 ${id} 未显示来源名称 ${label}`);
  }
  assert.equal(html.match(/data-item="/g).length, 4, "桌面页应只有四类展示项");
  assert.match(html, /data-page="desktop"/);
});

test("条目在应用不可用时保留并给出原因", () => {
  const html = renderItem(itemOf("entries"), accessOf("Owner"));
  assert.match(html, /data-entry="media-desktop"/, "可用应用的条目不见了");
  assert.match(html, /data-entry="player-desktop"/, "不可用应用的条目被丢弃");
  assert.match(html, /data-available="true"/);
  assert.match(html, /不可用：应用不可用：阶段 Failed/);
  assert.match(html, /data-action-id="remove-entry" data-name="media-desktop" data-namespace="default"/);
});

test("只有动作声明的角色能看到条目移除入口", () => {
  assert.deepEqual(
    ["Owner", "Member", "Guest"].map((role) => ({
      role,
      hasRemove: renderPage(desktopPage, { role }).includes('data-action-id="remove-entry"'),
    })),
    [
      { role: "Owner", hasRemove: true },
      { role: "Member", hasRemove: false },
      { role: "Guest", hasRemove: false },
    ],
    "移除入口只在 Owner 下出现",
  );
  assert.equal(roleAllows("Owner", "Owner"), true);
  assert.equal(roleAllows("Member", "Owner"), false);
  assert.equal(roleAllows("Guest", "Member"), false);
  assert.equal(roleAllows("Owner", "Member"), true);
  assert.equal(roleAllows("Member", ""), true, "未声明角色的动作对所有角色可用");
  assert.equal(roleAllows("Member", "Unknown"), false, "未知角色要求失败关闭");
});

test("通知中心渲染事件、对象与计数", () => {
  const html = renderItem(itemOf("notifications"), accessOf("Owner"));
  assert.match(html, /data-event="media\.1" data-type="Normal" data-read="true"/);
  assert.match(html, /data-event="media\.2" data-type="Warning" data-read="false"/);
  assert.match(html, /Created/);
  assert.match(html, /应用已创建/);
  assert.match(html, /Application\/default\/media/);
  assert.match(html, /×2/);
  assert.match(html, /窗口 1h/);
});

test("通知中心渲染未读计数与已读水位", () => {
  const html = renderItem(itemOf("notifications"), accessOf("Member"));
  assert.match(html, /data-unread="1"/);
  assert.match(html, /未读 1/);
  assert.match(html, /已读至 2026-03-01 11:55/);
  assert.match(html, /data-read="true">已读/);
  assert.match(html, /data-read="false">未读/);
  assert.match(html, /data-action-id="mark-notifications-read"/);

  const noUnread = renderItem(
    {
      ...itemOf("notifications"),
      value: { ...itemOf("notifications").value, unread: 0 },
    },
    accessOf("Member"),
  );
  assert.match(noUnread, /全部已读/);
  assert.ok(!noUnread.includes('data-action-id="mark-notifications-read"'), "没有未读事件时仍给出标记入口");
});

test("标记已读入口只对动作声明的角色出现", () => {
  assert.match(renderPage(desktopPage, { role: "Member" }), /data-action-id="mark-notifications-read"/);
  assert.match(renderPage(desktopPage, { role: "Owner" }), /data-action-id="mark-notifications-read"/);
  assert.ok(
    !renderPage(desktopPage, { role: "Guest" }).includes('data-action-id="mark-notifications-read"'),
    "Guest 看到了必然被拒的标记入口",
  );
});

test("陈旧读取带陈旧标记，新鲜读取没有", () => {
  const fresh = renderPage(desktopPage, { role: "Owner" });
  assert.ok(!fresh.includes("数据已陈旧"), "新鲜页面被标成陈旧");

  const stale = {
    ...desktopPage,
    stale: true,
    items: [{ ...itemOf("applications"), stale: true }],
  };
  const html = renderPage(stale, { role: "Owner" });
  assert.match(html, /data-stale="true"/);
  assert.ok(html.includes("数据已陈旧"));
  assert.match(html, /观测于 \d{4}-\d{2}-\d{2} \d{2}:\d{2}/);
});

test("只读页面明示原因且不提供修改入口", () => {
  const html = renderPage(
    {
      id: "console",
      title: "只读视图",
      location: "panel",
      readOnly: true,
      readOnlyReason: "原始字段只读",
      stale: false,
      items: [{ id: "raw", label: "原始字段", source: "object", stale: false, value: { phase: "Ready" } }],
    },
    { role: "Owner" },
  );
  assert.match(html, /data-readonly="true"/);
  assert.ok(html.includes("原始字段只读"));
  assert.ok(!html.includes("data-action-id="), "只读页面提供了修改入口");
  assert.match(html, /<dt>phase<\/dt><dd>Ready<\/dd>/);
});

test("没有数据的来源显示空状态", () => {
  const html = renderPage(
    {
      ...desktopPage,
      items: [
        { ...itemOf("recent"), value: [] },
        { ...itemOf("notifications"), value: { observedAt: "2026-03-01T12:00:00Z", window: "1h", unread: 0, events: [] } },
        { ...itemOf("entries"), value: [] },
      ],
    },
    { role: "Owner" },
  );
  assert.match(html, /data-empty="recent"/);
  assert.match(html, /data-empty="notifications"/);
  assert.ok(!html.includes("data-entry="), "空条目列表仍渲染了行");
});

test("值里的标记被转义", () => {
  const html = renderItem(
    {
      ...itemOf("entries"),
      value: [
        {
          name: "media-desktop",
          namespace: "default",
          application: "media",
          displayName: '<img src=x onerror="alert(1)">',
          visibility: "everyone",
          order: 1,
          isAvailable: true,
        },
      ],
    },
    accessOf("Owner"),
  );
  assert.ok(!html.includes("<img"), "未转义的值进入了文档");
  assert.ok(html.includes("&lt;img src=x onerror=&quot;alert(1)&quot;&gt;"));
});

test("对象存在但没有名称时说明无法定位", () => {
  const entry = { method: "PUT", path: "/api/v1/resources/Report/{name}?namespace=default" };
  const html = renderItem(
    {
      id: "records",
      label: "报表",
      source: "object",
      action: "mark-viewed",
      entry,
      value: [{ title: "无名字" }],
    },
    { actions: [{ id: "mark-viewed", entry }], role: "Owner" },
  );
  assert.match(html, /data-action-reason="records"/);
  assert.ok(html.includes("对象缺少名称，无法定位"), "记录没有名称时仍报没有对象");
  assert.ok(!html.includes('data-action-id="mark-viewed"'), "缺名称的记录仍给出了修改入口");
});

test("没有记录时说明没有可修改的对象", () => {
  const entry = { method: "PUT", path: "/api/v1/resources/Report/{name}?namespace=default" };
  const html = renderItem(
    { id: "records", label: "报表", source: "object", action: "mark-viewed", entry, value: [] },
    { actions: [{ id: "mark-viewed", entry }], role: "Owner" },
  );
  assert.ok(html.includes("当前没有可修改的对象"), "空列表没有说明没有对象");
  assert.ok(!html.includes('data-action-id="mark-viewed"'), "空列表给出了修改入口");
});

test("七类来源各有名称", () => {
  for (const [source, label] of [
    ["object", "对象源"],
    ["computed", "计算源"],
    ["metric", "指标源"],
    ["probe", "探测源"],
    ["read", "读取源"],
    ["local", "本地源"],
    ["database", "数据库源"],
  ]) {
    assert.equal(sourceLabel(source), label);
    assert.match(renderItem({ id: "x", label: "项", source, value: "值" }), new RegExp(label));
  }
});

test("通用值按形状渲染", () => {
  assert.match(renderValue([{ name: "media", phase: "Ready" }]), /<th>name<\/th><th>phase<\/th>/);
  assert.match(renderValue(["a", "b"]), /<li>a<\/li><li>b<\/li>/);
  assert.match(renderValue(null), /暂无数据/);
  assert.match(renderValue("就绪"), /<p class="scalar">就绪<\/p>/);
});

test("页面按声明渲染标题、位置、所需权限与来源类型", () => {
  const html = renderPage({ ...desktopPage, requiredRole: "Member" }, { role: "Owner" });
  assert.match(html, /data-required-role="Member"/);
  assert.ok(html.includes("所需权限：成员"));
  assert.match(html, /data-sources="object,local"/);
  assert.ok(html.includes("来源：对象源、本地源"));
  assert.match(html, /<span class="location">桌面<\/span>/);
});

test("可写实例行__按行入口渲染更新与预检控件并显示实例字段", () => {
  const html = renderPage(installedPage(), { role: "Owner" });
  assert.match(html, /data-row="row:installed:0" data-writable="true"/);
  assert.match(html, /<dt>namespace<\/dt><dd>apps<\/dd>/);
  assert.match(html, /<dt>name<\/dt><dd>notes<\/dd>/);
  assert.match(html, /<dt>phase<\/dt><dd>Ready<\/dd>/);
  assert.ok(
    html.includes('data-row-key="row:installed:0:entry" data-row-method="PUT" data-row-path="/api/v1/resources/Application" data-name="notes" data-namespace="apps"'),
    "可写行没有按自己的入口渲染更新控件",
  );
  assert.ok(html.includes(">更新<"), "可写行的更新入口没有按写入方法命名");
  assert.ok(html.includes('data-row-path="/api/v1/instances/apps/notes/rollback-preflight"'), "缺少回滚预检入口");
  assert.ok(html.includes("回滚预检"));
  assert.ok(html.includes('data-row-path="/api/v1/instances/apps/notes/uninstall-preflight"'), "缺少卸载预检入口");
  assert.ok(html.includes("卸载预检"));
  assert.ok(!html.includes("<dt>links</dt>"), "把链接组当成行字段渲染了");
  assert.ok(!html.includes(">修改<"), "更新入口用了写方法以外的标签");
});

test("非本人成员的可写被拒行__显示具体原因且没有写入控件", () => {
  const page = installedPage({ rows: [instanceRow({ writable: false, reason: "当前会话无权修改该目标" })] });
  const html = renderPage(page, { role: "Member" });
  assert.match(html, /data-writable="false"/);
  assert.ok(html.includes("当前会话无权修改该目标"), "只读行没有具体原因");
  assert.ok(!html.includes("data-row-path="), "只读行仍有写入控件");
  assert.ok(!html.includes("回滚预检"));
  assert.ok(html.includes('data-changes="changes:installed:0"'), "只读行丢了记录入口");
});

test("访客读实例行__保留行与原因且没有写入控件或页面动作", () => {
  const page = installedPage({
    actions: [],
    itemReason: "该会话没有可写的行",
    rows: [instanceRow({ writable: false, links: false, reason: "该动作对当前角色没有修改入口" })],
  });
  const html = renderPage(page, { role: "Guest" });
  assert.match(html, /data-writable="false"/);
  assert.ok(html.includes("该动作对当前角色没有修改入口"));
  assert.ok(html.includes("该会话没有可写的行"));
  assert.ok(!html.includes("data-row-path="), "访客行仍有写入控件");
  assert.ok(!html.includes("data-action-id="), "访客看到了页面动作控件");
  assert.ok(html.includes("查看变更记录"), "访客丢了获准的记录入口");
});

test("行式项目零行__显示项目只读原因而不是空白", () => {
  for (const rows of [[], null]) {
    const html = renderPage(installedPage({ rows, itemReason: "该会话没有可写的行" }), { role: "Owner" });
    assert.ok(!html.includes("data-row="), "零行仍渲染了行");
    assert.ok(html.includes("该会话没有可写的行"), "零行没有说明原因");
  }
  const undeclared = renderPage(installedPage({ rows: null }), { role: "Owner" });
  assert.ok(undeclared.includes("该会话没有可写的行"), "零行且项目没有原因时留了空白");
});

test("行式项目缺少行入口__不从页面动作的路由生成行写入控件", () => {
  const page = installedPage({ rows: [instanceRow({ writable: false, reason: "当前会话无权修改该目标" })] });
  const declared = { ...page, items: [{ ...page.items[0], action: "upgrade" }] };
  const html = renderPage(declared, { role: "Owner" });
  assert.ok(!html.includes("data-row-path="), "行被页面动作的路由兜底");
  assert.ok(!html.includes("data-action-id="), "行式项目生成了项目级动作控件");
  assert.ok(html.includes("当前会话无权修改该目标"));
});

test("可写行缺少链接组__不渲染预检控件但保留记录入口", () => {
  const html = renderPage(installedPage({ rows: [instanceRow({ links: false })] }), { role: "Owner" });
  assert.ok(html.includes('data-row-path="/api/v1/resources/Application"'), "可写行丢了更新入口");
  assert.ok(!html.includes("回滚预检"), "缺少链接组仍渲染了回滚预检");
  assert.ok(!html.includes("卸载预检"), "缺少链接组仍渲染了卸载预检");
  assert.ok(html.includes('data-changes="changes:installed:0"'), "记录入口依赖了链接组");
});

test("行入口引用不完整__控件禁用并说明原因", () => {
  const entry = { method: "PUT", path: "/api/v1/resources/Application/{name}?namespace={namespace}" };
  const row = instanceRow({ entry });
  row.value = { ...row.value, name: "" };
  const html = renderPage(installedPage({ rows: [row] }), { role: "Owner" });
  assert.match(html, /data-blocked="true"/);
  assert.ok(html.includes("缺少完整的对象引用，无法提交"));
});

test("行入口提交中__该行控件标为提交中", () => {
  const html = renderPage(installedPage(), { role: "Owner" }, "row:installed:0:entry");
  assert.match(html, /data-row-key="row:installed:0:entry"[^>]*data-pending="true">正在提交…</);
});

test("记录读取中__行入口禁用并保留实例详情", () => {
  const changes = { key: "changes:installed:0", identity: { name: "notes", namespace: "apps" }, pending: true, answer: null, failure: null };
  const html = renderPage(installedPage(), { role: "Owner" }, "", changes);
  assert.match(html, /data-changes="changes:installed:0"[^>]*disabled/);
  assert.ok(html.includes("正在读取变更记录…"));
  assert.match(html, /data-row="row:installed:0"/);
});

test("记录读取成功__在所属行显示变更记录", () => {
  const changes = {
    key: "changes:installed:0",
    identity: { name: "notes", namespace: "apps" },
    pending: false,
    failure: null,
    answer: {
      application: { kind: "Application", namespace: "apps", name: "notes" },
      observedAt: "2026-12-16T19:21:00Z",
      items: [{ kind: "userRollback", state: "ready", occurredAt: "2026-12-16T19:20:00Z" }],
    },
  };
  const html = renderPage(installedPage(), { role: "Owner" }, "", changes);
  assert.match(html, /data-changes-state="read"/);
  assert.ok(html.includes("userRollback"), "记录没有区分手动回滚");
  assert.ok(html.includes("观测于 2026-12-16 19:21"), "记录没有显示观测时刻");
});

test("记录读取失败__显示原因并保留实例详情", () => {
  const changes = {
    key: "changes:installed:0",
    identity: { name: "notes", namespace: "apps" },
    pending: false,
    answer: null,
    failure: { code: "unavailable", message: "变更记录来源不可用", stage: "read", status: 503 },
  };
  const html = renderPage(installedPage(), { role: "Owner" }, "", changes);
  assert.match(html, /data-code="unavailable"/);
  assert.ok(html.includes("变更记录来源不可用"));
  assert.match(html, /data-row="row:installed:0"/);
  assert.ok(html.includes("<dd>notes</dd>"), "记录失败后实例详情不见了");
});

test("未映射的写入方法__行入口按默认标签渲染且页面不中断", () => {
  const page = installedPage({
    rows: [instanceRow({ entry: { method: "PATCH", path: "/api/v1/instances/apps/notes" } })],
  });
  const html = renderPage(page, { role: "Owner" });
  assert.match(html, /data-row-method="PATCH"/);
  assert.ok(html.includes(">修改<"), "未映射的方法没有默认标签");
  assert.ok(html.includes("查看变更记录"));
});

test("未映射的写入方法__项目动作按默认标签渲染且页面不中断", () => {
  const entry = { method: "PATCH", path: "/api/v1/preferences/reports-ext/view" };
  const html = renderItem(
    { id: "records", label: "报表", source: "object", action: "mark-viewed", entry, value: [{ name: "ink" }] },
    { actions: [{ id: "mark-viewed", requiredRole: "Owner", entry }], role: "Owner" },
  );
  assert.match(html, /data-action-id="mark-viewed"/);
  assert.ok(html.includes(">修改<"), "未映射的方法没有默认标签");
});

test("行索引复用时旧记录不显示__新实例行不呈现过期记录", () => {
  const changes = {
    key: "changes:installed:0",
    identity: { name: "previous", namespace: "apps" },
    pending: false,
    answer: { items: [{ kind: "autoRollback", state: "ready" }] },
    failure: null,
  };
  const html = renderPage(installedPage(), { role: "Owner" }, "", changes);
  assert.ok(!html.includes("autoRollback"), "过期记录显示在了新实例行");
  assert.ok(!html.includes('data-changes-state="read"'), "过期记录仍渲染了记录区");
  assert.ok(html.includes("查看变更记录"), "新实例行丢了记录入口");
});
