// Anonymous legacy-removal consumption in the browser shell (DASH-C-84,
// DASH-C-86, DASH-C-88): the selections keep the trusted entry's order, a
// handle is exchanged only on an explicit choice, a request is submitted only
// on an explicit confirmation, and only a `succeeded` read-back reports the
// item removed.

import assert from "node:assert/strict";
import test from "node:test";

import { Failure, createApi } from "../../pkg/bff/assets/shell/api.js";
import { createApp } from "../../pkg/bff/assets/shell/app.js";
import { renderPage } from "../../pkg/bff/assets/shell/render.js";
import {
  LEGACY_ERROR,
  LEGACY_EXCHANGE_PATH,
  LEGACY_REQUESTS_PATH,
  LEGACY_SELECTIONS_PATH,
  isValidLegacyRequestId,
  legacyFailureKind,
  legacyRequestId,
  legacyResultPath,
  legacySelectionsOf,
  legacySubmitSideEffectsUnknown,
  legacyUnavailableMessage,
  newLegacyPanel,
  renderLegacyPanel,
  renderLegacyProbe,
  uninstallBlockedReason,
  uninstallHasLegacyBlocker,
  uninstallMergedReasons,
  uninstallOutcomeBlocked,
} from "../../pkg/bff/assets/shell/legacyremoval.js";
import {
  desktopPage,
  installedActions,
  installedPage,
  instanceRow,
  objectRef,
  registry,
  uninstallPreview,
} from "./fixtures.js";
import { elementWith, fakeEventSource, fakeFetch, memoryStorage, reply, waitForHtml } from "./harness.js";

const ownerSession = { username: "owner", role: "Owner", mustChangePassword: false };
const memberSession = { username: "member", role: "Member", mustChangePassword: false };

const SELECTIONS = `POST ${LEGACY_SELECTIONS_PATH}`;
const EXCHANGE = `POST ${LEGACY_EXCHANGE_PATH}`;
const REQUESTS = `POST ${LEGACY_REQUESTS_PATH}`;

function errorReply(status, code, message, extra = {}) {
  return reply(status, {
    error: {
      code,
      message,
      stage: extra.stage || "select",
      objectRef: null,
      retryable: extra.retryable ?? status === 503,
      requires_user_action: extra.requiresUserAction ?? false,
      sideEffects: extra.sideEffects || "none",
    },
  });
}

function surfaces(overrides = {}) {
  return {
    "GET /api/v1/auth/session": () => reply(200, ownerSession),
    "GET /api/v1/pages": () => reply(200, registry),
    "GET /api/v1/desktop": () => reply(200, desktopPage),
    "GET /api/v1/apps": () => reply(200, { items: [], notReady: [] }),
    "GET /api/v1/dock": () => reply(200, { schemaVersion: 1, position: "bottom", autoHide: false, pinned: [], isStored: false, applications: [] }),
    "GET /api/v1/launcher": () => reply(200, { schemaVersion: 1, sort: "recent", applications: [] }),
    "GET /api/v1/desktop/windows": () => reply(200, { windows: [], workspaces: ["main"], currentWorkspace: "main", taskbar: [] }),
    [SELECTIONS]: () => reply(200, { selections: [] }),
    ...overrides,
  };
}

function startShell(routes, { legacyPollMs = 5 } = {}) {
  const { fetch, calls } = fakeFetch(routes);
  const api = createApi({ fetch, document: { cookie: "kos_bff_csrf=csrf-token" } });
  const root = { innerHTML: "" };
  const { EventSource, sources } = fakeEventSource();
  const app = createApp({ api, root, storage: memoryStorage(), EventSource, legacyPollMs });
  return { app, root, calls, sources };
}

function click(attributes) {
  return { target: elementWith(attributes) };
}

function bodyOf(call) {
  return call && call.body ? JSON.parse(call.body) : null;
}

function selectionReads(calls) {
  return calls.filter((call) => call.method === "POST" && call.path === LEGACY_SELECTIONS_PATH);
}

function appContextReads(calls) {
  return selectionReads(calls).filter((call) => {
    const body = bodyOf(call);
    return Boolean(body && body.application);
  });
}

// --- pure helpers and renderers -------------------------------------------

test("legacySelectionsOf 保留原序且不补项", () => {
  assert.deepEqual(
    legacySelectionsOf({ selections: [{ selectionToken: "tok-b" }, { selectionToken: "tok-a" }, { selectionToken: "" }, {}, null] }),
    ["tok-b", "tok-a"],
  );
  assert.deepEqual(legacySelectionsOf({ selections: [] }), []);
  assert.deepEqual(legacySelectionsOf(null), []);
});

test("legacyRequestId 生成公开契约允许且会话内不同的 ID", () => {
  const first = legacyRequestId();
  const second = legacyRequestId();
  assert.ok(isValidLegacyRequestId(first), `ID ${first} 不符合公开规则`);
  assert.ok(isValidLegacyRequestId(second));
  assert.notEqual(first, second);
  assert.ok(isValidLegacyRequestId(legacyRequestId(1, () => 0)));
  assert.equal(isValidLegacyRequestId("bad id"), false);
  assert.equal(isValidLegacyRequestId(""), false);
  assert.equal(legacyResultPath("R_1"), `${LEGACY_REQUESTS_PATH}/R_1`);
});

test("legacyFailureKind 按公开恢复路由归类", () => {
  const kindOf = (status, code) => legacyFailureKind({ status, code, message: "x" });
  assert.equal(kindOf(401, "unauthenticated"), "unauthenticated");
  assert.equal(kindOf(503, LEGACY_ERROR.cutoverPending), "unavailable");
  assert.equal(kindOf(503, LEGACY_ERROR.sourceUnavailable), "unavailable");
  assert.equal(kindOf(503, LEGACY_ERROR.authorizationUnavailable), "unavailable");
  assert.equal(kindOf(503, LEGACY_ERROR.extensionWriteUnavailable), "unavailable");
  assert.equal(kindOf(503, LEGACY_ERROR.acceptanceUnknown), "unknown");
  assert.equal(kindOf(409, LEGACY_ERROR.targetChanged), "target_changed");
  for (const code of [
    LEGACY_ERROR.credentialExpired,
    LEGACY_ERROR.credentialConsumed,
    LEGACY_ERROR.credentialRevoked,
    LEGACY_ERROR.forbidden,
  ]) {
    assert.equal(kindOf(403, code), "denied");
  }
  assert.equal(kindOf(400, "invalid_request"), "failed");
});

test("legacySubmitSideEffectsUnknown 只在明确 none 时视作无副作用", () => {
  assert.equal(legacySubmitSideEffectsUnknown(null), true);
  assert.equal(legacySubmitSideEffectsUnknown(new TypeError("Failed to fetch")), true);
  assert.equal(legacySubmitSideEffectsUnknown({ status: 502, sideEffects: "unknown" }), true);
  assert.equal(legacySubmitSideEffectsUnknown({ status: 502, sideEffects: "" }), true);
  assert.equal(legacySubmitSideEffectsUnknown({ status: 502 }), true);
  assert.equal(legacySubmitSideEffectsUnknown({ status: 503, sideEffects: "none" }), false);
});

test("uninstallBlockedReason 读取合并原因与可见阻塞", () => {
  assert.equal(uninstallBlockedReason(uninstallPreview()), "");
  assert.equal(
    uninstallBlockedReason({
      plan: { blocked: [], warnings: [{ code: "blocked", message: "仍有桌面快捷方式引用阻塞卸载" }] },
    }),
    "仍有桌面快捷方式引用阻塞卸载",
  );
  assert.equal(
    uninstallBlockedReason({
      plan: {
        blocked: [],
        warnings: [{ code: "blocked", message: "the uninstall is blocked by Endpoint apps/web; 仍有桌面快捷方式引用阻塞卸载" }],
      },
    }),
    "仍有桌面快捷方式引用阻塞卸载",
  );
  assert.equal(uninstallBlockedReason({ plan: { blocked: [objectRef("Endpoint", "apps", "web")], warnings: [] } }), "存在未完成项");
  assert.equal(uninstallBlockedReason({ plan: {}, refusal: { code: "uninstallBlocked", message: "阻塞原因" } }), "阻塞原因");
});

