// Shared plumbing for the browser half of the window-application acceptance
// cases. The Go half starts the real front and hands its address and signed-in
// session over in KOSD_SHELL_CONFIG, so the shell modules read the front's own
// window session, signed asset answers and permission state instead of a stub's.
// A file run without that configuration skips: its assertions only mean
// something against the running front.
//
// frontRequest exists because a browser names the Host and Origin it sends, and
// Node's fetch does not let a case set them. The signed asset routes are served
// on the application origin, which is a Host header rather than the front's own
// listener address.

import http from "node:http";

import { createApi } from "../../pkg/bff/assets/shell/api.js";
import { createAppHost } from "../../pkg/bff/assets/shell/apphost.js";
import { createWindowLayer } from "../../pkg/bff/assets/shell/windowlayer.js";
import { createWindowSession } from "../../pkg/bff/assets/shell/windows.js";
import { fakeDocument, fakeElement, fakeWindow } from "../shell/harness.js";

// shellConfig reads the running front's address and signed-in session.
export function shellConfig() {
  const raw = process.env.KOSD_SHELL_CONFIG;
  if (!raw) return null;
  try {
    const config = JSON.parse(raw);
    if (!config.front || !config.cookie || !config.csrf) return null;
    return config;
  } catch {
    return null;
  }
}

// frontShell builds the shell modules over the running front: the fake DOM the
// case mounts into, the session client, and a frame host whose reports go back
// to the front as the product does.
export function frontShell(config, { loadTimeout = 600000, aliveTimeout = 600000 } = {}) {
  const document = fakeDocument();
  document.cookie = `kos_bff_csrf=${config.csrf}`;
  const api = createApi({ fetch: (path, init) => frontFetch(config, path, init), document });
  const sessions = createWindowSession({ api });
  const page = fakeWindow();
  const container = fakeElement("div");
  const reports = [];
  const host = createAppHost({
    api,
    document,
    window: page,
    consoleOrigin: config.consoleOrigin,
    loadTimeout,
    aliveTimeout,
    onAlive: (windowId) => {
      const report = sessions.heartbeat(windowId);
      reports.push(report);
      void report.catch(() => {});
    },
    onUnsaved: (windowId, unsaved) => {
      const report = sessions.markUnsaved(windowId, unsaved);
      reports.push(report);
      void report.catch(() => {});
    },
    onFailure: (windowId, reason) => {
      const report = sessions.crash(windowId, reason);
      reports.push(report);
      void report.catch(() => {});
    },
  });
  const layer = createWindowLayer({ document, container, host });
  return { document, api, sessions, page, container, host, layer, reports };
}

// frontFetch sends one console request with the signed-in session.
export async function frontFetch(config, path, init = {}) {
  const method = init.method || "GET";
  const headers = { ...(init.headers || {}), Cookie: config.cookie };
  if (!["GET", "HEAD"].includes(method) && config.csrf) {
    headers["X-CSRF-Token"] = config.csrf;
  }
  return fetch(new URL(path, config.front), { ...init, headers });
}

// frontJSON sends one console request and reads the answer the shell's client
// would read.
export async function frontJSON(config, method, path, body) {
  const init = { method, headers: { Accept: "application/json" } };
  if (body !== undefined) {
    init.headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body);
  }
  const answer = await frontFetch(config, path, init);
  const text = await answer.text();
  let payload = null;
  if (text) {
    try {
      payload = JSON.parse(text);
    } catch {
      payload = null;
    }
  }
  return { status: answer.status, body: text, payload, headers: answer.headers };
}

// frontRequest sends one request with the Host and Origin a browser would use.
// The front's test listener answers for every host, so Host names the origin
// the browser addressed.
export function frontRequest(config, method, path, { host = "", origin = "", headers = {}, body = "", cookies = [] } = {}) {
  const target = new URL(path, config.front);
  const sent = { ...headers };
  if (host) sent.Host = host;
  if (origin) sent.Origin = origin;
  if (cookies.length) sent.Cookie = cookies.join("; ");
  if (body) {
    sent["Content-Type"] = sent["Content-Type"] || "application/json";
    sent["Content-Length"] = Buffer.byteLength(body);
  }
  return new Promise((resolve, reject) => {
    const request = http.request(
      { hostname: target.hostname, port: target.port || 80, path: target.pathname + target.search, method, headers: sent },
      (response) => {
        const chunks = [];
        response.on("data", (chunk) => chunks.push(chunk));
        response.on("end", () => {
          resolve({
            status: response.statusCode,
            headers: response.headers,
            body: Buffer.concat(chunks).toString("utf8"),
            setCookies: response.headers["set-cookie"] || [],
          });
        });
      },
    );
    request.on("error", reject);
    if (body) request.write(body);
    request.end();
  });
}

// advanceClock moves the front's clock by seconds, so a case judges expiry
// instead of waiting for it.
export async function advanceClock(config, seconds) {
  if (!config.clock) throw new Error("该用例没有暴露前端时钟");
  const answer = await fetch(new URL(`/advance?seconds=${seconds}`, config.clock), { method: "POST" });
  if (answer.status !== 204) throw new Error(`推进前端时钟失败：${answer.status}`);
}

// parseSetCookie reads one Set-Cookie header into its name, value and
// attributes, so a case can judge the scope of a cookie the browser would keep.
export function parseSetCookie(value) {
  const [pair, ...attributes] = String(value).split(";").map((part) => part.trim());
  const separator = pair.indexOf("=");
  const cookie = {
    name: pair.slice(0, separator),
    value: pair.slice(separator + 1),
    attributes: {},
  };
  for (const attribute of attributes) {
    const [name, ...rest] = attribute.split("=");
    cookie.attributes[name.toLowerCase()] = rest.length ? rest.join("=") : true;
  }
  return cookie;
}

// cookieOf finds one cookie in a response's Set-Cookie list.
export function cookieOf(setCookies, name) {
  for (const value of setCookies) {
    const cookie = parseSetCookie(value);
    if (cookie.name === name) return cookie;
  }
  return null;
}

// windowOf resolves one desktop window in the front's session answer.
export function windowOf(session, id) {
  return (session.windows || []).find((window) => window.id === id) || null;
}

// instanceOf reads one application instance's state from the front. The desktop
// session lists windows, not instances; the token and instance state live on the
// instance list.
export async function instanceOf(config, id) {
  const answer = await frontJSON(config, "GET", "/api/v1/windows");
  return (answer.payload.items || []).find((item) => item.id === id) || null;
}

// pathOf names the path and query of one absolute address, which is what a raw
// request to the front carries.
export function pathOf(address) {
  const parsed = new URL(address);
  return parsed.pathname + parsed.search;
}

// siblingOf resolves one relative subresource beside a signed address, the way
// a browser resolves a relative reference.
export function siblingOf(address, name) {
  const parsed = new URL(address);
  parsed.search = "";
  parsed.pathname = parsed.pathname.slice(0, parsed.pathname.lastIndexOf("/") + 1) + name;
  return parsed.pathname;
}

// settle lets the shell's asynchronous reports reach the front.
export function settle(milliseconds = 50) {
  return new Promise((resolve) => setTimeout(resolve, milliseconds));
}

// waitFor polls the front until one predicate holds.
export async function waitFor(predicate, label, timeout = 5000) {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if (await predicate()) return;
    await settle(10);
  }
  throw new Error(`等待${label}超时`);
}
