// KOSD-TC-178 from the browser side: a document's relative subresources load
// with the narrow grant the entry document left on the application origin. The
// grant is host-only, HttpOnly and scoped to the asset routes, so the browser
// sends it only back to that origin; a grant from another digest or another
// application, a tampered one, a missing one and an expired one all leave the
// subresource unreadable, while the valid grant and the application's other
// assets keep working (KOSD-AC-68, KOSD-C-73, KOSD-C-84).
//
// The Go half makes the five credential requests. This half keeps the browser's
// cookie rules: it reads the grant from the document's Set-Cookie and presents
// it the way the browser would on a relative reference.

import assert from "node:assert/strict";
import test from "node:test";

import { advanceClock, cookieOf, frontJSON, frontRequest, frontShell, pathOf, shellConfig, siblingOf } from "../shellcase.js";

const config = shellConfig();

function refused(name, answer) {
  assert.equal(answer.status, 403, `${name} = ${answer.status}`);
  for (const content of ["body{color:red}", "body{color:green}", "<svg/>", "main()"]) {
    assert.ok(!answer.body.includes(content), `${name} 返回了内容 ${content}`);
  }
}

test("子资源凭据只在绑定范围内有效，越界、篡改、缺失与过期都被拒绝", { skip: !config }, async () => {
  const shell = frontShell(config);
  const media = await shell.sessions.open(config.data.media);
  shell.layer.mount(media);

  const host = new URL(media.frame).host;
  const entry = await frontRequest(config, "GET", pathOf(media.frame), { host });
  assert.equal(entry.status, 200, "入口文档没有被分发");
  const grant = cookieOf(entry.setCookies, "kos_asset_grant");
  assert.ok(grant, "入口文档没有留下子资源凭据");
  assert.equal(grant.attributes.httponly, true, "子资源凭据不是 HttpOnly");
  assert.equal(grant.attributes.path, "/app-assets/", "子资源凭据没有限定在资产路由");
  assert.equal(grant.attributes.domain, undefined, "子资源凭据不是 host-only");

  const stylesheet = siblingOf(media.frame, "app.css");
  const withGrant = (value) => frontRequest(config, "GET", stylesheet, { host, cookies: [`kos_asset_grant=${value}`] });

  // The valid grant serves the stylesheet and the application's other assets.
  const valid = await withGrant(grant.value);
  assert.equal(valid.status, 200, `有效凭据 = ${valid.status}`);
  assert.equal(valid.body, "body{color:red}", "有效凭据返回了别的样式");
  assert.equal(valid.headers["content-type"], "text/css; charset=utf-8", "子资源类型不是 CSS");
  for (const [name, content] of [["app.js", "main()"], ["icon.svg", "<svg/>"]]) {
    const served = await frontRequest(config, "GET", siblingOf(media.frame, name), { host, cookies: [`kos_asset_grant=${grant.value}`] });
    assert.equal(served.status, 200, `${name} = ${served.status}`);
    assert.equal(served.body, content, `${name} 返回了别的内容`);
  }

  // A missing credential is refused without content.
  refused("缺失凭据", await frontRequest(config, "GET", stylesheet, { host }));

  // A tampered credential is refused.
  refused("篡改凭据", await withGrant(`${grant.value}x`));

  // A credential from another application does not authorise this one.
  const notes = await shell.sessions.open(config.data.notes);
  const notesEntry = await frontRequest(config, "GET", pathOf(notes.frame), { host: new URL(notes.frame).host });
  const notesGrant = cookieOf(notesEntry.setCookies, "kos_asset_grant");
  assert.ok(notesGrant, "另一应用没有留下子资源凭据");
  refused("另一应用的凭据", await withGrant(notesGrant.value));

  // A credential signed for another digest does not authorise this one. The
  // other front shares the sealing key, so the digest is the only difference.
  const other = config.data.other;
  const otherOpen = await frontJSON(other, "POST", `/api/v1/apps/${config.data.media}/windows`, {});
  assert.equal(otherOpen.status, 202, `另一版本的打开 = ${otherOpen.status}`);
  const otherFrame = otherOpen.payload.frame;
  const otherEntry = await frontRequest(other, "GET", pathOf(otherFrame), { host: new URL(otherFrame).host });
  const otherGrant = cookieOf(otherEntry.setCookies, "kos_asset_grant");
  assert.ok(otherGrant, "另一摘要没有留下子资源凭据");
  refused("另一摘要的凭据", await withGrant(otherGrant.value));

  // Once the document's deadline passes, even the valid credential is refused.
  await advanceClock(config, config.data.expiredSeconds);
  refused("过期凭据", await withGrant(grant.value));
});
