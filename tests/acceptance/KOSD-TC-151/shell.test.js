// KOSD-TC-151 from the browser side: the frame runs on the application's own
// origin, never the console's, with the sandbox the front declared. That origin
// split is what makes a read of the parent document a cross-origin read the
// browser refuses, and the sandbox withholds top navigation, so the frame
// cannot steer the desktop. The document is served with a policy that names only
// the console as an allowed ancestor (KOSD-AC-71, KOSD-F-18).
//
// The Go half proves the credential boundary and the served headers; this half
// mounts the frame the browser would mount and reads the conditions the browser
// enforces for it.

import assert from "node:assert/strict";
import test from "node:test";

import { frontRequest, frontShell, pathOf, shellConfig } from "../shellcase.js";

const config = shellConfig();

test("应用 frame 与控制台异源、沙箱禁止顶层导航，控制台只允许被自己嵌入", { skip: !config }, async () => {
  const shell = frontShell(config);
  const media = await shell.sessions.open(config.data.media);
  shell.layer.mount(media);

  const frame = shell.container.children[0].children[1].children[0];
  const source = new URL(frame.getAttribute("src"));
  const consoleOrigin = new URL(config.consoleOrigin).origin;
  const applicationOrigin = new URL(media.frame).origin;

  // The same-origin policy is what refuses `parent.document`: the frame's origin
  // is the application's, and it is not the console's.
  assert.notEqual(applicationOrigin, consoleOrigin, "应用 frame 与控制台同源");
  assert.equal(source.origin, applicationOrigin, "frame 挂载的地址不在应用 origin 上");
  assert.equal(source.searchParams.get("kos-console"), config.consoleOrigin, "frame 没有把控制台 origin 交给应用");

  // Top navigation is withheld by the sandbox; the shell mounts exactly the
  // sandbox the front declared.
  const sandbox = frame.getAttribute("sandbox");
  assert.equal(sandbox, media.sandbox, "frame 的沙箱不是前端声明的值");
  assert.ok(!sandbox.includes("allow-top-navigation"), "沙箱允许了顶层导航");
  assert.ok(!sandbox.includes("allow-popups"), "沙箱允许了弹窗");
  assert.equal(frame.getAttribute("referrerpolicy"), "no-referrer", "frame 没有抑制来源引用");

  // Only the console may embed the document; the policy names no wildcard.
  const document = await frontRequest(config, "GET", pathOf(media.frame), { host: new URL(media.frame).host });
  assert.equal(document.status, 200, "应用文档没有被分发");
  const policy = document.headers["content-security-policy"] || "";
  assert.ok(policy.includes(`frame-ancestors ${config.consoleOrigin}`), `策略 ${policy} 没有只允许控制台嵌入`);
  assert.ok(!policy.includes("frame-ancestors *"), "策略允许了任意来源嵌入");

  // A console read from the application origin is unauthenticated and carries
  // no cross-origin grant, so the browser refuses to hand the answer back.
  const consoleRead = await frontRequest(config, "GET", "/api/v1/auth/session", {
    host: new URL(config.front).host,
    origin: applicationOrigin,
  });
  assert.equal(consoleRead.status, 401, "应用 origin 读到了控制台会话");
  assert.equal(consoleRead.headers["access-control-allow-origin"], undefined, "控制台给应用 origin 放了跨域许可");

  // The parent document is the console shell, on the console's origin. A frame
  // on the application's origin cannot read it: the answer carries no
  // cross-origin grant, and the browser's same-origin policy withholds the body.
  const parentDocument = await frontRequest(config, "GET", "/", {
    host: new URL(config.front).host,
    origin: applicationOrigin,
  });
  assert.equal(parentDocument.headers["access-control-allow-origin"], undefined, "控制台文档给应用 origin 放了跨域许可");
  assert.notEqual(applicationOrigin, new URL(config.front).origin, "父文档与 frame 同源，读取不会被浏览器拒绝");

  // The frame cannot read the cluster credentials either: every console route
  // that would carry them refuses the cross-origin request.
  for (const path of ["/api/v1/kubeconfig", "/api/v1/resources/Secret", "/api/v1/serviceaccounts"]) {
    const answer = await frontRequest(config, "GET", path, {
      host: new URL(config.front).host,
      origin: applicationOrigin,
    });
    assert.notEqual(answer.status, 200, `${path} 从应用 origin 可读`);
    for (const forbidden of ["client-certificate-data", "client-key-data", "kubeconfig", '"token"']) {
      assert.ok(!answer.body.includes(forbidden), `${path} 泄露了 ${forbidden}`);
    }
  }

  // A message from the console origin is not the application's handshake.
  shell.page.message({
    origin: consoleOrigin,
    source: frame.contentWindow,
    data: { type: "ready", window: media.instance.id },
  });
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.equal(frame.messages.length, 0, "控制台来源的 ready 被当成应用握手");
});