test("uninstallMergedReasons 提取受限引用合并原因", () => {
  assert.deepEqual(
    uninstallMergedReasons("the uninstall is blocked by Endpoint apps/web; 仍有桌面快捷方式引用阻塞卸载; 仍有扩展对象引用阻塞卸载"),
    ["仍有桌面快捷方式引用阻塞卸载", "仍有扩展对象引用阻塞卸载"],
  );
  assert.deepEqual(uninstallMergedReasons("the uninstall is blocked by Endpoint apps/web"), []);
});

test("uninstallHasLegacyBlocker 区分桌面阻塞与单纯冲突拒绝", () => {
  assert.equal(uninstallHasLegacyBlocker({ plan: { blocked: [objectRef("DesktopEntry", "apps", "old")] } }), true);
  assert.equal(
    uninstallHasLegacyBlocker({
      plan: { blocked: [], warnings: [{ code: "blocked", message: "仍有桌面快捷方式引用阻塞卸载" }] },
    }),
    true,
  );
  assert.equal(
    uninstallHasLegacyBlocker({ plan: { blocked: [], warnings: [] }, refusal: { code: "uninstallBlocked", message: "阻塞" } }),
    true,
  );
  assert.equal(
    uninstallHasLegacyBlocker({ plan: { blocked: [], warnings: [] }, refusal: { code: "conflictingChange", message: "冲突" } }),
    false,
  );
});

test("uninstallOutcomeBlocked 识别仅剩合并原因的受阻行", () => {
  assert.deepEqual(uninstallOutcomeBlocked({ uninstall: { blocked: [] } }), { blocked: false, reason: "" });
  assert.deepEqual(
    uninstallOutcomeBlocked({ uninstall: { blocked: [objectRef("Endpoint", "apps", "web")] } }),
    { blocked: true, reason: "" },
  );
  const hidden = uninstallOutcomeBlocked({
    uninstall: { blocked: [], stalled: false },
    conditions: [{ type: "UninstallBlocked", status: "True", message: "仍有桌面快捷方式引用阻塞卸载" }],
  });
  assert.deepEqual(hidden, { blocked: true, reason: "仍有桌面快捷方式引用阻塞卸载" });
  const reconciled = uninstallOutcomeBlocked({
    uninstall: { blocked: [] },
    conditions: [{ type: "Reconciled", status: "False", reason: "UninstallBlocked", message: "仍有桌面快捷方式引用阻塞卸载" }],
  });
  assert.deepEqual(reconciled, { blocked: true, reason: "仍有桌面快捷方式引用阻塞卸载" });
  const accepted = uninstallOutcomeBlocked({
    uninstall: { blocked: [] },
    conditions: [{ type: "Ready", status: "True", message: "ready" }],
  });
  assert.deepEqual(accepted, { blocked: false, reason: "" });
});

test("legacyUnavailableMessage 优先显示控制面可披露原因", () => {
  assert.equal(
    legacyUnavailableMessage(LEGACY_ERROR.sourceUnavailable, { message: "来源暂不可读" }, "回退"),
    "来源暂不可读",
  );
  assert.equal(legacyUnavailableMessage(LEGACY_ERROR.cutoverPending, { message: "" }, "回退"), "旧快捷方式的清理尚未完成。");
  assert.equal(legacyUnavailableMessage("other", { message: "" }, "回退"), "回退");
});

test("桌面管理区按原序渲染选项，不显示令牌且默认折叠", () => {
  const surface = newLegacyPanel({ scope: "desktop" });
  surface.phase = "ready";
  surface.selections = ["tok-secret-b", "tok-secret-a"];
  const collapsed = renderLegacyPanel(surface);
  assert.ok(collapsed.includes("本人快捷方式"));
  assert.ok(collapsed.includes("更多操作 ▾"));
  assert.ok(collapsed.includes("遗留快捷方式无法启动，可逐条移除。"));
  assert.ok(!collapsed.includes("移除选项 1"), "未展开就呈现了选项");
  assert.ok(!collapsed.includes("tok-secret"), "渲染泄露了选择令牌");

  surface.expanded = true;
  const expanded = renderLegacyPanel(surface);
  const first = expanded.indexOf("移除选项 1");
  const second = expanded.indexOf("移除选项 2");
  assert.ok(first > 0 && second > first, "选项没有按原序编号");
  assert.ok(expanded.includes('data-legacy-choice="desktop" data-legacy-index="0"'));
  assert.ok(expanded.includes('data-legacy-choice="desktop" data-legacy-index="1"'));
  assert.ok(!expanded.includes("已移除所选快捷方式"));
});

test("目标面板保留实例标题并按状态呈现回程与确认", () => {
  const surface = newLegacyPanel({
    scope: "target",
    identity: { namespace: "apps", name: "app-i" },
    source: "preflight",
    key: "row:installed:0:uninstall",
    backLabel: "返回卸载预检",
  });
  surface.phase = "ready";
  surface.selections = ["tok-1"];
  const choices = renderLegacyPanel(surface);
  assert.ok(choices.includes("本人快捷方式 · apps/app-i"));
  assert.ok(choices.includes("返回卸载预检"));
  assert.ok(choices.includes("移除选项 1"));
  assert.ok(!choices.includes("移除选项 2"));

  surface.choiceIndex = 0;
  surface.busy = "exchange";
  const exchanging = renderLegacyPanel(surface);
  assert.ok(exchanging.includes("正在准备移除…"));
  assert.ok(!exchanging.includes('data-legacy-confirm="target"'), "句柄未就绪就提供了确认");

  surface.busy = "";
  surface.handle = "handle-1";
  const confirm = renderLegacyPanel(surface);
  assert.ok(confirm.includes("移除选项 1？"));
  assert.ok(confirm.includes("只移除所选快捷方式。程序和卷不受影响。"));
  assert.ok(confirm.includes('data-legacy-cancel="target"'));
  assert.ok(confirm.includes('data-legacy-confirm="target"'));
  assert.ok(!confirm.includes("handle-1"), "句柄出现在页面文本中");

  surface.busy = "submit";
  const submitting = renderLegacyPanel(surface);
  assert.match(submitting, /data-legacy-confirm="target" disabled[^>]*>正在提交…</);

  surface.busy = "result";
  surface.result = { state: "accepted" };
  const accepted = renderLegacyPanel(surface);
  assert.ok(accepted.includes("移除请求已受理"));
  assert.ok(accepted.includes("正在核对移除结果…"));
  assert.ok(!accepted.includes("已移除所选快捷方式"));
  assert.ok(!accepted.includes('data-legacy-confirm="target"'), "受理后仍提供确认");
});

test("管理区错误状态提示可披露原因且不显示选项或成功", () => {
  const unavailable = newLegacyPanel({ scope: "desktop" });
  unavailable.phase = "unavailable";
  unavailable.message = "桌面条目尚未盘点完毕";
  const pendingHTML = renderLegacyPanel(unavailable);
  assert.ok(pendingHTML.includes("快捷方式暂不可用"));
  assert.ok(pendingHTML.includes("桌面条目尚未盘点完毕"));
  assert.ok(pendingHTML.includes('data-legacy-retry="desktop"'));
  assert.ok(!pendingHTML.includes("移除选项"));
  assert.ok(!pendingHTML.includes("已移除"));

  const stale = newLegacyPanel({ scope: "desktop" });
  stale.phase = "stale";
  assert.ok(renderLegacyPanel(stale).includes("选项已变更，请重新选择。"));

  const unknown = newLegacyPanel({ scope: "desktop" });
  unknown.phase = "unknown";
  unknown.resume = "submit";
  const unknownHTML = renderLegacyPanel(unknown);
  assert.ok(unknownHTML.includes("无法确认移除结果"));
  assert.ok(unknownHTML.includes("重新读取结果"));
  assert.ok(unknownHTML.includes("重试原请求"));
  assert.ok(!unknownHTML.includes("已移除"));

  const denied = newLegacyPanel({ scope: "desktop" });
  denied.phase = "denied";
  assert.ok(renderLegacyPanel(denied).includes("请求未获授权。"));

  const removed = newLegacyPanel({ scope: "desktop" });
  removed.phase = "removed";
  removed.message = "执行身份拒绝";
  const removedHTML = renderLegacyPanel(removed);
  assert.ok(removedHTML.includes("未能移除"));
  assert.ok(removedHTML.includes("执行身份拒绝"));
  assert.ok(!removedHTML.includes("已移除所选快捷方式"));

  const failed = newLegacyPanel({ scope: "desktop" });
  failed.phase = "failed";
  failed.message = "请求失败";
  assert.ok(renderLegacyPanel(failed).includes("无法完成"));

  const loading = newLegacyPanel({ scope: "target" });
  assert.ok(renderLegacyPanel(loading).includes("正在读取本人快捷方式…"));
  assert.ok(renderLegacyPanel(newLegacyPanel({ scope: "desktop" })) === "");
});

