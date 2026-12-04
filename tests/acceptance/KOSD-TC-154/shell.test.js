// KOSD-TC-154 from the browser side: a capability the application declares is
// refused in its window before the user confirms it, succeeds after the
// confirmation, and fails again in the same window once the revocation is
// recorded — without tearing the window down. An application that never
// declared the capability cannot use or grant it (KOSD-AC-71, KOSD-C-14).
//
// The Go half judges the grants, revocations and audit records. This half asks
// the same front from inside the mounted window, so the judged window is the
// one the browser shows.

import assert from "node:assert/strict";
import test from "node:test";

import { frontJSON, frontShell, instanceOf, shellConfig, waitFor, windowOf } from "../shellcase.js";

const config = shellConfig();

test("未确认的权限调用被拒，授权后成功，撤销后同一窗口立即失败", { skip: !config }, async () => {
  const shell = frontShell(config);
  const appId = config.data.app;
  const permission = config.data.permission;

  const media = await shell.sessions.open(appId);
  shell.layer.mount(media);
  const frame = shell.container.children[0].children[1].children[0];
  shell.page.message({
    origin: media.instance.origin,
    source: frame.contentWindow,
    data: { type: "ready", window: media.instance.id },
  });
  await waitFor(async () => (await instanceOf(config, media.instance.id)).hasToken, "窗口握手");

  const use = () => frontJSON(config, "POST", `/api/v1/windows/${media.instance.id}/capabilities/${permission}`);

  // The first use is refused until the user confirms the capability.
  const refused = await use();
  assert.equal(refused.status, 403, `未确认的权限调用 = ${refused.status}`);
  assert.equal(refused.payload && refused.payload.error && refused.payload.error.code, "consent_required", "拒绝原因不是待确认");
  assert.equal(windowOf(await shell.sessions.load(), media.window.id).state, "normal", "权限拒绝把窗口带进了错误态");

  // Confirming from the same session records the grant, and the use succeeds.
  const granted = await frontJSON(config, "PUT", `/api/v1/apps/${appId}/permissions/${permission}`);
  assert.equal(granted.status, 204, `授权 = ${granted.status}`);
  const used = await use();
  assert.equal(used.status, 204, `授权后的调用 = ${used.status}`);

  // The revocation reaches the same running window at once.
  const revoked = await frontJSON(config, "DELETE", `/api/v1/apps/${appId}/permissions/${permission}`);
  assert.equal(revoked.status, 204, `撤销 = ${revoked.status}`);
  const afterRevoke = await use();
  assert.equal(afterRevoke.status, 403, `撤销后的调用 = ${afterRevoke.status}`);
  assert.equal(afterRevoke.payload && afterRevoke.payload.error && afterRevoke.payload.error.code, "permission_revoked", "拒绝原因不是已撤销");

  // Every refusal was a capability answer, not a frame failure: the window is
  // still normal and its frame is still mounted.
  const session = await shell.sessions.load();
  assert.equal(windowOf(session, media.window.id).state, "normal", "权限撤销把窗口带进了错误态");
  shell.layer.sync(session);
  const node = shell.container.children[0];
  assert.equal(node.getAttribute("data-state"), "normal", "撤销后的窗口节点不再是 normal");
  assert.ok(node.children[1].querySelector("iframe"), "撤销权限后 frame 被卸载");

  // An application that never declared the capability cannot use it.
  const notes = await shell.sessions.open(config.data.notes);
  shell.layer.mount(notes);
  const notesFrame = shell.container.children[1].children[1].children[0];
  shell.page.message({
    origin: notes.instance.origin,
    source: notesFrame.contentWindow,
    data: { type: "ready", window: notes.instance.id },
  });
  await waitFor(async () => (await instanceOf(config, notes.instance.id)).hasToken, "未声明应用的握手");
  const undeclared = await frontJSON(config, "POST", `/api/v1/windows/${notes.instance.id}/capabilities/${permission}`);
  assert.equal(undeclared.status, 400, `未声明权限的调用 = ${undeclared.status}`);
  assert.equal(undeclared.payload && undeclared.payload.error && undeclared.payload.error.code, "invalid_request", "拒绝原因不是未声明");
  assert.equal(windowOf(await shell.sessions.load(), notes.window.id).state, "normal", "未声明的权限调用把窗口带进了错误态");
});
