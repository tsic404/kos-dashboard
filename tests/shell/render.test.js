import assert from "node:assert/strict";
import test from "node:test";

import {
  renderItem,
  renderPage,
  renderPasswordChange,
  renderValue,
  roleAllows,
  sourceLabel,
} from "../../pkg/bff/assets/shell/render.js";
import {
  appCenterPage,
  catalogueEntry,
  desktopPage,
  installedActions,
  installedPage,
  instanceRow,
  objectRef,
  rollbackPreview,
  uninstallChanges,
  uninstallPreview,
} from "./fixtures.js";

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

test("行式项目零行__显示产品空态或自定义项目原因而不是空白", () => {
  for (const rows of [[], null]) {
    const html = renderPage(installedPage({ rows, itemReason: "该会话没有可写的行" }), { role: "Owner" });
    assert.ok(!html.includes("data-row="), "零行仍渲染了行");
    assert.ok(html.includes("暂无已安装程序"), "零行没有显示已安装程序空态");
    assert.ok(!html.includes("该会话没有可写的行"), "通用只读原因盖过了产品空态");
  }
  const custom = renderPage(installedPage({ rows: [], itemReason: "目录尚未同步" }), { role: "Owner" });
  assert.ok(custom.includes("目录尚未同步"), "项目自定义原因没有保留");
  assert.ok(!custom.includes("暂无已安装程序"), "项目自定义原因被产品空态盖过");
});

// preflightOf is one row preflight the shell holds, built from the payload the
// control plane answered (APPSTORE-C-84).
function preflightOf(kind, answer, overrides = {}) {
  return {
    key: `row:installed:0:${kind}`,
    rowKey: "row:installed:0",
    itemId: "installed",
    pageId: "app-center",
    kind,
    identity: { name: "notes", namespace: "apps" },
    path: `/api/v1/instances/apps/notes/${kind === "rollback" ? "rollback" : "uninstall"}-preflight`,
    value: {},
    pending: false,
    answer,
    failure: null,
    confirming: false,
    confirmFailure: null,
    accepted: null,
    ...overrides,
  };
}

test("回滚预检__呈现目标版本摘要清单配置字段与不恢复卷数据", () => {
  const answer = rollbackPreview({
    configChanges: [{ field: "tier", from: '"basic"', to: '"pro"' }],
    renderChanges: [
      {
        object: objectRef("Deployment", "apps", "notes"),
        operation: "update",
        fields: ["spec.replicas"],
      },
    ],
    warnings: [
      { code: "data-kept", message: "版本回滚只恢复对象与配置，不恢复卷、文件或数据库内容" },
      { code: "redacted", message: "预检不回读敏感配置值；相关字段只给出字段名" },
    ],
  });
  const html = renderPage(installedPage(), { role: "Owner" }, "", null, preflightOf("rollback", answer));
  assert.match(html, /data-preflight-kind="rollback"/);
  assert.match(html, /data-preflight-plan="rollback"/);
  assert.ok(html.includes("目标版本：0.9.0"), "预检没有指出上一成功版本");
  assert.ok(html.includes("目标摘要：sha256:notes-zero"));
  assert.ok(html.includes("渲染摘要：sha256:render-zero"));
  assert.ok(html.includes("清单数：3"));
  assert.ok(html.includes("配置字段：tier、replicas"));
  assert.ok(html.includes("不恢复卷数据"), "预检没有说明不恢复卷数据");
  assert.ok(html.includes("配置差异") && html.includes("tier"));
  assert.ok(html.includes("清单差异") && html.includes("Deployment/apps/notes"));
  assert.ok(html.includes("预检不回读敏感配置值"), "其他预检提示丢失");
  assert.ok(html.includes('data-preflight-confirm="row:installed:0:rollback"'), "没有确认控件");
  assert.ok(!/data-preflight-confirm="[^"]*"[^>]*disabled/.test(html), "可确认的回滚被禁用");
  assert.ok(html.includes('data-preflight-cancel="row:installed:0:rollback"'), "没有取消控件");
  assert.ok(html.includes(">确认回滚<"));
});

