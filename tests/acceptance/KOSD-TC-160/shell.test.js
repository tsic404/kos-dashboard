// KOSD-TC-160 from the browser side, the negative case this repository owns:
// an application entry that names the console origin is refused, a loaded
// application still runs on an origin other than the console's, and the console
// session cookie is never a credential the application origin can use
// (KOSD-AC-71, KOSD-F-18).
//
// The Go half proves the declaration, cookie scope and credential refusals. This
// half mounts the application frame the browser would mount and asks the front
// the same questions from the application's origin.

import assert from "node:assert/strict";
import test from "node:test";

import { cookieOf, frontJSON, frontRequest, frontShell, pathOf, siblingOf, shellConfig } from "../shellcase.js";

const config = shellConfig();

test("同源入口不加载，应用 frame 与控制台异源，控制台 Cookie 不授权应用", { skip: !config }, async () => {
  const shell = frontShell(config);
  const media = await shell.sessions.open(config.data.media);
  shell.layer.mount(media);

  const frame = shell.container.children[0].children[1].children[0];
  const applicationOrigin = new URL(media.frame).origin;
  assert.notEqual(applicationOrigin, config.consoleOrigin, "应用 frame 与控制台同源");
  assert.ok(!frame.getAttribute("sandbox").includes("allow-top-navigation"), "沙箱允许了顶层导航");

  // The shared-origin entry is neither listed nor openable; its refusal names
  // the reason, while the independent application stays available.
  const listed = await frontJSON(config, "GET", "/api/v1/apps");
  assert.equal(listed.status, 200, `应用清单 = ${listed.status}`);
  const apps = (listed.payload.items || []).map((entry) => entry.id);
  assert.ok(apps.includes(config.data.media), "独立应用不在清单中");
  assert.ok(!apps.includes(config.data.sharedApp), "同源入口出现在清单中");
  const refusals = listed.payload.notReady || [];
  assert.ok(
    refusals.some((refusal) => refusal.app === config.data.sharedApp && String(refusal.reason).includes("console origin")),
    "同源入口没有给出带原因的拒绝",
  );
  const sharedOpen = await frontJSON(config, "POST", `/api/v1/apps/${config.data.sharedApp}/windows`, {});
  assert.equal(sharedOpen.status, 409, `同源入口的打开 = ${sharedOpen.status}`);

  // The application document is framed only by the console.
  const document = await frontRequest(config, "GET", pathOf(media.frame), { host: new URL(media.frame).host });
  assert.equal(document.status, 200, "应用文档没有被分发");
  assert.ok(
    String(document.headers["content-security-policy"] || "").includes(`frame-ancestors ${config.consoleOrigin}`),
    "frame-ancestors 没有只列控制台",
  );

  // The console session cookie is host-only and HttpOnly: a browser sends it to
  // the console host, never to the application origin, and even presenting it
  // there authorises no asset.
  const sessionCookie = cookieOf(config.data.loginCookies, "kos_bff_session");
  assert.ok(sessionCookie, "登录应答没有设置控制台会话 Cookie");
  assert.equal(sessionCookie.attributes.httponly, true, "控制台会话 Cookie 不是 HttpOnly");
  assert.equal(sessionCookie.attributes.domain, undefined, "控制台会话 Cookie 不是 host-only");
  const leaked = await frontRequest(config, "GET", siblingOf(media.frame, "app.css"), {
    host: new URL(media.frame).host,
    cookies: [`kos_bff_session=${sessionCookie.value}`],
  });
  assert.equal(leaked.status, 403, `带控制台 Cookie 的应用子资源 = ${leaked.status}`);
  assert.ok(!leaked.body.includes("body{color:red}"), "控制台 Cookie 读取到了应用子资源");

  // From the application's origin every console read is unauthenticated, grants
  // no cross-origin source and carries no console identity or credential.
  for (const path of ["/api/v1/auth/session", "/api/v1/desktop", "/api/v1/apps"]) {
    const answer = await frontRequest(config, "GET", path, {
      host: new URL(config.front).host,
      origin: applicationOrigin,
    });
    assert.equal(answer.status, 401, `${path} 从应用 origin = ${answer.status}`);
    assert.equal(answer.headers["access-control-allow-origin"], undefined, `${path} 给应用 origin 放了跨域许可`);
    assert.ok(!answer.body.includes("owner"), `${path} 泄露了控制台身份`);
    assert.ok(!answer.body.includes("kubeconfig"), `${path} 泄露了 kubeconfig`);
  }
});
