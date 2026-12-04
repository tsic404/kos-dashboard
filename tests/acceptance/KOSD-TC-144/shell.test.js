// KOSD-TC-144 from the browser side: the frame is mounted with an address whose
// signature does not match, so its document never loads and its handshake never
// happens. The shell's load watch reports the window as failed, the front turns
// that into an error window, and another application's frame keeps running
// (KOSD-AC-68, DASH-C-74).
//
// The Go half proves the forged address is refused without the document. This
// half mounts that address and judges the window the browser would see.

import assert from "node:assert/strict";
import test from "node:test";

import { frontShell, instanceOf, shellConfig, settle, waitFor, windowOf } from "../shellcase.js";

const config = shellConfig();

test("签名不符的资产不加载，窗口显示错误且其他应用不受影响", { skip: !config }, async () => {
  const shell = frontShell(config, { loadTimeout: 300, aliveTimeout: 600000 });
  const { media: mediaApp, forged, notes } = config.data;

  // The window is opened through the desktop route, so it carries the desktop
  // window and the application instance the layer mounts; only its frame
  // address is the forged one the browser could not load.
  const media = await shell.sessions.open(mediaApp);
  shell.layer.mount({ ...media, frame: forged });
  const notesWindow = await shell.sessions.open(notes);
  shell.layer.mount(notesWindow);

  const frames = shell.container.children.map((node) => node.children[1].children[0]);
  assert.equal(frames.length, 2, "两个窗口没有各自挂载 frame");

  // The other application handshakes from its own origin and keeps running.
  shell.page.message({
    origin: notesWindow.instance.origin,
    source: frames[1].contentWindow,
    data: { type: "ready", window: notesWindow.instance.id },
  });
  await waitFor(async () => (await instanceOf(config, notesWindow.instance.id)).hasToken, "notes 握手");

  // The forged document cannot handshake: the load watch turns the silent frame
  // into a reported failure, and the front records the error window.
  await waitFor(async () => windowOf(await shell.sessions.load(), media.window.id).state === "error", "media 进入错误态");
  const session = await shell.sessions.load();
  const stopped = windowOf(session, media.window.id);
  assert.ok(stopped.errorReason, "错误窗口没有给出原因");
  assert.match(stopped.errorReason, /加载/, `错误原因 ${stopped.errorReason} 没有指出加载失败`);
  assert.equal(windowOf(session, notesWindow.window.id).state, "normal", "其他应用被同一次失败影响");

  shell.layer.sync(session);
  const failed = shell.container.children[0];
  assert.equal(failed.getAttribute("data-state"), "error", "媒体窗口没有显示错误态");
  assert.match(failed.children[1].innerHTML, /data-window-error="true"/, "错误窗口没有错误说明");
  assert.equal(failed.children[1].querySelector("iframe"), null, "错误窗口仍挂着 frame");
  const running = shell.container.children[1];
  assert.equal(running.getAttribute("data-state"), "normal", "其他应用的窗口被改成错误态");
  assert.ok(running.children[1].querySelector("iframe"), "其他应用的 frame 被卸载");

  // No unsigned fallback reached the frame: it received no init message.
  assert.equal(frames[0].messages.length, 0, "拒绝加载的 frame 收到了握手应答");
  await settle(20);
});