test("回滚预检不可逆拒绝__完整摘要仍禁用确认且原因与不可逆项可见", () => {
  const answer = rollbackPreview({
    irreversible: [
      { kind: "volumeShrink", object: objectRef("Volume", "apps", "notes-data"), detail: "不允许缩容卷" },
    ],
    refusal: { code: "irreversible", reason: "回滚涉及不可逆项：缩容卷 Volume/apps/notes-data" },
  });
  const html = renderPage(installedPage(), { role: "Owner" }, "", null, preflightOf("rollback", answer));
  assert.ok(html.includes("目标版本：0.9.0"), "拒绝用例缺少目标版本，无法证明摘要齐全");
  assert.ok(html.includes("目标摘要：sha256:notes-zero"), "拒绝用例缺少目标摘要，无法证明摘要齐全");
  assert.ok(html.includes("渲染摘要：sha256:render-zero"), "拒绝用例缺少渲染摘要，无法证明摘要齐全");
  assert.ok(html.includes('data-preflight-refusal="irreversible"'));
  assert.ok(html.includes("回滚涉及不可逆项：缩容卷 Volume/apps/notes-data"));
  assert.match(html, /data-irreversible-kind="volumeShrink"/);
  assert.ok(html.includes("缩容卷") && html.includes("Volume/apps/notes-data"));
  assert.match(html, /data-preflight-confirm="row:installed:0:rollback"[^>]*disabled/);
  assert.ok(html.includes('data-preflight-cancel="row:installed:0:rollback"'));
  assert.ok(!html.includes("预检缺少确认所需的摘要或对象版本"), "拒绝被误判为缺少摘要");
});

test("回滚预检被拒__显示阻塞原因并禁用确认但保留取消", () => {
  const answer = rollbackPreview({
    target: {},
    baseline: "",
    warnings: [],
    refusal: { code: "noPreviousVersion", reason: "该实例没有可恢复的上一成功版本" },
  });
  const html = renderPage(installedPage(), { role: "Owner" }, "", null, preflightOf("rollback", answer));
  assert.ok(html.includes('data-preflight-refusal="noPreviousVersion"'));
  assert.ok(html.includes("该实例没有可恢复的上一成功版本"));
  assert.match(html, /data-preflight-confirm="row:installed:0:rollback"[^>]*disabled/);
  assert.ok(html.includes('data-preflight-cancel="row:installed:0:rollback"'));
});

test("卸载预检__区分撤除接管保留未接管并注明移除快捷方式", () => {
  const answer = uninstallPreview();
  const html = renderPage(installedPage(), { role: "Owner" }, "", null, preflightOf("uninstall", answer));
  assert.match(html, /data-preflight-plan="uninstall"/);
  assert.ok(html.includes("撤除的工作负载") && html.includes("Deployment/apps/notes"));
  assert.ok(html.includes("已接管入口") && html.includes("Endpoint/apps/notes-web"));
  assert.ok(html.includes("保留卷") && html.includes("Volume/apps/notes-data"));
  assert.ok(html.includes("不修改的未接管资源") && html.includes("Endpoint/apps/notes-legacy"));
  assert.ok(html.includes("入口未被 KOS 接管，卸载不会修改它"));
  assert.ok(html.includes("完成时移除该实例的快捷方式"));
  assert.ok(html.includes('data-preflight-confirm="row:installed:0:uninstall"'));
  assert.ok(!/data-preflight-confirm="[^"]*"[^>]*disabled/.test(html), "可确认的卸载被禁用");
  assert.ok(html.includes(">确认卸载<"));
});

test("卸载预检阻塞__列出未完成项并禁用确认", () => {
  const answer = uninstallPreview({
    blocked: [objectRef("Endpoint", "apps", "notes-stuck")],
    warnings: [{ code: "blocked", message: "卸载当前被 Endpoint/apps/notes-stuck 阻塞" }],
  });
  const html = renderPage(installedPage(), { role: "Owner" }, "", null, preflightOf("uninstall", answer));
  assert.match(html, /data-preflight-section="blocked" data-preflight-blocked="true"/);
  assert.ok(html.includes("未完成项"));
  assert.ok(html.includes("Endpoint/apps/notes-stuck"));
  assert.match(html, /data-preflight-confirm="row:installed:0:uninstall"[^>]*disabled/);
  assert.ok(html.includes("存在未完成项，解除阻塞前不可确认"));
  assert.ok(!html.includes("卸载完成"), "阻塞被显示为完成");
});

test("预检读取中与失败__保留位置并给出重试与取消", () => {
  const pending = preflightOf("rollback", null, { pending: true });
  const loading = renderPage(installedPage(), { role: "Owner" }, "", null, pending);
  assert.match(loading, /data-preflight-state="loading"/);
  assert.ok(loading.includes("正在读取回滚预检…"));
  assert.ok(!loading.includes("data-preflight-confirm="), "读取中出现了确认控件");
  assert.ok(loading.includes('data-preflight-cancel="row:installed:0:rollback"'));

  const failed = preflightOf("rollback", null, {
    failure: { code: "unavailable", message: "预检来源不可用", stage: "read", status: 503 },
  });
  const failedHtml = renderPage(installedPage(), { role: "Owner" }, "", null, failed);
  assert.match(failedHtml, /data-preflight-failure="true" data-code="unavailable"/);
  assert.ok(failedHtml.includes("预检来源不可用"));
  assert.ok(failedHtml.includes('data-preflight-retry="row:installed:0:rollback"'));
  assert.ok(!failedHtml.includes("data-preflight-confirm="), "失败后仍提供确认");
});