test("桌面读完零项省去管理区，成功移除最后一项仍保留成功提示", () => {
  const surface = newLegacyPanel({ scope: "desktop" });
  surface.phase = "ready";
  surface.selections = [];
  assert.equal(renderLegacyPanel(surface), "");
  surface.notice = "succeeded";
  const done = renderLegacyPanel(surface);
  assert.ok(done.includes("已移除所选快捷方式"));
  assert.ok(!done.includes("更多操作"));

  const target = newLegacyPanel({ scope: "target", identity: { namespace: "apps", name: "app-i" } });
  target.phase = "ready";
  const empty = renderLegacyPanel(target);
  assert.ok(empty.includes("没有可移除的旧快捷方式。"));
  assert.ok(empty.includes("本人快捷方式 · apps/app-i"));
});

test("renderLegacyProbe 仅在读到本人获准项时给出管理入口", () => {
  assert.equal(renderLegacyProbe(null), "");
  assert.ok(renderLegacyProbe({ phase: "loading" }, { scope: "preflight" }).includes("正在核对本人可移除的快捷方式"));
  const unavailable = renderLegacyProbe({ phase: "unavailable", message: "桌面条目尚未盘点完毕" }, { scope: "preflight" });
  assert.ok(unavailable.includes("快捷方式暂不可用"));
  assert.ok(unavailable.includes('data-legacy-probe-retry="preflight"'));
  const failed = renderLegacyProbe({ phase: "failed", message: "来源不可用" }, { scope: "outcome", row: "row:installed:0" });
  assert.ok(failed.includes("来源不可用"));
  assert.ok(failed.includes('data-legacy-row="row:installed:0"'));
  const readyEmpty = renderLegacyProbe({ phase: "ready", selections: [] }, { scope: "preflight" });
  assert.equal(readyEmpty, "");
  const ready = renderLegacyProbe({ phase: "ready", selections: ["tok-1"] }, { scope: "outcome", row: "row:installed:0" });
  assert.ok(ready.includes("遗留快捷方式及其引用仍在。系统未代为移除。"));
  assert.ok(ready.includes('data-legacy-open="outcome" data-legacy-row="row:installed:0"'));
  assert.ok(ready.includes("管理本人的快捷方式"));
  assert.ok(!ready.includes("tok-1"));
});

test("卸载成功提示只在同一实例 UID 上呈现", () => {
  const row = instanceRow();
  row.value.uid = "uid-old";
  row.value.phase = "Uninstalling";
  row.value.uninstall = { blocked: [], stalled: false };
  const page = installedPage({ rows: [row] });
  const same = renderPage(page, { role: "Owner" }, "", null, null, {
    uninstallNotice: { "row:installed:0": { message: "已移除所选快捷方式。", rowUid: "uid-old" } },
  });
  assert.ok(same.includes('data-outcome-notice="succeeded"'));
  assert.ok(same.includes("已移除所选快捷方式。"));
  const different = renderPage(page, { role: "Owner" }, "", null, null, {
    uninstallNotice: { "row:installed:0": { message: "已移除所选快捷方式。", rowUid: "uid-new" } },
  });
  assert.ok(!different.includes('data-outcome-notice="succeeded"'), "同名新实例继承了上一实例的成功提示");
});

test("Failure 读取公开错误包的 snake_case 恢复标志", () => {
  const failure = new Failure(403, {
    error: {
      code: LEGACY_ERROR.credentialExpired,
      message: "凭据已过期",
      retryable: false,
      requires_user_action: true,
      sideEffects: "none",
    },
  });
  assert.equal(failure.requiresUserAction, true);
  assert.equal(failure.sideEffects, "none");
  assert.equal(failure.retryable, false);
});

// --- desktop surface ------------------------------------------------------

test("桌面本人快捷方式__按原序消费选择，明确选择才换取、明确确认才提交", async () => {
  let reads = 0;
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      return reply(200, reads === 1
        ? { selections: [{ selectionToken: "tok-b" }, { selectionToken: "tok-a" }] }
        : { selections: [] });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-b" }),
    [REQUESTS]: (call) => {
      const requestId = bodyOf(call).requestId;
      return reply(202, {
        requestId,
        resultPath: legacyResultPath(requestId),
        observedAt: "2026-12-24T16:00:00Z",
        state: "accepted",
      });
    },
  });
  const { app, root, calls } = startShell(routes, { legacyPollMs: 60000 });

  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  assert.ok(root.innerHTML.includes("更多操作"));
  assert.equal(selectionReads(calls).length, 1);
  assert.equal(calls.filter((call) => call.path === LEGACY_EXCHANGE_PATH).length, 0, "仅读取就换取了句柄");
  assert.equal(calls.filter((call) => call.path === LEGACY_REQUESTS_PATH).length, 0, "仅读取就提交了移除");

  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  assert.ok(root.innerHTML.includes("移除选项 1"));
  assert.ok(root.innerHTML.includes("移除选项 2"));
  assert.ok(root.innerHTML.indexOf("移除选项 1") < root.innerHTML.indexOf("移除选项 2"));
  assert.equal(calls.filter((call) => call.path === LEGACY_EXCHANGE_PATH).length, 0, "展开就换取了句柄");

  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes("移除选项 1？"), "确认面板");
  const exchanges = calls.filter((call) => call.method === "POST" && call.path === LEGACY_EXCHANGE_PATH);
  assert.equal(exchanges.length, 1, "选择没有换取一次句柄");
  assert.deepEqual(bodyOf(exchanges[0]), { selectionToken: "tok-b" });
  assert.ok(!root.innerHTML.includes("tok-b"), "页面文本泄露了选择令牌");
  assert.ok(!root.innerHTML.includes("handle-b"), "页面文本泄露了句柄");
  assert.equal(calls.filter((call) => call.path === LEGACY_REQUESTS_PATH).length, 0, "未确认就提交了移除");

  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("移除请求已受理"), "受理提示");
  const submit = calls.find((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH);
  assert.ok(submit, "确认没有提交移除");
  const body = bodyOf(submit);
  assert.equal(body.legacyRemovalHandle, "handle-b");
  assert.ok(isValidLegacyRequestId(body.requestId), `浏览器请求 ID ${body.requestId} 不符合规则`);
  assert.ok(!root.innerHTML.includes("已移除所选快捷方式"), "202 accepted 被报告为移除完成");
  assert.ok(!root.innerHTML.includes("handle-b"));
  assert.ok(!root.innerHTML.includes(body.requestId), "结果读回地址泄露了请求 ID");
});

test("桌面遗留移除__读回 succeeded 才报告完成并刷新选项，原请求 ID 不变", async () => {
  let reads = 0;
  let resultReads = 0;
  let submittedID = "";
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      return reply(200, { selections: reads === 1 ? [{ selectionToken: "tok-1" }] : [{ selectionToken: "tok-2" }] });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: (call) => {
      submittedID = bodyOf(call).requestId;
      routes["GET " + legacyResultPath(submittedID)] = () => {
        resultReads += 1;
        return reply(200, {
          requestId: submittedID,
          resultPath: legacyResultPath(submittedID),
          observedAt: "2026-12-24T16:00:01Z",
          state: resultReads === 1 ? "accepted" : "succeeded",
        });
      };
      return reply(200, {
        requestId: submittedID,
        resultPath: legacyResultPath(submittedID),
        observedAt: "2026-12-24T16:00:00Z",
        state: "accepted",
      });
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(
    root,
    (html) => html.includes("已移除所选快捷方式") && html.includes("更多操作 ▾"),
    "移除成功并收起管理区",
  );
  assert.ok(resultReads >= 2, "受理后没有按原请求读回终态");
  assert.ok(!root.innerHTML.includes("移除选项 1"), "桌面移除成功后没有收起旧选项");
  assert.ok(root.innerHTML.indexOf("已移除所选快捷方式") < root.innerHTML.indexOf("更多操作 ▾"));
  assert.equal(selectionReads(calls).length, 2, "成功后没有重新读取选项");
  assert.equal(calls.filter((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH).length, 1, "读回终态又提交了一次");
  assert.equal(calls.filter((call) => call.method === "GET").at(-1).path, legacyResultPath(submittedID));
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  assert.ok(root.innerHTML.includes("移除选项 1"), "再次展开没有呈现重读后的剩余选项");
});

test("桌面遗留移除__最后一项成功后面板消失且保留成功提示", async () => {
  let reads = 0;
  let submittedID = "";
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      return reply(200, { selections: reads === 1 ? [{ selectionToken: "tok-1" }] : [] });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: (call) => {
      submittedID = bodyOf(call).requestId;
      routes["GET " + legacyResultPath(submittedID)] = () => reply(200, {
        requestId: submittedID,
        resultPath: legacyResultPath(submittedID),
        observedAt: "2026-12-24T16:00:01Z",
        state: "succeeded",
      });
      return reply(202, {
        requestId: submittedID,
        resultPath: legacyResultPath(submittedID),
        observedAt: "2026-12-24T16:00:00Z",
        state: "accepted",
      });
    },
  });
  const { app, root } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(
    root,
    (html) => html.includes("已移除所选快捷方式") && !html.includes("本人快捷方式"),
    "最后一项移除成功",
  );
  assert.ok(!root.innerHTML.includes("更多操作"), "零项后仍显示管理区入口");
  assert.ok(!root.innerHTML.includes("移除选项"), "零项后仍显示旧选项");
});

