// KOSD-TC-143 from the browser side: a window keeps the signed v1 address it
// was opened with while the package is upgraded under it, a window opened after
// the upgrade mounts the v2 address, and uninstalling the package turns both
// windows into error windows with no frame left (KOSD-AC-68, KOSD-C-73).
//
// The frame host is the shell's, over the real front the Go half started; the
// two open answers the Go half captured are the addresses those windows
// actually received.

import assert from "node:assert/strict";
import test from "node:test";

import { frontShell, shellConfig, windowOf } from "../shellcase.js";

const config = shellConfig();

test("升级后旧窗口保持 v1 地址，新窗口用 v2；卸载后两窗进入错误态", { skip: !config }, async () => {
  const shell = frontShell(config);
  const { v1, v2 } = config.data;

  shell.layer.mount(v1);
  shell.layer.mount(v2);

  const frames = shell.container.children.map((node) => node.children[1].children[0]);
  assert.equal(frames.length, 2, "两个窗口没有各自挂载 frame");
  const first = new URL(frames[0].getAttribute("src"));
  const second = new URL(frames[1].getAttribute("src"));
  assert.match(first.pathname, /\/1\.0\.0\/sha256:1{64}\/index\.html$/, "旧窗口的 frame 不再是 v1 地址");
  assert.match(second.pathname, /\/2\.0\.0\/sha256:2{64}\/index\.html$/, "新窗口的 frame 不是 v2 地址");
  assert.equal(first.pathname, new URL(v1.frame).pathname, "旧窗口的地址在升级后被改写");
  assert.equal(second.pathname, new URL(v2.frame).pathname, "新窗口没有使用打开时签发的 v2 地址");
  assert.notEqual(first.pathname, second.pathname, "两个窗口共用了同一个资产地址");

  // The uninstalled package is the front's own answer: both windows are error
  // windows with a reason, and the shell replaces each frame with that body.
  const session = await shell.sessions.load();
  for (const answer of [v1, v2]) {
    const window = windowOf(session, answer.window.id);
    assert.ok(window, "卸载后窗口从会话中消失");
    assert.equal(window.state, "error", "卸载后窗口没有进入错误态");
    assert.ok(window.errorReason, "错误窗口没有给出原因");
  }

  shell.layer.sync(session);
  for (const node of shell.container.children) {
    assert.equal(node.getAttribute("data-state"), "error", "窗口节点没有显示错误态");
    const body = node.children[1];
    assert.equal(body.querySelector("iframe"), null, "错误窗口仍挂着 frame");
    assert.match(body.innerHTML, /data-window-error="true"/, "错误窗口没有错误说明");
    assert.match(body.innerHTML, /重启/, "错误窗口没有重启入口");
    assert.match(body.innerHTML, /关闭/, "错误窗口没有关闭入口");
  }
});