test("预检受理后实例离开列表__独立区域保留受理与成功与否未定", () => {
  const answer = rollbackPreview();
  const accepted = preflightOf("rollback", answer, {
    accepted: { idempotent: false, ref: objectRef("Application", "apps", "notes") },
    value: { previousVersion: "0.9.0", previousDigest: "sha256:notes-zero" },
  });
  const page = appCenterPage({ installedRows: [] });
  const html = renderPage(page, { role: "Owner" }, "", null, accepted);
  assert.ok(html.includes('class="preflight-standalone"'), "离开列表后预检结果消失");
  assert.match(html, /data-preflight-accepted="true"/);
  assert.ok(html.includes("已受理"));
  assert.ok(html.includes("受理不等于成功"));
  assert.ok(html.includes("暂无已安装程序"));
});

test("应用中心空态__已安装与可升级显示暂无已安装程序且无空操作控件", () => {
  const page = appCenterPage({ installedRows: [], upgradesRows: [] });
  const html = renderPage(page, { role: "Owner" });
  assert.equal((html.match(/暂无已安装程序/g) || []).length, 2, "两处程序列表没有显示已安装程序空态");
  assert.ok(!html.includes("暂无可见目录条目"), "发现页空态串入了程序管理");
  assert.ok(!html.includes("data-row-path="), "空列表仍渲染了行操作控件");
});

test("发现页零条目__显示暂无可见目录条目且无安装控件", () => {
  const page = appCenterPage({ entries: [], upgradesRows: [instanceRow()] });
  const html = renderPage(page, { role: "Guest" });
  assert.ok(html.includes("暂无可见目录条目"), "发现页没有显示目录空态");
  assert.ok(!html.includes("暂无已安装程序"), "程序管理空态串入了发现页");
  assert.ok(!html.includes('data-action-id="install"'), "空目录显示了安装控件");
});

test("行结果__手动回滚成功与失败分开呈现且不当作自动回滚", () => {
  const ready = instanceRow();
  ready.value.rollback = {
    target: "sha256:notes-zero",
    baseline: "sha256:notes-one",
    acceptedAt: "2026-12-16T19:22:00Z",
    completedAt: "2026-12-16T19:23:00Z",
  };
  const readyHtml = renderPage(installedPage({ rows: [ready] }), { role: "Owner" });
  assert.match(readyHtml, /data-outcome="rollback" data-outcome-state="ready"/);
  assert.ok(readyHtml.includes("手动回滚成功"));
  assert.ok(!readyHtml.includes("自动回滚"));
  assert.ok(readyHtml.includes("完成于"), "完成信息没有呈现");

  const failed = instanceRow();
  failed.value.rollback = { failed: "恢复失败：目标版本不可用" };
  const failedHtml = renderPage(installedPage({ rows: [failed] }), { role: "Owner" });
  assert.match(failedHtml, /data-outcome="rollback" data-outcome-state="failed"/);
  assert.ok(failedHtml.includes("手动回滚失败"));
  assert.ok(failedHtml.includes("恢复失败：目标版本不可用"));
});

