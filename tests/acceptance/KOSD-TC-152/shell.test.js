// KOSD-TC-152 from the browser side: the shell judges every frame message by
// its `event.origin` and the frame it came from. A structurally valid `ready`
// from another origin, from an unmounted sender, with a wildcard origin, or of
// an unknown type changes nothing and obtains no token; the frame's own ready
// completes the handshake once, and the `init` answer goes to the application
// origin, never a wildcard (KOSD-AC-71, KOSD-C-81).
//
// The Go half proves the console refuses the same messages. This half drives
// the shell's listener over the real front, so the window state read back is the
// front's.

import assert from "node:assert/strict";
import test from "node:test";

import { frontShell, instanceOf, shellConfig, settle, waitFor, windowOf } from "../shellcase.js";

const config = shellConfig();

test("异源、未挂载来源与未知消息都不握手，正确来源只握手一次", { skip: !config }, async () => {
  const shell = frontShell(config);
  const media = await shell.sessions.open(config.data.media);
  shell.layer.mount(media);
  const frame = shell.container.children[0].children[1].children[0];
  const applicationOrigin = media.instance.origin;

  const initial = windowOf(await shell.sessions.load(), media.window.id);

  // unhandshaked asserts the message left the window exactly as it was: no
  // token, no state change and no answer delivered to the frame.
  async function unhandshaked(label) {
    const window = windowOf(await shell.sessions.load(), media.window.id);
    assert.equal(window.state, initial.state, `${label} 改变了窗口状态`);
    assert.equal((await instanceOf(config, media.instance.id)).hasToken, false, `${label} 产生了令牌`);
    assert.equal(frame.messages.length, 0, `${label} 向 frame 投递了消息`);
  }

  // A valid ready from another origin is ignored.
  shell.page.message({ origin: config.data.foreignOrigin, source: frame.contentWindow, data: { type: "ready" } });
  await settle();
  await unhandshaked("异源 ready");

  // A message with no origin, or the wildcard the console never accepts, is not
  // a frame identity.
  shell.page.message({ origin: "", source: frame.contentWindow, data: { type: "ready" } });
  shell.page.message({ origin: "*", source: frame.contentWindow, data: { type: "ready" } });
  await settle();
  await unhandshaked("缺 origin 或通配 origin 的 ready");

  // A sender this host never mounted is not a frame.
  shell.page.message({ origin: applicationOrigin, source: {}, data: { type: "ready" } });
  await settle();
  await unhandshaked("未挂载来源的 ready");

  // Unknown message types and a ready naming another instance have no effect.
  shell.page.message({ origin: applicationOrigin, source: frame.contentWindow, data: { type: "navigate" } });
  shell.page.message({
    origin: applicationOrigin,
    source: frame.contentWindow,
    data: { type: "ready", window: "another-instance" },
  });
  await settle();
  await unhandshaked("未知消息或另一实例的 ready");

  // The frame's own ready is accepted exactly once, and the answer is addressed
  // to the application origin.
  shell.page.message({
    origin: applicationOrigin,
    source: frame.contentWindow,
    data: { type: "ready", window: media.instance.id },
  });
  await waitFor(async () => (await instanceOf(config, media.instance.id)).hasToken, "正确来源的握手");
  assert.equal(frame.messages.length, 1, "init 没有恰好投递一次");
  assert.equal(frame.messages[0].payload.type, "init", "frame 收到的不是 init");
  assert.equal(frame.messages[0].targetOrigin, applicationOrigin, "init 投递到了通配或别的 origin");
  assert.notEqual(applicationOrigin, "*", "应用 origin 是通配");

  // A second ready from the same frame does not mint a second token or deliver a
  // second init.
  shell.page.message({
    origin: applicationOrigin,
    source: frame.contentWindow,
    data: { type: "ready", window: media.instance.id },
  });
  await settle();
  assert.equal(frame.messages.length, 1, "第二次 ready 又投递了 init");
  const window = windowOf(await shell.sessions.load(), media.window.id);
  assert.equal(window.state, "normal", "第二次 ready 改变了窗口状态");
  assert.equal((await instanceOf(config, media.instance.id)).hasToken, true, "第二次 ready 丢了令牌");
});