test("桌面遗留移除__成功后重读选项失败仍保留成功提示", async () => {
  let reads = 0;
  let submittedID = "";
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      if (reads === 1) return reply(200, { selections: [{ selectionToken: "tok-1" }] });
      return errorReply(503, LEGACY_ERROR.cutoverPending, "桌面条目尚未盘点完毕", { stage: "select" });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: (call) => {
      submittedID = bodyOf(call).requestId;
      routes["GET " + legacyResultPath(submittedID)] = () => reply(200, {
        requestId: submittedID,
        resultPath: legacyResultPath(submittedID),
        observedAt: "2026-12-24T16:00:01Z",
        state: "succeeded",
      });
      return reply(202, {
        requestId: submittedID,
        resultPath: legacyResultPath(submittedID),
        observedAt: "2026-12-24T16:00:00Z",
        state: "accepted",
      });
    },
  });
  const { app, root } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(
    root,
    (html) => html.includes("已移除所选快捷方式") && html.includes("桌面条目尚未盘点完毕"),
    "成功提示与重读失败并存",
  );
  assert.ok(root.innerHTML.includes('data-legacy-retry="desktop"'));
  assert.ok(!root.innerHTML.includes("移除选项 1"), "重读失败仍呈现旧选项");
});

test("桌面遗留移除__200 failed 不报告成功且不再重试同一删除", async () => {
  const routes = surfaces({
    [SELECTIONS]: () => reply(200, { selections: [{ selectionToken: "tok-1" }] }),
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: () => reply(200, {
      requestId: "R-failed",
      resultPath: legacyResultPath("R-failed"),
      observedAt: "2026-12-24T16:00:00Z",
      state: "failed",
      error: {
        code: LEGACY_ERROR.extensionWriteUnavailable,
        message: "执行身份已确认失败",
        stage: "execute",
        objectRef: null,
        retryable: false,
        requires_user_action: true,
        sideEffects: "none",
      },
    }),
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("执行身份已确认失败"), "失败终态");
  assert.ok(root.innerHTML.includes("未能移除"));
  assert.ok(!root.innerHTML.includes("已移除所选快捷方式"), "failed 终态被报告为移除完成");
  assert.equal(calls.filter((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH).length, 1);
  assert.equal(
    calls.filter((call) => call.method === "GET" && call.path.startsWith(LEGACY_REQUESTS_PATH)).length,
    0,
    "失败终态仍自动读取结果",
  );
  assert.ok(root.innerHTML.includes('data-legacy-retry="desktop"'));
});

test("桌面遗留移除__目标变化 409 丢弃选择并重新读取", async () => {
  let reads = 0;
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      return reply(200, { selections: reads === 1 ? [{ selectionToken: "tok-old" }] : [{ selectionToken: "tok-new" }] });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: () => errorReply(409, LEGACY_ERROR.targetChanged, "目标版本已变化", {
      stage: "submit",
      retryable: false,
      requiresUserAction: true,
    }),
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("选项已变更，请重新选择。"), "目标变化提示");
  assert.ok(!root.innerHTML.includes("已移除所选快捷方式"));
  assert.ok(!root.innerHTML.includes("移除选项 1"), "目标变化后仍保留旧选项");
  await app.handleClick(click({ "data-legacy-retry": "desktop" }));
  await waitForHtml(
    root,
    (html) => html.includes("更多操作") && html.includes("移除选项 1"),
    "重新读取后的选项",
  );
  assert.equal(selectionReads(calls).length, 2, "目标变化后没有重新读取选择");
});

test("桌面遗留移除__切换门 503 不返回空选项，重试只重读原范围", async () => {
  let reads = 0;
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      if (reads === 1) {
        return errorReply(503, LEGACY_ERROR.cutoverPending, "桌面条目尚未盘点完毕", { stage: "select" });
      }
      return reply(200, { selections: [{ selectionToken: "tok-1" }] });
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("快捷方式暂不可用"), "切换中提示");
  assert.ok(root.innerHTML.includes("桌面条目尚未盘点完毕"));
  assert.ok(root.innerHTML.includes('data-legacy-retry="desktop"'));
  assert.ok(!root.innerHTML.includes("移除选项 1"));
  assert.ok(!root.innerHTML.includes('data-legacy-choice="desktop"'), "故障被呈现为空集合");
  await app.handleClick(click({ "data-legacy-retry": "desktop" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "重试后的管理区");
  assert.equal(selectionReads(calls).length, 2);
  assert.equal(calls.filter((call) => call.method !== "GET" && call.path !== LEGACY_SELECTIONS_PATH).length, 0, "重试重复了写操作");
});

test("桌面遗留移除__换取句柄暂不可核实授权时保留原令牌重试同一步", async () => {
  let exchanges = 0;
  const routes = surfaces({
    [SELECTIONS]: () => reply(200, { selections: [{ selectionToken: "selected-token-1" }] }),
    [EXCHANGE]: () => {
      exchanges += 1;
      if (exchanges === 1) {
        return errorReply(503, LEGACY_ERROR.authorizationUnavailable, "暂时无法核实授权", { stage: "exchange" });
      }
      return reply(200, { legacyRemovalHandle: "handle-1" });
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes("暂时无法核实授权"), "授权暂不可用提示");
  assert.ok(!root.innerHTML.includes('data-legacy-confirm="desktop"'), "未取得句柄就提供了确认");
  assert.equal(calls.filter((call) => call.path === LEGACY_REQUESTS_PATH).length, 0);
  await app.handleClick(click({ "data-legacy-retry": "desktop" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "重试后的确认控件");
  const bodies = calls
    .filter((call) => call.method === "POST" && call.path === LEGACY_EXCHANGE_PATH)
    .map((call) => bodyOf(call));
  assert.equal(bodies.length, 2);
  assert.deepEqual(bodies[0], { selectionToken: "selected-token-1" });
  assert.deepEqual(bodies[1], { selectionToken: "selected-token-1" });
  assert.equal(selectionReads(calls).length, 1, "授权暂不可用不应重读并更换选择");
});

test("桌面遗留移除__受理未确认只按原请求 ID 读回，不新提交换 ID", async () => {
  let submittedID = "";
  let resultReads = 0;
  const routes = surfaces({
    [SELECTIONS]: () => reply(200, { selections: [{ selectionToken: "tok-1" }] }),
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: (call) => {
      submittedID = bodyOf(call).requestId;
      routes["GET " + legacyResultPath(submittedID)] = () => {
        resultReads += 1;
        return reply(200, {
          requestId: submittedID,
          resultPath: legacyResultPath(submittedID),
          observedAt: "2026-12-24T16:00:01Z",
          state: "succeeded",
        });
      };
      return errorReply(503, LEGACY_ERROR.acceptanceUnknown, "受理尚未确认", {
        stage: "submit",
        retryable: true,
        sideEffects: "unknown",
      });
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("无法确认移除结果"), "受理未确认提示");
  assert.ok(root.innerHTML.includes('data-legacy-retry-result="desktop"'));
  assert.ok(root.innerHTML.includes('data-legacy-resubmit="desktop"'));
  assert.ok(!root.innerHTML.includes("已移除所选快捷方式"));
  assert.equal(calls.filter((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH).length, 1);
  app.closeOverlays();
  assert.ok(root.innerHTML.includes("无法确认移除结果"), "Escape 丢弃了受理未确认的请求");
  assert.equal(selectionReads(calls).length, 1, "Escape 重读了选项");
  await app.handleClick(click({ "data-legacy-retry-result": "desktop" }));
  await waitForHtml(root, (html) => html.includes("已移除所选快捷方式"), "读回成功");
  assert.equal(resultReads, 1);
  assert.equal(calls.filter((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH).length, 1, "读回结果又提交了");
  assert.ok(calls.some((call) => call.method === "GET" && call.path === legacyResultPath(submittedID)));
});

test("桌面遗留移除__提交断网保留原句柄和请求 ID 可原样重试", async () => {
  let attempts = 0;
  const routes = surfaces({
    [SELECTIONS]: () => reply(200, { selections: [{ selectionToken: "tok-net" }] }),
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-net" }),
    [REQUESTS]: (call) => {
      attempts += 1;
      if (attempts === 1) throw new TypeError("Failed to fetch");
      const body = bodyOf(call);
      return reply(200, {
        requestId: body.requestId,
        resultPath: legacyResultPath(body.requestId),
        observedAt: "2026-12-24T16:00:01Z",
        state: "succeeded",
      });
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("无法确认移除结果"), "提交断网未确认");
  assert.ok(root.innerHTML.includes('data-legacy-retry-result="desktop"'));
  assert.ok(root.innerHTML.includes('data-legacy-resubmit="desktop"'));
  assert.ok(!root.innerHTML.includes("已移除所选快捷方式"));
  assert.equal(selectionReads(calls).length, 1, "提交断网重读了选择并更换请求");
  await app.handleClick(click({ "data-legacy-resubmit": "desktop" }));
  await waitForHtml(root, (html) => html.includes("已移除所选快捷方式"), "原请求重试成功");
  const submits = calls.filter((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH);
  assert.equal(submits.length, 2, "断网重试应原样再次提交");
  assert.deepEqual(bodyOf(submits[1]), bodyOf(submits[0]), "断网重试更换了请求 ID 或句柄");
  assert.equal(bodyOf(submits[0]).legacyRemovalHandle, "handle-net");
});

test("桌面遗留移除__提交 502 副作用未知按原请求 ID 读回", async () => {
  let submittedID = "";
  let resultReads = 0;
  const routes = surfaces({
    [SELECTIONS]: () => reply(200, { selections: [{ selectionToken: "tok-502" }] }),
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-502" }),
    [REQUESTS]: (call) => {
      submittedID = bodyOf(call).requestId;
      routes["GET " + legacyResultPath(submittedID)] = () => {
        resultReads += 1;
        return reply(200, {
          requestId: submittedID,
          resultPath: legacyResultPath(submittedID),
          observedAt: "2026-12-24T16:00:01Z",
          state: "succeeded",
        });
      };
      return errorReply(502, "internal", "控制面不可达", {
        stage: "submit",
        retryable: true,
        requiresUserAction: false,
        sideEffects: "unknown",
      });
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("无法确认移除结果"), "提交 502 未确认");
  assert.ok(root.innerHTML.includes('data-legacy-retry-result="desktop"'));
  assert.ok(root.innerHTML.includes('data-legacy-resubmit="desktop"'));
  assert.ok(!root.innerHTML.includes("已移除所选快捷方式"));
  assert.equal(selectionReads(calls).length, 1, "提交 502 重读了选择并更换请求");
  await app.handleClick(click({ "data-legacy-retry-result": "desktop" }));
  await waitForHtml(root, (html) => html.includes("已移除所选快捷方式"), "按原 ID 读回成功");
  assert.equal(resultReads, 1);
  const submits = calls.filter((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH);
  assert.equal(submits.length, 1, "读回结果又提交了一次");
  assert.ok(calls.some((call) => call.method === "GET" && call.path === legacyResultPath(submittedID)));
});

test("桌面遗留移除__读回记录暂不可读时可重试原请求", async () => {
  let submittedID = "";
  let allowResubmit = false;
  const routes = surfaces({
    [SELECTIONS]: () => reply(200, { selections: [{ selectionToken: "tok-1" }] }),
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: (call) => {
      submittedID = bodyOf(call).requestId;
      if (!allowResubmit) {
        return errorReply(503, LEGACY_ERROR.acceptanceUnknown, "受理尚未确认", { stage: "submit" });
      }
      return reply(202, {
        requestId: submittedID,
        resultPath: legacyResultPath(submittedID),
        observedAt: "2026-12-24T16:00:02Z",
        state: "accepted",
      });
    },
  });
  const { app, root, calls } = startShell(routes, { legacyPollMs: 60000 });
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("无法确认移除结果"), "受理未确认提示");
  routes["GET " + legacyResultPath(submittedID)] = () =>
    errorReply(403, LEGACY_ERROR.forbidden, "没有可读回的受理记录", { stage: "result", retryable: false, requiresUserAction: true });
  await app.handleClick(click({ "data-legacy-retry-result": "desktop" }));
  await waitForHtml(root, (html) => html.includes("尚未读到受理记录，可按原请求重试。"), "可按原请求重试");
  allowResubmit = true;
  await app.handleClick(click({ "data-legacy-resubmit": "desktop" }));
  await waitForHtml(root, (html) => html.includes("移除请求已受理"), "原请求重试后的受理");
  const submits = calls.filter((call) => call.method === "POST" && call.path === LEGACY_REQUESTS_PATH);
  assert.equal(submits.length, 2, "原请求重试应使用同一绑定再提交一次");
  assert.deepEqual(bodyOf(submits[1]), bodyOf(submits[0]), "原请求重试更换了请求 ID 或句柄");
});

test("桌面遗留移除__凭据失效返回通用拒绝并撤下旧选择", async () => {
  const routes = surfaces({
    [SELECTIONS]: () => reply(200, { selections: [{ selectionToken: "tok-1" }] }),
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [REQUESTS]: () => errorReply(403, LEGACY_ERROR.credentialExpired, "凭据已过期", {
      stage: "submit",
      retryable: false,
      requiresUserAction: true,
    }),
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "desktop" }));
  await waitForHtml(root, (html) => html.includes("请求未获授权。"), "通用拒绝");
  assert.ok(!root.innerHTML.includes("移除选项 1"), "凭据失效后仍保留旧选择");
  assert.ok(!root.innerHTML.includes("已移除所选快捷方式"));
  await app.handleClick(click({ "data-legacy-retry": "desktop" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "重新读取的选择");
  assert.equal(selectionReads(calls).length, 2);
});

test("取消已选选项__丢弃句柄并重读新令牌，不提交", async () => {
  let reads = 0;
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      return reply(200, { selections: [{ selectionToken: `tok-${reads}` }] });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-cancel": "desktop" }));
  await waitForHtml(root, (html) => html.includes("移除选项 1"), "取消后的选项");
  assert.ok(!root.innerHTML.includes('data-legacy-confirm="desktop"'), "取消后仍提供确认");
  assert.ok(!root.innerHTML.includes('data-legacy-confirm-panel="desktop"'));
  assert.equal(selectionReads(calls).length, 2, "取消后没有重读新令牌");
  assert.equal(calls.filter((call) => call.path === LEGACY_REQUESTS_PATH).length, 0, "取消仍提交了移除");
});

test("取消读取时遇到 401 回到登录表单并清除原会话面板", async () => {
  let reads = 0;
  const routes = surfaces({
    [SELECTIONS]: () => {
      reads += 1;
      if (reads === 1) return reply(200, { selections: [{ selectionToken: "tok-1" }] });
      return errorReply(401, "unauthenticated", "会话无效或已过期", { stage: "authenticate", retryable: false });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
  });
  const { app, root } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.handleClick(click({ "data-legacy-cancel": "desktop" }));
  await waitForHtml(root, (html) => html.includes('data-form="login"'), "回到登录表单");
  assert.equal(app.state.legacy, null);
  assert.equal(app.state.targetLegacy, null);
});

test("非 Owner 与零项读取不显示本人快捷方式管理区", async () => {
  const member = startShell(surfaces({
    "GET /api/v1/auth/session": () => reply(200, memberSession),
  }));
  await member.app.start();
  assert.ok(!member.root.innerHTML.includes("本人快捷方式"));
  assert.equal(selectionReads(member.calls).length, 0, "非 Owner 仍读取了匿名选择");

  const empty = startShell(surfaces());
  await empty.app.start();
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.equal(selectionReads(empty.calls).length, 1);
  assert.ok(!empty.root.innerHTML.includes("本人快捷方式"), "成功读到零项仍显示管理区");
});

test("选择读取遇到 503 来源不可用与未知 500 均不显示空选项", async () => {
  const source = startShell(surfaces({
    [SELECTIONS]: () => errorReply(503, LEGACY_ERROR.sourceUnavailable, "无法读取快捷方式来源", { stage: "select" }),
  }));
  await source.app.start();
  await waitForHtml(source.root, (html) => html.includes("无法读取快捷方式来源"), "来源不可用提示");
  assert.ok(!source.root.innerHTML.includes('data-legacy-choice="desktop"'));
  assert.ok(source.root.innerHTML.includes('data-legacy-notice="unavailable"'));

  const failed = startShell(surfaces({
    [SELECTIONS]: () => errorReply(500, "internal", "内部错误", { stage: "select", retryable: false }),
  }));
  await failed.app.start();
  await waitForHtml(failed.root, (html) => html.includes("内部错误"), "其他失败提示");
  assert.ok(failed.root.innerHTML.includes('data-legacy-retry="desktop"'));
});

// --- program management entry ---------------------------------------------

const appCenterRegistry = {
  items: [
    { id: "desktop", title: "桌面", location: "desktop", sources: ["object", "local"], items: [], actions: desktopPage.actions },
    { id: "app-center", title: "应用中心", location: "panel", sources: ["computed"], items: [], actions: installedActions },
  ],
};

function uninstallTrigger() {
  return {
    "data-row-preflight": "uninstall",
    "data-preflight-row": "row:installed:0",
    "data-row-path": "/api/v1/instances/apps/notes/uninstall-preflight",
    "data-name": "notes",
    "data-namespace": "apps",
  };
}

function appCenterRoutes({ preview, selections, extra = {} }) {
  const row = instanceRow();
  row.value.uid = "uid-notes";
  return surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage({ rows: [row] })),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-notes", resourceVersion: "17" } } }),
    "GET /api/v1/instances/apps/notes/changes": () => reply(200, { observedAt: "2026-12-16T19:20:00Z", items: [] }),
    "POST /api/v1/instances/apps/notes/uninstall-preflight": () => reply(200, preview()),
    [SELECTIONS]: (call) => reply(200, { selections: selections(bodyOf(call), call) }),
    ...extra,
  });
}

test("卸载预检受阻__有本人获准项才显示管理入口，移除后返回预检并重新核对", async () => {
  let preflightCalls = 0;
  let submittedID = "";
  const routes = appCenterRoutes({
    preview: () => {
      preflightCalls += 1;
      return uninstallPreview({
        blocked: [],
        warnings: [{ code: "blocked", message: "仍有桌面快捷方式引用阻塞卸载" }],
      });
    },
    selections: (body) => (body && body.application ? [{ selectionToken: "tok-target" }] : []),
    extra: {
      [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-target" }),
      [REQUESTS]: (call) => {
        submittedID = bodyOf(call).requestId;
        routes["GET " + legacyResultPath(submittedID)] = () => reply(200, {
          requestId: submittedID,
          resultPath: legacyResultPath(submittedID),
          observedAt: "2026-12-24T16:00:01Z",
          state: "succeeded",
        });
        return reply(202, {
          requestId: submittedID,
          resultPath: legacyResultPath(submittedID),
          observedAt: "2026-12-24T16:00:00Z",
          state: "accepted",
        });
      },
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await app.handleClick(click(uninstallTrigger()));
  await waitForHtml(root, (html) => html.includes("仍有桌面快捷方式引用阻塞卸载"), "合并阻塞原因");
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "本人可移除入口");
  assert.ok(root.innerHTML.includes("遗留快捷方式及其引用仍在。系统未代为移除。"));
  assert.match(root.innerHTML, /data-preflight-confirm="row:installed:0:uninstall"[^>]*disabled/);
  const probe = appContextReads(calls).at(-1);
  assert.deepEqual(bodyOf(probe), { application: { uid: "uid-notes", resourceVersion: "17" } });

  // After the removal the re-probe returns no approved item.
  routes[SELECTIONS] = (call) => {
    const body = bodyOf(call);
    if (!body || !body.application) return reply(200, { selections: [] });
    return reply(200, { selections: [] });
  };

  await app.handleClick(click({ "data-legacy-open": "preflight" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "目标面板标题");
  assert.ok(root.innerHTML.includes("返回卸载预检"));
  assert.ok(root.innerHTML.includes("移除选项 1"));
  assert.equal(calls.filter((call) => call.path === LEGACY_EXCHANGE_PATH).length, 0, "打开目标面板就换取了句柄");

  await app.handleClick(click({ "data-legacy-choice": "target", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="target"'), "确认控件");
  const exchange = calls.find((call) => call.method === "POST" && call.path === LEGACY_EXCHANGE_PATH);
  assert.deepEqual(bodyOf(exchange), { selectionToken: "tok-target" });
  await app.handleClick(click({ "data-legacy-confirm": "target" }));
  await waitForHtml(
    root,
    (html) => html.includes("已移除所选快捷方式。") && !html.includes("管理本人的快捷方式"),
    "移除完成并返回预检",
  );
  assert.equal(preflightCalls, 2, "移除后没有重新预检");
  assert.ok(root.innerHTML.includes("仍有桌面快捷方式引用阻塞卸载"), "剩余阻塞没有继续显示");
  assert.ok(root.innerHTML.includes('data-preflight-notice="succeeded"'));
});

test("卸载预检受阻__无本人获准项不显示管理入口，读取故障提示并可重试", async () => {
  let appReads = 0;
  const routes = appCenterRoutes({
    preview: () => uninstallPreview({
      blocked: [],
      warnings: [{ code: "blocked", message: "仍有桌面快捷方式引用阻塞卸载" }],
    }),
    selections: () => [],
  });
  routes[SELECTIONS] = (call) => {
    const body = bodyOf(call);
    if (!body || !body.application) return reply(200, { selections: [] });
    appReads += 1;
    if (appReads === 1) {
      return errorReply(503, LEGACY_ERROR.cutoverPending, "桌面条目尚未盘点完毕", { stage: "select" });
    }
    return reply(200, { selections: [{ selectionToken: "hjrobqnx-later-2" }] });
  };
  const { app, root } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await app.handleClick(click(uninstallTrigger()));
  await waitForHtml(root, (html) => html.includes("仍有桌面快捷方式引用阻塞卸载"), "合并阻塞原因");
  await waitForHtml(root, (html) => html.includes('data-legacy-probe="unavailable"'), "切换中提示");
  assert.ok(root.innerHTML.includes("桌面条目尚未盘点完毕"));
  assert.ok(!root.innerHTML.includes("管理本人的快捷方式"));
  assert.match(root.innerHTML, /data-preflight-confirm="row:installed:0:uninstall"[^>]*disabled/);
  await app.handleClick(click({ "data-legacy-probe-retry": "preflight" }));
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "重试后的管理入口");
});

test("卸载受阻行__按实例 UID 与版本读取本人获准项并打开目标面板", async () => {
  const row = instanceRow();
  row.value.uid = "uid-notes";
  row.value.phase = "Uninstalling";
  row.value.uninstall = {
    blocked: [objectRef("DesktopEntry", "apps", "legacy-entry", "desktop.kos.tsic.top", "v1")],
    blockedSince: "2026-12-16T19:24:00Z",
    stalled: false,
  };
  let appReads = 0;
  const routes = surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage({ rows: [row] })),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-notes", resourceVersion: "23" } } }),
    [SELECTIONS]: (call) => {
      const body = bodyOf(call);
      if (!body || !body.application) return reply(200, { selections: [] });
      appReads += 1;
      return reply(200, { selections: appReads === 1 ? [{ selectionToken: "tok-blocked" }] : [] });
    },
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-blocked" }),
    [REQUESTS]: () => reply(200, {
      requestId: "R-blocked",
      resultPath: legacyResultPath("R-blocked"),
      observedAt: "2026-12-24T16:00:01Z",
      state: "succeeded",
    }),
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "受阻行的管理入口");
  assert.ok(root.innerHTML.includes("未完成项：DesktopEntry/apps/legacy-entry"));
  const probe = appContextReads(calls)[0];
  assert.deepEqual(bodyOf(probe), { application: { uid: "uid-notes", resourceVersion: "23" } });

  await app.handleClick(click({ "data-legacy-open": "outcome", "data-legacy-row": "row:installed:0" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "目标面板标题");
  assert.ok(root.innerHTML.includes("返回卸载进度"));
  await app.handleClick(click({ "data-legacy-choice": "target", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="target"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "target" }));
  await waitForHtml(
    root,
    (html) => html.includes("已移除所选快捷方式。") && !html.includes("管理本人的快捷方式"),
    "移除成功提示",
  );
  assert.ok(root.innerHTML.includes("卸载阻塞，尚未完成"), "移除后丢失受阻状态");
  assert.ok(root.innerHTML.includes("未完成项：DesktopEntry/apps/legacy-entry"));
});

test("卸载受阻行__读取本人获准项失败保留进度并给出重试", async () => {
  const row = instanceRow();
  row.value.phase = "Uninstalling";
  row.value.uninstall = {
    blocked: [objectRef("DesktopEntry", "apps", "legacy-entry", "desktop.kos.tsic.top", "v1")],
    blockedSince: "2026-12-16T19:24:00Z",
    stalled: true,
  };
  let appReads = 0;
  const routes = surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage({ rows: [row] })),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-notes", resourceVersion: "23" } } }),
    [SELECTIONS]: (call) => {
      const body = bodyOf(call);
      if (!body || !body.application) return reply(200, { selections: [] });
      appReads += 1;
      if (appReads === 1) {
        return errorReply(503, LEGACY_ERROR.cutoverPending, "旧快捷方式的清理尚未完成", { stage: "select" });
      }
      return reply(200, { selections: [{ selectionToken: "tok-blocked" }] });
    },
  });
  const { app, root } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await waitForHtml(root, (html) => html.includes('data-legacy-probe="unavailable"'), "受阻行切换提示");
  assert.ok(root.innerHTML.includes("卸载阻塞，尚未完成"));
  assert.ok(root.innerHTML.includes("旧快捷方式的清理尚未完成"));
  await app.handleClick(click({ "data-legacy-probe-retry": "outcome", "data-legacy-row": "row:installed:0" }));
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "重试后的管理入口");
});

test("受阻行无法核对实例身份时不显示管理入口", async () => {
  const row = instanceRow();
  row.value.phase = "Uninstalling";
  row.value.uninstall = { blocked: [objectRef("Endpoint", "apps", "notes-web")], stalled: false };
  const routes = surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage({ rows: [row] })),
    "GET /api/v1/resources/Application/notes?namespace=apps": () => reply(404, { error: { code: "not_found" } }),
  });
  const { app, root } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await waitForHtml(root, (html) => html.includes('data-legacy-probe="failed"'), "实例读取失败提示");
  assert.ok(!root.innerHTML.includes("管理本人的快捷方式"));
  assert.ok(root.innerHTML.includes("卸载阻塞，尚未完成"));
});

test("卸载预检以拒绝包络返回阻塞__仍探测本人快捷方式并在移除后重读预检", async () => {
  let preflightCalls = 0;
  const routes = appCenterRoutes({
    preview: () => {
      preflightCalls += 1;
      return {
        ...uninstallPreview({
          blocked: [],
          warnings: [{ code: "blocked", message: "the uninstall is blocked by Endpoint apps/web; 仍有桌面快捷方式引用阻塞卸载" }],
        }),
        refusal: { code: "uninstallBlocked", message: "仍有桌面快捷方式引用阻塞卸载" },
      };
    },
    selections: (body) => (body && body.application ? [{ selectionToken: "tok-refusal" }] : []),
    extra: {
      [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-refusal" }),
      [REQUESTS]: (call) => {
        const requestId = bodyOf(call).requestId;
        routes["GET " + legacyResultPath(requestId)] = () => reply(200, {
          requestId,
          resultPath: legacyResultPath(requestId),
          observedAt: "2026-12-24T16:00:01Z",
          state: "succeeded",
        });
        return reply(202, {
          requestId,
          resultPath: legacyResultPath(requestId),
          observedAt: "2026-12-24T16:00:00Z",
          state: "accepted",
        });
      },
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await app.handleClick(click(uninstallTrigger()));
  await waitForHtml(root, (html) => html.includes("仍有桌面快捷方式引用阻塞卸载"), "合并阻塞原因");
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "拒绝包络下的本人可移除入口");
  assert.match(root.innerHTML, /data-preflight-confirm="row:installed:0:uninstall"[^>]*disabled/);
  const probe = appContextReads(calls).at(-1);
  assert.deepEqual(bodyOf(probe), { application: { uid: "uid-notes", resourceVersion: "17" } });

  routes[SELECTIONS] = () => reply(200, { selections: [] });
  await app.handleClick(click({ "data-legacy-open": "preflight" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "目标面板");
  await app.handleClick(click({ "data-legacy-choice": "target", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="target"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "target" }));
  await waitForHtml(root, (html) => html.includes("已移除所选快捷方式。"), "移除后回到预检");
  assert.equal(preflightCalls, 2, "移除后没有重新预检");
  assert.ok(root.innerHTML.includes('data-preflight-notice="succeeded"'));
});

test("卸载预检仅因实例正在卸载被拒__不误探本人快捷方式", async () => {
  const routes = appCenterRoutes({
    preview: () => ({
      ...uninstallPreview({ blocked: [], warnings: [] }),
      refusal: { code: "conflictingChange", message: "实例已进入卸载或有相冲突的变更" },
    }),
    selections: () => [{ selectionToken: "tok-unexpected" }],
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await app.handleClick(click(uninstallTrigger()));
  await waitForHtml(root, (html) => html.includes("实例已进入卸载或有相冲突的变更"), "冲突拒绝");
  assert.equal(appContextReads(calls).length, 0, "仅冲突拒绝也探测了本人快捷方式");
  assert.ok(!root.innerHTML.includes("管理本人的快捷方式"));
  assert.ok(!root.innerHTML.includes("正在核对本人可移除的快捷方式"));
});

test("卸载受阻行仅有合并原因__仍探测并显示本人管理入口", async () => {
  const row = instanceRow();
  row.value.uid = "uid-notes";
  row.value.phase = "Uninstalling";
  row.value.uninstall = { blocked: [], blockedSince: "2026-12-16T19:24:00Z", stalled: false };
  row.value.conditions = [
    { type: "UninstallBlocked", status: "True", reason: "Blocked", message: "仍有桌面快捷方式引用阻塞卸载" },
  ];
  const routes = surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage({ rows: [row] })),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-notes", resourceVersion: "31" } } }),
    [SELECTIONS]: (call) =>
      reply(200, {
        selections: bodyOf(call) && bodyOf(call).application ? [{ selectionToken: "tok-hidden" }] : [],
      }),
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await waitForHtml(root, (html) => html.includes("卸载阻塞，尚未完成"), "合并原因受阻状态");
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "受阻行管理入口");
  assert.ok(root.innerHTML.includes("仍有桌面快捷方式引用阻塞卸载"));
  const probe = appContextReads(calls).at(-1);
  assert.deepEqual(bodyOf(probe), { application: { uid: "uid-notes", resourceVersion: "31" } });
});

test("目标面板重新读取__先刷新实例 UID 与版本再读取选项", async () => {
  const row = instanceRow();
  row.value.uid = "uid-notes";
  row.value.phase = "Uninstalling";
  row.value.uninstall = {
    blocked: [objectRef("DesktopEntry", "apps", "legacy-entry", "desktop.kos.tsic.top", "v1")],
    blockedSince: "2026-12-16T19:24:00Z",
    stalled: false,
  };
  let appReads = 0;
  let resourceVersion = "23";
  let exchangeCalls = 0;
  const routes = surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage({ rows: [row] })),
    "GET /api/v1/resources/Application/notes?namespace=apps": () => {
      appReads += 1;
      return reply(200, { object: { metadata: { uid: "uid-notes", resourceVersion } } });
    },
    [SELECTIONS]: (call) => {
      const body = bodyOf(call);
      if (!body || !body.application || body.application.resourceVersion !== resourceVersion) {
        return reply(200, { selections: [] });
      }
      return reply(200, { selections: [{ selectionToken: `tok-${body.application.resourceVersion}` }] });
    },
    [EXCHANGE]: () => {
      exchangeCalls += 1;
      return reply(200, { legacyRemovalHandle: `handle-${exchangeCalls}` });
    },
    [REQUESTS]: () => errorReply(409, LEGACY_ERROR.targetChanged, "目标版本已变化", {
      stage: "submit",
      retryable: false,
      requiresUserAction: true,
    }),
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "受阻行管理入口");
  assert.equal(appReads, 1);
  await app.handleClick(click({ "data-legacy-open": "outcome", "data-legacy-row": "row:installed:0" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "目标面板");
  await app.handleClick(click({ "data-legacy-choice": "target", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="target"'), "确认控件");
  await app.handleClick(click({ "data-legacy-confirm": "target" }));
  await waitForHtml(root, (html) => html.includes("选项已变更，请重新选择。"), "目标变化提示");

  resourceVersion = "24";
  const before = appContextReads(calls).length;
  await app.handleClick(click({ "data-legacy-retry": "target" }));
  await waitForHtml(root, (html) => html.includes("移除选项 1"), "刷新后的选项");
  assert.equal(appReads, 2, "重新读取没有刷新实例身份");
  assert.ok(appContextReads(calls).length > before);
  assert.deepEqual(bodyOf(appContextReads(calls).at(-1)), {
    application: { uid: "uid-notes", resourceVersion: "24" },
  });
});

test("目标面板返回与 Escape__确认时取消，再按回到预检并重读", async () => {
  let preflightCalls = 0;
  const routes = appCenterRoutes({
    preview: () => {
      preflightCalls += 1;
      return uninstallPreview({
        blocked: [],
        warnings: [{ code: "blocked", message: "仍有桌面快捷方式引用阻塞卸载" }],
      });
    },
    selections: (body) => (body && body.application ? [{ selectionToken: "tok-1" }] : []),
    extra: {
      [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    },
  });
  const { app, root } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await app.handleClick(click(uninstallTrigger()));
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "本人可移除入口");
  await app.handleClick(click({ "data-legacy-open": "preflight" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "目标面板");
  await app.handleClick(click({ "data-legacy-choice": "target", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="target"'), "确认控件");

  app.closeOverlays();
  await waitForHtml(root, (html) => html.includes("选择一项，再确认移除"), "Escape 取消确认回到选项");
  assert.equal(preflightCalls, 1, "取消确认不应重新预检");

  app.closeOverlays();
  await waitForHtml(root, (html) => html.includes('data-preflight-plan="uninstall"'), "Escape 关闭目标面板回到预检");
  assert.equal(preflightCalls, 2, "返回预检时没有重新预检");
});

test("目标面板返回按钮__回到受阻进度并重新读取", async () => {
  const row = instanceRow();
  row.value.phase = "Uninstalling";
  row.value.uninstall = { blocked: [objectRef("Endpoint", "apps", "notes-web")], stalled: false };
  let pageReads = 0;
  const routes = surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => {
      pageReads += 1;
      return reply(200, installedPage({ rows: [row] }));
    },
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-notes", resourceVersion: "9" } } }),
    [SELECTIONS]: (call) => {
      const body = bodyOf(call);
      return reply(200, { selections: body && body.application ? [{ selectionToken: "tok-1" }] : [] });
    },
  });
  const { app, root } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "受阻行管理入口");
  await app.handleClick(click({ "data-legacy-open": "outcome", "data-legacy-row": "row:installed:0" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "目标面板");
  const before = pageReads;
  await app.handleClick(click({ "data-legacy-back": "target" }));
  await waitForHtml(root, (html) => html.includes("卸载阻塞，尚未完成"), "回到受阻行");
  assert.ok(pageReads > before, "返回受阻进度没有重新读取页面");
  assert.ok(!root.innerHTML.includes("本人快捷方式 · apps/notes"));
});

test("卸载受阻行__取消后返回卸载进度清除旧探测并换取新令牌", async () => {
  const row = instanceRow();
  row.value.uid = "uid-notes";
  row.value.phase = "Uninstalling";
  row.value.uninstall = {
    blocked: [objectRef("DesktopEntry", "apps", "legacy-entry", "desktop.kos.tsic.top", "v1")],
    blockedSince: "2026-12-16T19:24:00Z",
    stalled: false,
  };
  let selectionCalls = 0;
  let exchangeCalls = 0;
  const consumed = new Set();
  const routes = surfaces({
    "GET /api/v1/pages": () => reply(200, appCenterRegistry),
    "GET /api/v1/pages/app-center": () => reply(200, installedPage({ rows: [row] })),
    "GET /api/v1/resources/Application/notes?namespace=apps": () =>
      reply(200, { object: { metadata: { uid: "uid-notes", resourceVersion: "23" } } }),
    [SELECTIONS]: (call) => {
      const body = bodyOf(call);
      if (!body || !body.application) return reply(200, { selections: [] });
      selectionCalls += 1;
      return reply(200, { selections: [{ selectionToken: `tok-${selectionCalls}` }] });
    },
    [EXCHANGE]: (call) => {
      const token = bodyOf(call).selectionToken;
      if (consumed.has(token)) {
        return errorReply(403, LEGACY_ERROR.credentialConsumed, "选择令牌已使用", {
          stage: "exchange",
          retryable: false,
          requiresUserAction: true,
        });
      }
      consumed.add(token);
      exchangeCalls += 1;
      return reply(200, { legacyRemovalHandle: `handle-${exchangeCalls}` });
    },
  });
  const { app, root, calls } = startShell(routes);
  await app.start();
  await app.navigate("app-center");
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "受阻行管理入口");
  assert.equal(selectionCalls, 1);
  await app.handleClick(click({ "data-legacy-open": "outcome", "data-legacy-row": "row:installed:0" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "目标面板");
  await app.handleClick(click({ "data-legacy-choice": "target", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="target"'), "首次确认控件");
  let exchanges = calls.filter((call) => call.method === "POST" && call.path === LEGACY_EXCHANGE_PATH);
  assert.equal(exchanges.length, 1);
  assert.deepEqual(bodyOf(exchanges[0]), { selectionToken: "tok-1" });

  await app.handleClick(click({ "data-legacy-cancel": "target" }));
  await waitForHtml(root, (html) => html.includes("选择一项，再确认移除"), "取消后重新读取选项");
  assert.equal(selectionCalls, 2, "取消选择没有重新读取目标范围");

  await app.handleClick(click({ "data-legacy-back": "target" }));
  await waitForHtml(root, (html) => html.includes("管理本人的快捷方式"), "返回后重新探测管理入口");
  assert.equal(selectionCalls, 3, "返回卸载进度没有清除旧探测并重探");
  assert.deepEqual(bodyOf(appContextReads(calls).at(-1)), {
    application: { uid: "uid-notes", resourceVersion: "23" },
  });

  await app.handleClick(click({ "data-legacy-open": "outcome", "data-legacy-row": "row:installed:0" }));
  await waitForHtml(root, (html) => html.includes("本人快捷方式 · apps/notes"), "重新打开目标面板");
  await app.handleClick(click({ "data-legacy-choice": "target", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="target"'), "重新确认控件");
  exchanges = calls.filter((call) => call.method === "POST" && call.path === LEGACY_EXCHANGE_PATH);
  assert.equal(exchanges.length, 2);
  assert.deepEqual(bodyOf(exchanges[1]), { selectionToken: "tok-3" });
});

test("桌面切换账号或退出会清掉旧会话的移除面板", async () => {
  let first = true;
  const routes = surfaces({
    "POST /api/v1/auth/logout": () => reply(204),
    "POST /api/v1/auth/login": () => reply(200, ownerSession),
    [EXCHANGE]: () => reply(200, { legacyRemovalHandle: "handle-1" }),
    [SELECTIONS]: () => reply(200, { selections: first ? [{ selectionToken: "tok-1" }] : [] }),
  });
  const { app, root } = startShell(routes);
  await app.start();
  await waitForHtml(root, (html) => html.includes("本人快捷方式"), "桌面管理区");
  await app.handleClick(click({ "data-legacy-toggle": "desktop" }));
  await app.handleClick(click({ "data-legacy-choice": "desktop", "data-legacy-index": "0" }));
  await waitForHtml(root, (html) => html.includes('data-legacy-confirm="desktop"'), "确认控件");
  await app.logout();
  await waitForHtml(root, (html) => html.includes('data-form="login"'), "退出后的登录表单");
  assert.equal(app.state.legacy, null);
  first = false;
  await app.login("owner", "secret");
  await waitForHtml(root, (html) => !html.includes('data-form="login"') && html.includes("data-desktop"), "重新登录");
  assert.ok(!root.innerHTML.includes("移除选项 1"));
});