test("行结果__卸载阻塞列出未完成项且不报告完成", () => {
  const blocked = instanceRow();
  blocked.value.phase = "Uninstalling";
  blocked.value.uninstall = {
    blocked: [objectRef("Endpoint", "apps", "notes-web")],
    blockedSince: "2026-12-16T19:24:00Z",
    stalled: true,
  };
  const html = renderPage(installedPage({ rows: [blocked] }), { role: "Owner" });
  assert.match(html, /data-outcome="uninstall" data-outcome-state="blocked"/);
  assert.ok(html.includes("卸载阻塞，尚未完成"));
  assert.ok(html.includes("未完成项：Endpoint/apps/notes-web"));
  assert.ok(html.includes("已超过等待窗口"));
  assert.ok(!html.includes("卸载完成"));

  const accepted = instanceRow();
  accepted.value.uninstall = { blocked: [] };
  const acceptedHtml = renderPage(installedPage({ rows: [accepted] }), { role: "Owner" });
  assert.match(acceptedHtml, /data-outcome="uninstall" data-outcome-state="accepted"/);
  assert.ok(acceptedHtml.includes("卸载已受理，等待完成"));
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

test("预检后行失去写权__撤下确认与重试并保留只读原因和记录入口", () => {
  const page = installedPage({
    rows: [instanceRow({ writable: false, reason: "当前会话无权修改该目标", links: false })],
  });
  const answered = renderPage(
    page,
    { role: "Member" },
    "",
    null,
    preflightOf("rollback", rollbackPreview()),
  );
  assert.ok(answered.includes('data-writable="false"'));
  assert.ok(answered.includes("当前会话无权修改该目标"), "行只读原因丢失");
  assert.ok(answered.includes('data-preflight-readonly="true"'), "预检未说明只读原因");
  assert.ok(!answered.includes("data-preflight-confirm="), "行失去写权后仍提供确认");
  assert.ok(!answered.includes("data-preflight-retry="), "行失去写权后仍提供预检重试");
  assert.ok(answered.includes('data-changes="changes:installed:0"'), "只读行的独立记录入口丢失");

  const failed = renderPage(
    page,
    { role: "Member" },
    "",
    null,
    preflightOf("rollback", null, { failure: { code: "unavailable", message: "预检来源不可用", stage: "read" } }),
  );
  assert.ok(failed.includes('data-preflight-readonly="true"'));
  assert.ok(!failed.includes("data-preflight-retry="), "行失去写权后仍提供读取失败重试");
  assert.ok(!failed.includes("data-preflight-confirm="), "读取失败后出现确认");
  assert.ok(failed.includes('data-changes="changes:installed:0"'), "读取失败后记录入口丢失");
});

test("预检结果__行移除后呈现终态记录且读取失败保留原因", () => {
  const accepted = { idempotent: false, ref: objectRef("Application", "apps", "notes") };
  const readyAnswer = uninstallChanges();
  const readyRecord = readyAnswer.items[0];
  const runningAnswer = uninstallChanges({ state: "accepted" });
  const runningRecord = runningAnswer.items[0];
  const page = appCenterPage({ installedRows: [] });
  const ready = renderPage(
    page,
    { role: "Owner" },
    "",
    null,
    preflightOf("uninstall", uninstallPreview(), {
      accepted,
      value: { namespace: "apps", name: "notes" },
      result: { pending: false, answer: readyAnswer, record: readyRecord, failure: null },
    }),
  );
  assert.ok(ready.includes('class="preflight-standalone"'));
  assert.match(ready, /data-preflight-result="ready"/);
  assert.ok(ready.includes('data-preflight-result-record="uninstall/ready"'));
  assert.ok(ready.includes("卸载完成"));
  assert.ok(ready.includes("记录：卸载 · 就绪"));
  assert.ok(!ready.includes("尚未读到卸载记录"));

  const running = renderPage(
    page,
    { role: "Owner" },
    "",
    null,
    preflightOf("uninstall", uninstallPreview(), {
      accepted,
      result: { pending: false, answer: runningAnswer, record: runningRecord, failure: null },
    }),
  );
  assert.match(running, /data-preflight-result="accepted"/);
  assert.ok(running.includes("卸载已受理，执行中"));
  assert.ok(!running.includes("卸载完成"), "执行中显示为完成");
  assert.ok(running.includes('data-preflight-result-retry="row:installed:0:uninstall"'), "执行中没有重新读取入口");

  const failedRead = renderPage(
    page,
    { role: "Owner" },
    "",
    null,
    preflightOf("uninstall", uninstallPreview(), {
      accepted,
      result: {
        pending: false,
        answer: null,
        record: null,
        failure: { code: "unavailable", message: "卸载记录来源不可用", stage: "read" },
      },
    }),
  );
  assert.match(failedRead, /data-preflight-result="read-failed" data-preflight-result-failure="true" data-code="unavailable"/);
  assert.ok(failedRead.includes("卸载记录来源不可用"));
  assert.ok(!failedRead.includes("卸载完成"), "记录读取失败显示为完成");
  assert.ok(failedRead.includes('data-preflight-result-retry="row:installed:0:uninstall"'));

  const missingRecord = renderPage(
    page,
    { role: "Owner" },
    "",
    null,
    preflightOf("uninstall", uninstallPreview(), {
      accepted,
      result: { pending: false, answer: { observedAt: "2026-12-16T19:26:00Z", items: [] }, record: null, failure: null },
    }),
  );
  assert.match(missingRecord, /data-preflight-result="pending"/);
  assert.ok(missingRecord.includes("尚未读到卸载记录，不能确认完成"));
  assert.ok(!missingRecord.includes("卸载完成"));
});

test("预检结果__呈现所属记录而非同类型旧记录", () => {
  const old = uninstallChanges({ id: "change-old", instanceUID: "uid-old" }).items[0];
  const accepted = uninstallChanges({ id: "change-new", instanceUID: "uid-new", state: "accepted" }).items[0];
  const page = appCenterPage({ installedRows: [] });
  const html = renderPage(
    page,
    { role: "Owner" },
    "",
    null,
    preflightOf("uninstall", uninstallPreview(), {
      accepted: { idempotent: false, ref: objectRef("Application", "apps", "notes") },
      result: { pending: false, answer: { observedAt: "2026-12-16T19:26:00Z", items: [old, accepted] }, record: accepted, failure: null },
    }),
  );
  assert.match(html, /data-preflight-result="accepted"/);
  assert.ok(html.includes('data-preflight-result-record="uninstall/accepted"'));
  assert.ok(!html.includes("卸载完成"), "旧记录被显示为本次完成");

  const unattributed = renderPage(
    page,
    { role: "Owner" },
    "",
    null,
    preflightOf("uninstall", uninstallPreview(), {
      accepted: { idempotent: false, ref: objectRef("Application", "apps", "notes") },
      result: { pending: false, answer: { observedAt: "2026-12-16T19:26:00Z", items: [old] }, record: null, failure: null },
    }),
  );
  assert.match(unattributed, /data-preflight-result="pending"/);
  assert.ok(unattributed.includes("尚未读到卸载记录，不能确认完成"));
  assert.ok(!unattributed.includes("卸载完成"), "只有旧记录时显示为完成");
});

test("双 item 同实例__预检只挂在发起 item 且该行移除后独立读回终态", () => {
  const readyAnswer = uninstallChanges();
  const readyRecord = readyAnswer.items[0];
  const active = preflightOf("uninstall", uninstallPreview(), {
    accepted: { idempotent: false, ref: objectRef("Application", "apps", "notes") },
    result: { pending: false, answer: readyAnswer, record: readyRecord, failure: null },
  });
  const page = appCenterPage({
    installedRows: [instanceRow()],
    upgradesRows: [instanceRow()],
  });
  const html = renderPage(page, { role: "Owner" }, "", null, active);
  assert.equal((html.match(/data-preflight-kind="/g) || []).length, 1, "同一实例在另一个 item 也渲染了预检面板");
  const installedRow = html.indexOf('data-row="row:installed:0"');
  const upgradesRow = html.indexOf('data-row="row:upgrades:0"');
  const panel = html.indexOf('data-preflight-kind="uninstall"');
  assert.ok(
    installedRow >= 0 && upgradesRow > installedRow && panel > installedRow && panel < upgradesRow,
    "预检面板没有只挂在发起 item 的实例行",
  );

  const removed = appCenterPage({
    installedRows: [],
    upgradesRows: [instanceRow()],
  });
  const standalone = renderPage(removed, { role: "Owner" }, "", null, active);
  assert.ok(standalone.includes('data-row="row:upgrades:0"'), "另一 item 的同实例行被误删");
  assert.ok(standalone.includes('class="preflight-standalone"'), "发起 item 的实例行移除后结果没有独立保留");
  assert.match(standalone, /data-preflight-result="ready"/);
  assert.ok(standalone.includes("卸载完成"));
});

test("目录条目按语义渲染__不依赖 entries 标识且保留桌面快捷方式分派", () => {
  const entry = catalogueEntry();
  const cataloguePage = {
    id: "app-center",
    title: "应用中心",
    location: "panel",
    readOnly: false,
    sources: ["computed"],
    items: [
      {
        id: "catalogue",
        label: "可安装应用",
        source: "computed",
        action: "install",
        value: [entry],
      },
    ],
    actions: installedActions,
  };
  const html = renderPage(cataloguePage, { role: "Owner", username: "owner" });
  assert.match(html, /data-catalogue-entry="kos-appstore::whoami"/);
  assert.equal((html.match(/data-install-form=/g) || []).length, 1, "目录条目应生成安装表单");
  assert.ok(html.includes('data-install-form="kos-appstore::whoami"'));
  assert.ok(html.includes("生成安装预检"));
  assert.ok(html.includes("Whoami"));
  assert.ok(html.includes("1.10.0"));
  assert.ok(html.includes(entry.digest));
  assert.ok(html.includes("无声明依赖"));
  assert.ok(html.includes("无额外窗口权限"));
  assert.ok(html.includes("可安装"));
  assert.ok(html.includes("Number of echo server replicas."));
  assert.ok(html.includes("整数 · 1–3 · 默认 1"));
  assert.ok(html.includes('data-install-step="1" aria-current="step"'));

  const desktopItem = {
    id: "shortcuts",
    label: "快捷方式",
    source: "object",
    action: "remove-entry",
    value: desktopPage.items[0].value,
  };
  const desktopHtml = renderItem(desktopItem, { actions: desktopPage.actions, role: "Owner" });
  assert.match(desktopHtml, /data-entry="media-desktop"/);
  assert.ok(!desktopHtml.includes("data-catalogue-entry"), "桌面快捷方式被目录渲染器接管");
});

test("目录条目展示依赖权限与不可安装原因__不生成表单", () => {
  const blocked = catalogueEntry({
    id: "gpu",
    name: "GPU",
    installable: false,
    reason: "缺少能力 gpu",
    dependencies: [{ name: "gpu", version: "v1" }],
    permissions: ["notifications", "clipboard-read"],
    config: [],
  });
  const page = appCenterPage({ entries: [blocked] });
  const html = renderPage(page, { role: "Owner" });
  assert.ok(html.includes("不可安装：缺少能力 gpu"));
  assert.ok(html.includes("gpu v1"));
  assert.ok(html.includes("notifications"));
  assert.ok(html.includes("clipboard-read"));
  assert.ok(!html.includes("data-install-form="), "不可安装条目仍提供了安装表单");
  assert.ok(!html.includes("生成安装预检"));

  const unverified = renderPage(appCenterPage({ entries: [catalogueEntry({ permissions: null })] }), { role: "Owner" });
  assert.ok(unverified.includes("无法验证权限声明"));
  assert.ok(unverified.includes("无法验证声明的权限，不能安装"));
  assert.ok(!unverified.includes("data-install-form="), "权限无法验证的条目仍提供了安装表单");

  const missingConfig = renderPage(
    appCenterPage({ entries: [{ ...catalogueEntry(), config: undefined }] }),
    { role: "Owner" },
  );
  assert.ok(missingConfig.includes("缺少可验证的配置结构，不能安装"));
  assert.ok(!missingConfig.includes("data-install-form="), "缺配置结构的条目仍提供了安装表单");
});

test("显式空配置可以直接预检__仍提供实例和命名空间输入", () => {
  const page = appCenterPage({ entries: [catalogueEntry({ config: [] })] });
  const html = renderPage(page, { role: "Owner" });
  assert.ok(html.includes("此定义显式声明无安装参数，可直接预检。"));
  assert.match(html, /data-install-form="kos-appstore::whoami"/);
  assert.equal((html.match(/<input /g) || []).length, 2, "空配置表单只应有实例名和命名空间两项输入");
  assert.ok(html.includes('data-install-meta="name"'));
  assert.ok(html.includes('data-install-meta="namespace"'));
});

test("无安装权限或只读页面不生成安装表单", () => {
  const entry = catalogueEntry();
  const page = appCenterPage({ entries: [entry], actions: [] });
  const html = renderPage(page, { role: "Guest" });
  assert.ok(html.includes("当前会话没有安装入口"));
  assert.ok(!html.includes("data-install-form="));
  assert.ok(!html.includes("生成安装预检"));

  const readOnly = renderPage(
    { ...page, readOnly: true, readOnlyReason: "页面只读" },
    { role: "Owner" },
  );
  assert.match(readOnly, /data-readonly="true"/);
  assert.ok(!readOnly.includes("data-install-form="));
});

test("敏感字段只写__表单与参数结构都不回显默认值或已填值", () => {
  const secret = {
    name: "apiToken",
    description: "API token.",
    type: "string",
    control: "text",
    required: true,
    sensitive: true,
    default: "must-not-be-used",
  };
  const entry = catalogueEntry({ config: [secret] });
  const html = renderPage(appCenterPage({ entries: [entry] }), { role: "Owner" });
  assert.ok(html.includes('data-install-field="apiToken"'));
  assert.ok(html.includes('type="password"'));
  assert.ok(html.includes("只写"));
  assert.ok(!html.includes("must-not-be-used"), "敏感字段的默认值进入了表单");

  const active = installState({
    stage: "form",
    draft: { name: "whoami", namespace: "apps", fields: { apiToken: "stored-secret" } },
  });
  const filled = installPage(appCenterPage({ entries: [entry] }), { role: "Owner" }, active);
  assert.ok(!filled.includes("stored-secret"), "敏感字段的已填值被回显");
  assert.ok(filled.includes('placeholder="已填写，留空保持不变"'));
});

test("表单校验错误靠近字段且保留已填写的非敏感值", () => {
  const active = installState({
    stage: "form",
    draft: { name: "demo", namespace: "apps", fields: { replicas: "9", image: "custom/image" } },
    errors: { replicas: "取值超出允许范围（1–3）" },
  });
  const html = installPage(appCenterPage(), { role: "Owner" }, active);
  assert.match(html, /data-install-error="replicas"[^>]*>请修正：取值超出允许范围（1–3）/);
  assert.ok(html.includes('value="demo"'));
  assert.ok(html.includes('value="custom/image"'));
  assert.match(html, /data-install-field="replicas"[^>]*aria-invalid="true"[^>]*value="9"/);
});

test("安装计划列出非敏感值、目标命名空间、所有者、权限与对象差异", () => {
  const secret = {
    name: "apiToken",
    description: "API token.",
    type: "string",
    control: "text",
    required: true,
    sensitive: true,
  };
  const entry = catalogueEntry({
    config: [
      ...catalogueEntry().config,
      secret,
    ],
    permissions: ["notifications"],
  });
  const active = installState({
    stage: "plan",
    draft: { name: "whoami-demo", namespace: "apps", fields: { replicas: "2", image: "img", verbose: true, apiToken: "raw-secret" } },
    typedConfig: { replicas: 2, image: "img", verbose: true, apiToken: "raw-secret" },
    target: { name: "whoami-demo", namespace: "apps" },
    manifest: { apiVersion: "kos.tsic.top/v1beta1", kind: "Application" },
    plan: {
      summary: "计划创建 1 个对象，含 raw-secret",
      create: [{ ref: objectRef("Application", "apps", "whoami-demo") }],
      update: [{ ref: objectRef("ConfigMap", "apps", "whoami-demo"), changes: [{ path: "data.mode" }] }],
      delete: [],
      warnings: [{ code: "redacted", message: "预检不回显 raw-secret" }],
    },
  });
  const html = installPage(appCenterPage({ entries: [entry] }), { role: "Owner", username: "owner" }, active);
  assert.ok(html.includes("预检通过 · 尚未创建对象"));
  assert.ok(html.includes("2（整数）"));
  assert.ok(html.includes("是（布尔）"));
  assert.ok(html.includes("img（文本）"));
  assert.ok(html.includes("已设置（不回显）"));
  assert.ok(!html.includes("raw-secret"), "预检结果回显了敏感值");
  assert.ok(html.includes("***"));
  assert.ok(html.includes('data-install-target-namespace="apps"'));
  assert.ok(html.includes("apps/whoami-demo"));
  assert.ok(html.includes("owner"));
  assert.ok(html.includes("notifications"));
  assert.ok(html.includes("Application/apps/whoami-demo"));
  assert.ok(html.includes("data-plan-diff=\"update\""));
  assert.ok(html.includes("data.mode"));
  assert.match(html, /data-install-confirm="kos-appstore::whoami"/);
  assert.ok(html.includes("确认安装"));
  assert.ok(html.includes("返回修改参数"));
  assert.ok(html.includes('data-install-step="2" aria-current="step"'));
});

test("安装计划被拒绝或确认失败时不提供确认并显示原因", () => {
  const refused = installState({
    stage: "plan",
    plan: { create: [], update: [], delete: [], warnings: [] },
    refusal: { code: "capability_missing", message: "缺少能力 gpu" },
    typedConfig: {},
    target: { name: "whoami", namespace: "apps" },
    manifest: { kind: "Application" },
  });
  const refusedHtml = installPage(appCenterPage(), { role: "Owner" }, refused);
  assert.match(refusedHtml, /data-install-refusal="capability_missing"/);
  assert.ok(refusedHtml.includes("缺少能力 gpu"));
  assert.ok(refusedHtml.includes("预检未通过 · 尚未创建对象"));
  assert.ok(!refusedHtml.includes("data-install-confirm="), "被拒绝的计划仍提供确认");
  assert.ok(refusedHtml.includes("返回修改参数"));

  const failed = installState({
    stage: "plan",
    plan: { create: [{ ref: objectRef("Application", "apps", "whoami") }], update: [], delete: [], warnings: [] },
    typedConfig: {},
    target: { name: "whoami", namespace: "apps" },
    manifest: { kind: "Application" },
    confirmFailure: { code: "conflict", message: "同名实例已存在", stage: "apply", status: 409 },
  });
  const failedHtml = installPage(appCenterPage(), { role: "Owner" }, failed);
  assert.match(failedHtml, /data-form-failure="install-confirm" data-code="conflict"/);
  assert.ok(failedHtml.includes("同名实例已存在"));
  assert.match(failedHtml, /data-install-confirm="kos-appstore::whoami"/);
});

test("安装结果区分受理进度、就绪、失败与读回失败", () => {
  const base = {
    stage: "accepted",
    accepted: { idempotent: false, ref: objectRef("Application", "apps", "whoami") },
    target: { name: "whoami", namespace: "apps" },
  };

  const reading = installPage(appCenterPage(), { role: "Owner" }, installState({ ...base, result: null }));
  assert.match(reading, /data-install-accepted="true"/);
  assert.ok(reading.includes("安装已受理"));
  assert.ok(reading.includes("受理不等于成功"));
  assert.ok(reading.includes('data-install-result="reading"'));
  assert.ok(!reading.includes("安装完成"), "未读到结果就报告安装完成");
  assert.ok(reading.includes('data-install-step="3" aria-current="step"'));

  const installing = installPage(
    appCenterPage(),
    { role: "Owner" },
    installState({
      ...base,
      result: {
        row: {
          namespace: "apps",
          name: "whoami",
          phase: "Installing",
          health: "Degraded",
          conditions: [{ type: "Ready", status: "False", reason: "ContainersNotReady", message: "正在启动" }],
        },
      },
    }),
  );
  assert.match(installing, /data-install-result="pending" data-install-phase="Installing"/);
  assert.ok(installing.includes("尚未读到就绪结果，不列为安装成功。"));
  assert.ok(installing.includes("ContainersNotReady"));
  assert.ok(!installing.includes("安装完成"));
  assert.match(installing, /data-install-retry-read="kos-appstore::whoami"/);

  const ready = installPage(
    appCenterPage(),
    { role: "Owner" },
    installState({
      ...base,
      result: { row: { namespace: "apps", name: "whoami", phase: "Ready", health: "Healthy", currentVersion: "1.10.0", conditions: [] } },
    }),
  );
  assert.match(ready, /data-install-result="ready"/);
  assert.ok(ready.includes("安装完成：已就绪"));
  assert.ok(ready.includes("1.10.0"));

  const failed = installPage(
    appCenterPage(),
    { role: "Owner" },
    installState({
      ...base,
      result: {
        row: {
          namespace: "apps",
          name: "whoami",
          phase: "Failed",
          health: "Unavailable",
          conditions: [{ type: "Ready", status: "False", reason: "ImagePullBackOff", message: "镜像拉取失败" }],
        },
      },
    }),
  );
  assert.match(failed, /data-install-result="failed"/);
  assert.ok(failed.includes("安装失败"));
  assert.ok(failed.includes("镜像拉取失败"));
  assert.ok(!failed.includes("安装完成"));

  const failedNoReason = installPage(
    appCenterPage(),
    { role: "Owner" },
    installState({ ...base, result: { row: { namespace: "apps", name: "whoami", phase: "Failed", health: "Unavailable", conditions: [] } } }),
  );
  assert.ok(failedNoReason.includes("控制面未给出失败原因"));

  const waiting = installPage(appCenterPage(), { role: "Owner" }, installState({ ...base, result: { row: null } }));
  assert.match(waiting, /data-install-result="pending"/);
  assert.ok(waiting.includes("等待实例出现"));

  const readFailed = installPage(
    appCenterPage(),
    { role: "Owner" },
    installState({ ...base, result: { failure: { code: "unavailable", message: "页面读取失败", stage: "read" } } }),
  );
  assert.match(readFailed, /data-install-result="read-failed" data-code="unavailable"/);
  assert.ok(readFailed.includes("页面读取失败"));
  assert.match(readFailed, /data-install-retry-read="kos-appstore::whoami"/);
});

test("首次改密界面只显示改密表单并保留错误与提交中状态", () => {
  const html = renderPasswordChange({
    username: "owner",
    error: { code: "invalid_field", message: "当前口令不正确", stage: "validate" },
    pending: true,
  });
  assert.match(html, /data-form="change-password"/);
  assert.ok(html.includes("首次登录必须修改口令"));
  assert.ok(html.includes("owner"));
  assert.ok(html.includes('name="currentPassword"'));
  assert.ok(html.includes('name="newPassword"'));
  assert.ok(html.includes('name="confirmPassword"'));
  assert.ok(html.includes("当前口令不正确"));
  assert.match(html, /data-form-failure="password-change" data-code="invalid_field"/);
  assert.match(html, /type="submit"[^>]*disabled/);
  assert.ok(html.includes('data-action="logout"'));
  assert.ok(!html.includes("data-desktop"));
  assert.ok(!html.includes("data-nav="));
});

// installState builds one install wizard state for a renderer case.
function installState(overrides = {}) {
  return {
    key: "kos-appstore::whoami",
    pageId: "app-center",
    entryId: "whoami",
    entrySource: "kos-appstore",
    stage: "form",
    draft: { name: "whoami", namespace: "apps", fields: {} },
    errors: {},
    plan: null,
    refusal: null,
    failure: null,
    manifest: null,
    typedConfig: null,
    target: null,
    confirming: false,
    confirmFailure: null,
    accepted: null,
    result: null,
    polling: false,
    ...overrides,
  };
}

// installPage renders one app-center page with an active install wizard state.
// renderPage's sixth argument carries page extras (the legacy-removal surfaces)
// and the install wizard state together.
function installPage(page, session, active) {
  return renderPage(page, session, "", null, null, { install: active });
}
