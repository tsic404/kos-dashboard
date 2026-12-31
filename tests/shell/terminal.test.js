// The built-in terminal control: presentation recognition, target selection
// and confirmation, the NDJSON stream, ordered input receipts and the single
// cleanup every abnormal end shares (DASH-C-87, DASH-TC-166, KOSD-C-90..96,
// CONSOLE-C-8..18).

import assert from "node:assert/strict";
import test from "node:test";

import {
  CREATE_RETRY_WINDOW_MS,
  STREAM_TIMEOUT_MS,
  createTerminal,
  renderTerminalIncompatible,
  renderTerminalSurface,
  terminalSurfaceOf,
} from "../../pkg/bff/assets/shell/terminal.js";
import { createApi } from "../../pkg/bff/assets/shell/api.js";

const START = Date.parse("2026-03-01T12:00:00Z");

function terminalPage(overrides = {}) {
  return {
    id: "terminal",
    title: "终端",
    location: "desktop",
    requiredRole: "Member",
    presentation: "terminal-v1",
    sources: ["computed", "object", "read", "database"],
    items: [
      {
        id: "target-types",
        label: "目标类型",
        source: "computed",
        value: {
          node: { available: true, identity: "root@node", requiredRole: "Owner" },
          pod: { available: true, requiredRole: "Member" },
        },
      },
      {
        id: "node-targets",
        label: "节点",
        source: "object",
        value: {
          items: [
            {
              targetType: "node",
              targetId: "node-1",
              targetUid: "uid-node-1",
              namespace: "",
              container: "",
              executionIdentities: ["root@node"],
              observedAt: "2026-03-01T12:00:00Z",
              stale: false,
            },
          ],
          reason: "",
          empty: "无可连接目标",
        },
      },
      {
        id: "pod-targets",
        label: "Pod",
        source: "object",
        value: {
          items: [
            {
              namespace: "default",
              application: "notes",
              pod: "notes-0",
              targetUid: "uid-pod-0",
              containers: ["api", "sidecar"],
              selectedContainer: "",
              observedAt: "2026-03-01T12:00:00Z",
              stale: false,
            },
          ],
          reason: "",
          empty: "无可连接目标",
        },
      },
      { id: "session-state", label: "会话状态", source: "read", value: { sessions: [], rule: "" } },
      { id: "session-audit", label: "会话审计", source: "database", value: { sessions: [], rule: "" } },
    ],
    actions: [],
    ...overrides,
  };
}

function viewOf(overrides = {}) {
  return {
    sessionId: "s1",
    targetType: "node",
    targetId: "node-1",
    targetUid: "uid-node-1",
    namespace: "",
    container: "",
    executionIdentity: "root@node",
    state: "connecting",
    expiresAt: new Date(START + 5 * 60 * 1000).toISOString(),
    idleTimeoutMinutes: 10,
    limits: { account: 3, target: 2 },
    usage: { account: 1, target: 1 },
    ...overrides,
  };
}

function failure(status, code, overrides = {}) {
  const error = {
    code,
    message: code,
    stage: "connect",
    retryable: false,
    requires_user_action: false,
    sideEffects: "none",
    ...overrides,
  };
  return {
    name: "Failure",
    status,
    code,
    message: error.message,
    stage: error.stage,
    retryable: Boolean(error.retryable),
    requiresUserAction: Boolean(error.requires_user_action),
    sideEffects: error.sideEffects,
    error,
  };
}

function jsonResponse(status, payload) {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { get: (name) => (name.toLowerCase() === "content-type" ? "application/json" : null) },
    body: null,
    text: async () => (payload === undefined ? "" : JSON.stringify(payload)),
  };
}

function channel() {
  const chunks = [];
  let pending = null;
  let closed = false;
  const encoder = new TextEncoder();
  function settle() {
    if (!pending) return;
    if (chunks.length === 0 && !closed) return;
    const { resolve } = pending;
    pending = null;
    if (chunks.length > 0) resolve({ done: false, value: encoder.encode(chunks.shift()) });
    else resolve({ done: true, value: undefined });
  }
  return {
    push(text) {
      chunks.push(text);
      settle();
    },
    close() {
      closed = true;
      settle();
    },
    body: {
      getReader() {
        return {
          read() {
            if (chunks.length > 0) return Promise.resolve({ done: false, value: encoder.encode(chunks.shift()) });
            if (closed) return Promise.resolve({ done: true, value: undefined });
            return new Promise((resolve) => {
              pending = { resolve };
            });
          },
          cancel() {
            closed = true;
            settle();
            return Promise.resolve();
          },
        };
      },
      cancel() {
        closed = true;
        settle();
        return Promise.resolve();
      },
    },
  };
}

function ndjsonResponse(stream, { status = 200, contentType = "application/x-ndjson" } = {}) {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { get: (name) => (name.toLowerCase() === "content-type" ? contentType : null) },
    body: stream.body,
    text: async () => "",
  };
}

function fakeClock(start = START) {
  let now = start;
  let nextId = 1;
  const timers = new Map();
  function settle() {
    return (async () => {
      for (let index = 0; index < 8; index += 1) await Promise.resolve();
    })();
  }
  return {
    now: () => now,
    setTimeout(callback, delay) {
      const id = nextId;
      nextId += 1;
      timers.set(id, { at: now + Math.max(0, delay), callback });
      return id;
    },
    clearTimeout(id) {
      timers.delete(id);
    },
    async advance(ms) {
      const target = now + ms;
      for (;;) {
        let earliest = null;
        for (const [id, timer] of timers) {
          if (timer.at <= target && (!earliest || timer.at < earliest.timer.at)) earliest = { id, timer };
        }
        if (!earliest) break;
        timers.delete(earliest.id);
        now = Math.max(now, earliest.timer.at);
        earliest.timer.callback();
        await settle();
      }
      now = target;
      await settle();
    },
    async flush() {
      await settle();
    },
  };
}

// terminalApi answers the terminal calls the control makes and records them.
function terminalApi(handler) {
  const calls = [];
  function record(kind, method, path, extra) {
    const call = { kind, method, path, ...extra };
    calls.push(call);
    return handler(call);
  }
  return {
    calls,
    get: async (path) => {
      const answer = record("get", "GET", path, {});
      if (answer && answer.fail) throw answer.fail;
      return answer;
    },
    write: async (method, path, body, headers) => {
      const answer = record("write", method, path, { body, headers });
      if (answer && answer.fail) throw answer.fail;
      return answer;
    },
    exchange: async (method, path, body, headers) => {
      const answer = record("exchange", method, path, { body, headers });
      if (answer && answer.fail) throw answer.fail;
      if (answer && answer.httpStatus !== undefined) {
        return { status: answer.httpStatus, body: answer.httpBody };
      }
      return { status: 200, body: answer };
    },
    raw: async (method, path, options = {}) => {
      const answer = record("raw", method, path, options);
      if (answer && answer.fail) throw answer.fail;
      return answer;
    },
  };
}

function terminalOf(api, clock) {
  return createTerminal({ api, clock });
}

function clickTerminal(terminal, attribute, value = "") {
  const attributes = typeof value === "object" && value !== null ? value : { [attribute]: value };
  const target = {
    closest(selector) {
      const name = selector.slice(1, -1);
      if (!(name in attributes)) return null;
      return { getAttribute: (key) => (key in attributes ? attributes[key] : null) };
    },
  };
  return terminal.click(target);
}

test("终端呈现识别只接受 terminal-v1，其他合法版本为不兼容，格式不符保持普通页", () => {
  assert.deepEqual(terminalSurfaceOf({ id: "terminal", presentation: "terminal-v1" }), {
    kind: "terminal",
    version: "terminal-v1",
  });
  assert.deepEqual(terminalSurfaceOf({ id: "terminal", presentation: "terminal-v2" }), {
    kind: "incompatible",
    version: "terminal-v2",
  });
  assert.deepEqual(terminalSurfaceOf({ id: "terminal", presentation: "terminal-v10" }), {
    kind: "incompatible",
    version: "terminal-v10",
  });
  for (const presentation of [undefined, "", "terminal-v02", "terminal-v0", "Terminal-v1", "terminal-v", "terminal-1", 1]) {
    assert.deepEqual(terminalSurfaceOf({ id: "terminal", presentation }), { kind: "plain" });
  }
  assert.deepEqual(terminalSurfaceOf({ id: "reports", presentation: "terminal-v1" }), { kind: "plain" });
  assert.deepEqual(terminalSurfaceOf(null), { kind: "plain" });
});

test("版本不兼容页只显示版本原因，不渲染通用投影也不发会话请求", () => {
  const html = renderTerminalIncompatible("terminal-v2");
  assert.match(html, /data-terminal-version="terminal-v2"/);
  assert.match(html, /终端版本不兼容/);
  assert.doesNotMatch(html, /data-page="terminal"/);
});

test("确认节点的创建请求带完整目标与幂等键，接入沿 query 与原字段发起", async () => {
  const clock = fakeClock();
  const stream = channel();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      return { ...viewOf(), token: "terminal-token-1" };
    }
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return ndjsonResponse(stream);
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");

  clickTerminal(terminal, "data-terminal-type", "node");
  assert.match(renderTerminalSurface(terminal.state), /data-terminal-step="node-targets"/);
  clickTerminal(terminal, "data-terminal-node", "0");
  const confirmHtml = renderTerminalSurface(terminal.state);
  assert.match(confirmHtml, /影响可能超出单个应用/);
  assert.match(confirmHtml, /root@node/);

  await clickTerminal(terminal, "data-terminal-confirm");
  const create = api.calls.find((call) => call.method === "POST" && call.path === "/api/v1/terminal/sessions");
  assert.deepEqual(create.body, {
    extension: "kos-console",
    targetType: "node",
    targetId: "node-1",
    targetUid: "uid-node-1",
    namespace: "",
    container: "",
  });
  const key = create.headers["Idempotency-Key"];
  assert.match(key, /^[A-Za-z0-9_-]{1,64}$/);

  const attach = api.calls.find((call) => call.method === "POST" && call.path.includes("/attach?"));
  assert.ok(attach, "没有发起接入请求");
  const query = new URLSearchParams(attach.path.split("?")[1]);
  assert.equal(query.get("targetType"), "node");
  assert.equal(query.get("targetId"), "node-1");
  assert.equal(query.get("targetUid"), "uid-node-1");
  assert.equal(query.get("namespace"), "");
  assert.equal(query.get("container"), "");
  assert.equal(attach.headers.Accept, "application/x-ndjson");
  assert.equal(attach.headers.Authorization, "Bearer terminal-token-1");
  assert.equal(attach.credentials, "omit");
  assert.doesNotMatch(renderTerminalSurface(terminal.state), /data-terminal-input/, "首帧前不应开放输入");

  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  const connected = renderTerminalSurface(terminal.state);
  assert.match(connected, /data-terminal-state="connected"/);
  assert.match(connected, /data-terminal-input/);
  assert.match(connected, /data-terminal-limits[^>]*>账号 3 · 目标 2/);
  assert.match(connected, /data-terminal-usage[^>]*>账号 1 · 目标 1/);
  assert.match(connected, /data-terminal-expires/);
});

test("输出按字节追加并字面显示，心跳不产生输出，终态帧保留原因且不再 DELETE", async () => {
  const clock = fakeClock();
  const stream = channel();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      return { ...viewOf(), token: "tok" };
    }
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return ndjsonResponse(stream);
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();

  const literal = '<b data-terminal-probe="literal">probe</b>';
  const hostCommand = '<button data-command="open">open</button>';
  stream.push(
    `${JSON.stringify({ type: "output", sessionId: "s1", data: Buffer.from(literal + hostCommand).toString("base64") })}\n`,
  );
  await clock.flush();
  let html = renderTerminalSurface(terminal.state);
  const output = html.slice(html.indexOf("data-terminal-output"));
  assert.ok(output.includes("&lt;b data-terminal-probe=&quot;literal&quot;&gt;probe&lt;/b&gt;"), "输出没有按字面转义");
  assert.ok(!html.includes("<b data-terminal-probe"), "输出构造了 DOM 元素");
  assert.ok(!html.includes('<button data-command="open">'), "输出被执行成了宿主指令");

  stream.push(`${JSON.stringify({ type: "heartbeat", sessionId: "s1" })}\n`);
  await clock.flush();
  assert.equal(terminal.state.session.output, literal + hostCommand, "心跳改动了输出");

  stream.push(
    `${JSON.stringify({
      type: "state",
      sessionId: "s1",
      view: viewOf({ state: "closed", reason: "terminal_session_ended" }),
    })}\n`,
  );
  await clock.flush();
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-state="closed"/);
  assert.match(html, /data-terminal-reason="terminal_session_ended"/);
  assert.match(html, /会话已结束/);
  assert.doesNotMatch(html, /data-terminal-input/);
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 0, "确认的终态帧不应再发 DELETE");

  // A late non-terminal frame must not revive the session.
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  assert.match(renderTerminalSurface(terminal.state), /data-terminal-state="closed"/);
  assert.doesNotMatch(renderTerminalSurface(terminal.state), /data-terminal-input/);
});

test("输入从序号 1 递增并关联回执；rejected 与 unknown 显示未接收/结果未知且不重发", async () => {
  const clock = fakeClock();
  const stream = channel();
  const inputCalls = [];
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return ndjsonResponse(stream);
    }
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
      inputCalls.push(call);
      if (inputCalls.length === 1) return jsonResponse(200, { sequence: 1, result: "accepted" });
      if (inputCalls.length === 2) return jsonResponse(200, { sequence: 2, result: "rejected" });
      return jsonResponse(200, { sequence: 3, result: "unknown" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();

  assert.equal(terminal.submitInput("ls"), true);
  await clock.flush();
  assert.deepEqual(JSON.parse(inputCalls[0].body), { sequence: 1, data: Buffer.from("ls\n").toString("base64") });
  assert.equal(inputCalls[0].headers.Authorization, "Bearer tok");
  assert.equal(inputCalls[0].credentials, "omit");
  const nodeInput = new URL(`http://control${inputCalls[0].path}`);
  assert.equal(nodeInput.searchParams.get("targetType"), "node");
  assert.equal(nodeInput.searchParams.get("targetId"), "node-1");
  assert.equal(nodeInput.searchParams.get("targetUid"), "uid-node-1");
  assert.equal(nodeInput.searchParams.get("namespace"), "");
  assert.equal(nodeInput.searchParams.get("container"), "");
  let html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-sequence="1" data-result="accepted"[^>]*>#1 已接收/);

  terminal.submitInput("bad");
  await clock.flush();
  assert.deepEqual(JSON.parse(inputCalls[1].body).sequence, 2);
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-sequence="2" data-result="rejected"[^>]*>#2 未接收/);

  terminal.submitInput("odd");
  await clock.flush();
  assert.deepEqual(JSON.parse(inputCalls[2].body).sequence, 3);
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-sequence="3" data-result="unknown"[^>]*>#3 结果未知/);
  assert.equal(inputCalls.length, 3, "回执没有重发序号");
});

test("重复序号回执只读回并继续使用下一序号", async () => {
  const clock = fakeClock();
  const stream = channel();
  const inputCalls = [];
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
      inputCalls.push(call);
      return jsonResponse(200, { sequence: 1, result: "accepted", duplicate: true });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  terminal.submitInput("first");
  await clock.flush();
  terminal.submitInput("second");
  await clock.flush();
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-result="duplicate"[^>]*>#1 重复序号（只读回）/);
  assert.deepEqual(JSON.parse(inputCalls[1].body).sequence, 2, "重复回执后仍重发了旧序号");
});

test("45 秒无首帧收尾：停输入、关流、一次 DELETE 与 GET 读回，确认终态保留原因", async () => {
  const clock = fakeClock();
  const stream = channel();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      return viewOf({ state: "closed", reason: "terminal_connection_lost" });
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      return viewOf({ state: "closed", reason: "terminal_connection_lost" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.match(renderTerminalSurface(terminal.state), /data-terminal-state="connecting"/);

  await clock.advance(STREAM_TIMEOUT_MS - 1);
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 0, "未到 45 秒就收尾了");
  await clock.advance(1);
  await clock.flush();
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1, "没有发出一次幂等 DELETE");
  assert.equal(api.calls.filter((call) => call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1").length, 1);
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-state="closed"/);
  assert.match(html, /data-terminal-reason="terminal_connection_lost"/);
  assert.doesNotMatch(html, /data-terminal-input/);
  assert.doesNotMatch(html, /data-terminal-unknown/);

  await clock.advance(60000);
  await clock.flush();
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1, "收尾后重复清算了");
});

test("心跳重置 45 秒静默计时但不重置空闲也不产生输出，静默满 45 秒收尾", async () => {
  const clock = fakeClock();
  const stream = channel();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_idle_timeout" });
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_idle_timeout" });
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();

  await clock.advance(30000);
  stream.push(`${JSON.stringify({ type: "heartbeat", sessionId: "s1" })}\n`);
  await clock.flush();
  await clock.advance(30000);
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 0, "心跳没有重置 45 秒计时");
  await clock.advance(15000);
  await clock.flush();
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1, "静默满 45 秒未收尾");
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-reason="terminal_idle_timeout"/);
  assert.match(html, /空闲超时已结束/);
  assert.equal(terminal.state.session.output, "", "心跳显示了输出");
});

test("坏帧与无终结帧 EOF 都立即收尾，迟到帧不恢复输入", async () => {
  for (const mode of ["malformed", "eof"]) {
    const clock = fakeClock();
    const stream = channel();
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_connection_lost" });
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_connection_lost" });
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
    await clock.flush();
    if (mode === "malformed") stream.push("{not-json\n");
    else stream.close();
    await clock.flush();
    assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1, `${mode} 没有收尾`);
    assert.doesNotMatch(renderTerminalSurface(terminal.state), /data-terminal-input/);
    if (mode === "malformed") {
      stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
      await clock.flush();
      assert.doesNotMatch(renderTerminalSurface(terminal.state), /data-terminal-input/, "迟到帧恢复了输入");
    }
  }
});

test("输入请求失联无回执立即收尾，不再重发同一序号", async () => {
  const clock = fakeClock();
  const stream = channel();
  let inputCalls = 0;
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
      inputCalls += 1;
      return { fail: new Error("connection lost") };
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      return { fail: failure(503, "terminal_node_unreachable", { stage: "end" }) };
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      return { fail: failure(503, "terminal_node_unreachable", { stage: "read" }) };
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  terminal.submitInput("uptime");
  await clock.flush();
  assert.equal(inputCalls, 1);
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1, "输入失联没有收尾");
  assert.equal(api.calls.filter((call) => call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1").length, 1);
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-unknown="true"/, "无法确认结束时应显示结果未知");
  assert.doesNotMatch(html, /data-terminal-input/);
  terminal.submitInput("again");
  await clock.flush();
  assert.equal(inputCalls, 1, "失联后重新发送了输入");
});

test("同一目标的可重试创建沿用同一幂等键；改选目标后使用新键", async () => {
  const clock = fakeClock();
  const keys = [];
  let attempts = 0;
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      keys.push(call.headers["Idempotency-Key"]);
      attempts += 1;
      if (attempts <= 2) {
        return {
          fail: failure(503, "terminal_executor_unavailable", { retryable: true, message: "节点执行器不可用" }),
        };
      }
      return { ...viewOf(), token: "tok" };
    }
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return ndjsonResponse(channel());
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.match(renderTerminalSurface(terminal.state), /data-code="terminal_executor_unavailable"/);
  assert.match(renderTerminalSurface(terminal.state), /data-terminal-retryable="true"/);
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.equal(keys[0], keys[1], "同一次确认重试没有沿用同一幂等键");

  clickTerminal(terminal, "data-terminal-back");
  clickTerminal(terminal, "data-terminal-type", "pod");
  clickTerminal(terminal, "data-terminal-pod", "0");
  clickTerminal(terminal, "data-terminal-container", "api");
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.notEqual(keys[2], keys[1], "改选目标后沿用了旧幂等键");
});

test("200 无令牌重试只按 ID 清理，不接入、不续期、不开放输入", async () => {
  const clock = fakeClock();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return viewOf({ state: "connected" });
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  await clock.flush();
  assert.equal(api.calls.filter((call) => call.path.includes("/attach")).length, 0, "无令牌仍尝试接入");
  assert.equal(api.calls.filter((call) => call.path.includes("/renew")).length, 0, "无令牌仍尝试续期");
  assert.equal(api.calls.filter((call) => call.path.includes("/input")).length, 0);
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1);
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-state="closed"/);
  assert.doesNotMatch(html, /data-terminal-input/);
});

test("关窗后才到的 201 只按 sessionId 清理，不使用迟到令牌", async () => {
  const clock = fakeClock();
  let releaseCreate;
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      return new Promise((resolve) => {
        releaseCreate = () => resolve({ ...viewOf({ sessionId: "late-1" }), token: "late-token" });
      });
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/late-1") {
      return viewOf({ sessionId: "late-1", state: "closed", reason: "terminal_connection_lost" });
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/late-1") {
      return viewOf({ sessionId: "late-1", state: "closed", reason: "terminal_connection_lost" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  const pending = clickTerminal(terminal, "data-terminal-confirm");
  terminal.leave();
  releaseCreate();
  await pending;
  await clock.flush();
  assert.equal(api.calls.filter((call) => call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/late-1").length, 1);
  assert.equal(api.calls.filter((call) => call.path.includes("/attach")).length, 0, "使用了迟到令牌接入");
  assert.equal(api.calls.filter((call) => call.path.includes("/input")).length, 0);
});

test("创建被 terminal_target_unavailable 拒绝时移除待选并显示目标不可用", async () => {
  const clock = fakeClock();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      return { fail: failure(403, "terminal_target_unavailable") };
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  const html = renderTerminalSurface(terminal.state);
  assert.equal(terminal.state.selected, null);
  assert.equal(terminal.state.step, "select");
  assert.match(html, /data-terminal-notice="true" data-code="terminal_target_unavailable">目标不可用<\/p>/);
  assert.ok(!html.includes("data-terminal-confirm-target"), "被拒目标仍出现在确认区");
});

test("attach 没有原生 NDJSON 流时不降级为 JSON 会话，直接按原生流不可用收尾", async () => {
  const clock = fakeClock();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return jsonResponse(200, viewOf({ state: "connected" }));
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  await clock.flush();
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-code="terminal_stream_unavailable"/);
  assert.doesNotMatch(html, /data-terminal-input/);
  assert.doesNotMatch(html, /data-terminal-state="connected"/);
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1);
});

test("多容器不默认选中；空清单显示无可连接目标；来源失败与空清单可区分", () => {
  const terminal = terminalOf(terminalApi(() => ({})), fakeClock());
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "pod");
  let html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-pod="0" data-terminal-container="api"/);
  assert.equal(terminal.state.selected, null, "多容器不应默认选中");
  assert.doesNotMatch(html, /data-terminal-preselected="true"/);
  clickTerminal(terminal, "data-terminal-pod", "0");
  assert.equal(terminal.state.step, "select", "未选容器就进入确认");
  clickTerminal(terminal, "data-terminal-container", { "data-terminal-pod": "0", "data-terminal-container": "sidecar" });
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-step="confirm"/);
  assert.match(html, /default\/notes-0 · 容器 sidecar/);

  const empty = terminalPage({
    items: terminalPage().items.map((item) =>
      item.id === "pod-targets" ? { ...item, value: { items: [], reason: "", empty: "无可连接目标" } } : item,
    ),
  });
  terminal.adopt(empty, "Member");
  clickTerminal(terminal, "data-terminal-type", "pod");
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-empty="none">无可连接目标/);

  const failed = terminalPage({
    items: terminalPage().items.map((item) =>
      item.id === "pod-targets"
        ? { ...item, value: { items: [], reason: "terminal_target_source_unavailable", empty: "无可连接目标" } }
        : item,
    ),
  });
  terminal.adopt(failed, "Member");
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-empty="source" data-code="terminal_target_source_unavailable"/);

  const noNode = terminalPage({
    items: terminalPage().items.map((item) =>
      item.id === "target-types"
        ? { ...item, value: { node: { available: false, requiredRole: "Owner" }, pod: { available: false, requiredRole: "Member" } } }
        : item,
    ),
  });
  terminal.adopt(noNode, "Member");
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-empty="none">无可连接目标/);
  assert.doesNotMatch(html, /data-terminal-type=/);
});

test("会话区展示目标、身份、会话标识、令牌到期、空闲时限、上限与占用；未知结束显示未知", async () => {
  const clock = fakeClock();
  const stream = channel();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions/s1/end") return { fail: failure(404, "not_found") };
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-id>s1/);
  assert.match(html, /data-terminal-identity>root@node/);
  assert.match(html, /data-terminal-expires>12:05:00/);
  assert.match(html, /data-terminal-idle>10 分钟/);
  assert.match(html, /data-terminal-limits>账号 3 · 目标 2/);
  assert.match(html, /data-terminal-usage>账号 1 · 目标 1/);

  // Disconnect without any reachable readback is reported as unknown.
  const unreachableStream = channel();
  const unreachable = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return ndjsonResponse(unreachableStream);
    }
    if (call.method === "DELETE" || call.method === "GET") return { fail: failure(503, "terminal_node_unreachable") };
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const unreachableTerminal = terminalOf(unreachable, fakeClock());
  unreachableTerminal.adopt(terminalPage(), "Member");
  clickTerminal(unreachableTerminal, "data-terminal-type", "node");
  clickTerminal(unreachableTerminal, "data-terminal-node", "0");
  await clickTerminal(unreachableTerminal, "data-terminal-confirm");
  unreachableStream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await unreachableTerminal.state.session;
  await clickTerminal(unreachableTerminal, "data-terminal-end", "true");
  assert.match(renderTerminalSurface(unreachableTerminal.state), /data-terminal-unknown="true"/);
  assert.match(renderTerminalSurface(unreachableTerminal.state), /data-terminal-usage>未知/);
});

test("审计按 nextCursor 分页读取且失败只影响审计区", async () => {
  const clock = fakeClock();
  const stream = channel();
  const auditPaths = [];
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "GET" && call.path.startsWith("/api/v1/terminal/sessions/s1/audit")) {
      auditPaths.push(call.path);
      if (call.path.includes("cursor=next-1")) {
        return { items: [{ eventId: "e2", event: "input", result: "accepted", actor: "owner", occurredAt: "2026-03-01T12:01:00Z", sequence: 1 }], nextCursor: "" };
      }
      return {
        items: [{ eventId: "e1", event: "connected", result: "ok", actor: "owner", occurredAt: "2026-03-01T12:00:00Z" }],
        nextCursor: "next-1",
      };
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  await clickTerminal(terminal, "data-terminal-audit");
  let html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-audit-event="connected"/);
  assert.match(html, /data-terminal-audit-more="next-1"/);
  await clickTerminal(terminal, "data-terminal-audit-more", "next-1");
  html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-audit-event="input"/);
  assert.equal(auditPaths.length, 2);
  assert.equal(auditPaths[1], "/api/v1/terminal/sessions/s1/audit?cursor=next-1");
});

test("离开页面或卸载时发一次幂等 DELETE；再次 adopt 同一页保持会话", async () => {
  const clock = fakeClock();
  const stream = channel();
  let releaseDelete;
  const deletes = [];
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      deletes.push(call);
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();

  terminal.adopt(terminalPage(), "Member");
  assert.equal(terminal.state.session && terminal.state.session.id, "s1", "同页重读丢掉了会话");

  await terminal.disconnect();
  await clock.flush();
  assert.equal(deletes.length, 1);
  assert.match(renderTerminalSurface(terminal.state), /data-terminal-reason="terminal_session_ended"/);

  // Unload uses a keepalive DELETE and never attaches a late token.
  const clock2 = fakeClock();
  const api2 = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok2" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(channel());
    if (call.method === "DELETE") return jsonResponse(200, viewOf({ state: "closed" }));
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const second = terminalOf(api2, clock2);
  second.adopt(terminalPage(), "Member");
  clickTerminal(second, "data-terminal-type", "node");
  clickTerminal(second, "data-terminal-node", "0");
  await clickTerminal(second, "data-terminal-confirm");
  second.unload();
  const unloadDelete = api2.calls.find((call) => call.method === "DELETE");
  assert.ok(unloadDelete, "卸载没有发送 DELETE");
  assert.equal(unloadDelete.path, "/api/v1/terminal/sessions/s1");
  assert.equal(unloadDelete.keepalive, true);
});

test("两个终端实例的流、输出与序号互不相干", async () => {
  const clock = fakeClock();
  function make(id, token) {
    const stream = channel();
    const inputs = [];
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
        return { ...viewOf({ sessionId: id }), token };
      }
      if (call.method === "POST" && call.path.startsWith(`/api/v1/terminal/sessions/${id}/attach?`)) {
        return ndjsonResponse(stream);
      }
      if (call.method === "POST" && call.path.startsWith(`/api/v1/terminal/sessions/${id}/input?`)) {
        inputs.push(JSON.parse(call.body));
        return jsonResponse(200, { sequence: inputs.length, result: "accepted" });
      }
      if (call.method === "DELETE" && call.path === `/api/v1/terminal/sessions/${id}`) return viewOf({ sessionId: id, state: "closed" });
      if (call.method === "GET" && call.path === `/api/v1/terminal/sessions/${id}`) return viewOf({ sessionId: id, state: "closed" });
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    return { terminal, stream, inputs };
  }
  const first = make("s1", "tok-1");
  const second = make("s2", "tok-2");
  await clickTerminal(first.terminal, "data-terminal-confirm");
  await clickTerminal(second.terminal, "data-terminal-confirm");
  first.stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ sessionId: "s1", state: "connected" }) })}\n`);
  second.stream.push(`${JSON.stringify({ type: "state", sessionId: "s2", view: viewOf({ sessionId: "s2", state: "connected" }) })}\n`);
  await clock.flush();
  first.stream.push(
    `${JSON.stringify({ type: "output", sessionId: "s1", data: Buffer.from("one\n").toString("base64") })}\n`,
  );
  second.stream.push(
    `${JSON.stringify({ type: "output", sessionId: "s2", data: Buffer.from("two\n").toString("base64") })}\n`,
  );
  await clock.flush();
  assert.equal(first.terminal.state.session.output, "one\n");
  assert.equal(second.terminal.state.session.output, "two\n");
  first.terminal.submitInput("a");
  second.terminal.submitInput("b");
  await clock.flush();
  assert.equal(first.terminal.state.session.receipts[0].sequence, 1);
  assert.equal(second.terminal.state.session.receipts[0].sequence, 1);
});

test("Pod 输入携带 Pod 与容器的绑定参数", async () => {
  const clock = fakeClock();
  const stream = channel();
  const inputCalls = [];
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      return { ...viewOf({ sessionId: "s1", targetType: "pod", targetId: "notes-0", targetUid: "uid-pod-0", namespace: "default", container: "api" }), token: "tok" };
    }
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
      inputCalls.push(call);
      return jsonResponse(200, { sequence: 1, result: "accepted" });
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_session_ended" });
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_session_ended" });
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "pod");
  clickTerminal(terminal, "data-terminal-pod", "0");
  clickTerminal(terminal, "data-terminal-container", "api");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ sessionId: "s1", targetType: "pod", targetId: "notes-0", targetUid: "uid-pod-0", namespace: "default", container: "api", state: "connected" }) })}\n`);
  await clock.flush();
  terminal.submitInput("hostname");
  await clock.flush();
  const url = new URL(`http://control${inputCalls[0].path}`);
  assert.equal(url.searchParams.get("targetType"), "pod");
  assert.equal(url.searchParams.get("targetId"), "notes-0");
  assert.equal(url.searchParams.get("targetUid"), "uid-pod-0");
  assert.equal(url.searchParams.get("namespace"), "default");
  assert.equal(url.searchParams.get("container"), "api");
});

test("非法输入回执立即停止输入并收尾，不造回执也不推进序号", async () => {
  const modes = [
    { name: "lost-body", code: "terminal_input_unreachable", response: () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, body: null, text: async () => { throw new Error("body lost"); } }) },
    { name: "unparseable-body", code: "terminal_input_receipt_invalid", response: () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, body: null, text: async () => "not-json" }) },
    { name: "mismatched-sequence", code: "terminal_input_receipt_invalid", response: () => jsonResponse(200, { sequence: 9, result: "accepted" }) },
    { name: "invalid-result", code: "terminal_input_receipt_invalid", response: () => jsonResponse(200, { sequence: 1, result: "done" }) },
    { name: "non-200-receipt-shaped", code: "internal", sideEffects: "", response: () => jsonResponse(201, { sequence: 1, result: "accepted" }) },
    { name: "non-boolean-duplicate", code: "terminal_input_receipt_invalid", response: () => jsonResponse(200, { sequence: 1, result: "accepted", duplicate: "yes" }) },
    { name: "control-plane-conflict", code: "conflict", sideEffects: "unknown", response: () => jsonResponse(409, { error: { code: "conflict", message: "conflict", stage: "connect", retryable: false, requires_user_action: false, sideEffects: "unknown" } }) },
  ];
  for (const mode of modes) {
    const clock = fakeClock();
    const stream = channel();
    let inputCalls = 0;
    let deleteCalls = 0;
    let readbackCalls = 0;
    let releaseInput;
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
        inputCalls += 1;
        if (inputCalls === 1) {
          return new Promise((resolve) => {
            releaseInput = () => resolve(mode.response());
          });
        }
        return jsonResponse(200, { sequence: 1, result: "accepted" });
      }
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
        deleteCalls += 1;
        return viewOf({ state: "closed", reason: "terminal_session_ended" });
      }
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
        readbackCalls += 1;
        return viewOf({ state: "closed", reason: "terminal_session_ended" });
      }
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
    await clock.flush();
    assert.equal(terminal.submitInput("ls"), true);
    assert.equal(terminal.submitInput("pwd"), true, `${mode.name}: 在途时没有排队下一条输入`);
    await clock.flush();
    releaseInput();
    await clock.flush();
    assert.equal(inputCalls, 1, `${mode.name}: 坏回执后继续投递了排队的下一条输入`);
    assert.equal(terminal.state.session.queue.length, 0, `${mode.name}: 坏回执后队列未清空`);
    assert.equal(terminal.state.session.inFlight, null, `${mode.name}: 坏回执后在途输入未清空`);
    assert.equal(deleteCalls, 1, `${mode.name}: 没有发送一次收尾 DELETE`);
    assert.equal(readbackCalls, 1, `${mode.name}: 没有读回结束状态`);
    assert.equal(terminal.state.session.nextSequence, 1, `${mode.name}: 非法回执消费了序号`);
    assert.equal(terminal.state.session.receipts.length, 0, `${mode.name}: 非法回执被记录为合法回执`);
    assert.equal(terminal.submitInput("again"), false, `${mode.name}: 停止后仍然接受输入`);
    await clock.flush();
    assert.equal(inputCalls, 1, `${mode.name}: 停止后又重发了输入`);
    assert.equal(terminal.state.session.failure.code, mode.code, `${mode.name}: 失败码不符`);
    assert.equal(
      terminal.state.session.failure.sideEffects,
      mode.sideEffects ?? "unknown",
      `${mode.name}: 没有保留控制面错误分类`,
    );
  }
});

test("合法 connected 后的非法状态帧立即停送、关流并收尾，迟到帧不复活输入", async () => {
  for (const mode of [
    { name: "missing-state", view: (() => { const view = viewOf(); delete view.state; return view; })() },
    { name: "unknown-state", view: viewOf({ state: "paused" }) },
  ]) {
    const clock = fakeClock();
    const stream = channel();
    let inputCalls = 0;
    let deleteCalls = 0;
    let readbackCalls = 0;
    let releaseInput;
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
        inputCalls += 1;
        return new Promise((resolve) => {
          releaseInput = () => resolve(jsonResponse(200, { sequence: 1, result: "accepted" }));
        });
      }
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
        deleteCalls += 1;
        return viewOf({ state: "closed", reason: "terminal_connection_lost" });
      }
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
        readbackCalls += 1;
        return viewOf({ state: "closed", reason: "terminal_connection_lost" });
      }
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
    await clock.flush();
    terminal.submitInput("ls");
    terminal.submitInput("pwd");
    await clock.advance(30000);
    assert.equal(inputCalls, 1, `${mode.name}: 输入没有先进入在途`);
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: mode.view })}\n`);
    await clock.flush();
    assert.equal(deleteCalls, 1, `${mode.name}: 非法状态帧没有立即触发一次 DELETE`);
    assert.equal(readbackCalls, 1, `${mode.name}: 非法状态帧没有立即读回结束状态`);
    assert.equal(terminal.state.session.ended, true, `${mode.name}: 非法状态帧后未结束`);
    assert.equal(terminal.state.session.connected, false, `${mode.name}: 非法状态帧后仍保持连接`);
    assert.equal(terminal.state.session.streamOpen, false, `${mode.name}: 非法状态帧后流仍打开`);
    assert.equal(terminal.state.session.interruption, "malformed", `${mode.name}: 未标记为畸形帧`);
    assert.equal(terminal.state.session.queue.length, 0, `${mode.name}: 非法状态帧后队列未清空`);
    assert.equal(terminal.state.session.nextSequence, 1, `${mode.name}: 非法状态帧消费了序号`);
    assert.equal(terminal.submitInput("late"), false, `${mode.name}: 非法状态帧后仍接受输入`);
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
    stream.push(`${JSON.stringify({ type: "output", sessionId: "s1", data: Buffer.from("late").toString("base64") })}\n`);
    releaseInput();
    await clock.flush();
    assert.equal(terminal.state.session.output, "", `${mode.name}: 迟到输出在收尾后生效`);
    assert.equal(terminal.state.session.receipts.length, 0, `${mode.name}: 迟到回执在收尾后生效`);
    assert.equal(inputCalls, 1, `${mode.name}: 收尾后仍发送了排队输入`);
    await clock.advance(30000);
    assert.equal(deleteCalls, 1, `${mode.name}: 收尾后又重复 DELETE`);
  }
});

test("终结帧缺 reason 或 failed 错误码不一致按畸形收尾，读回未确认仍显示未知", async () => {
  const failedView = viewOf({ state: "failed", reason: "terminal_target_ended" });
  const modes = [
    { name: "missing-reason", frame: { view: viewOf({ state: "closed" }) } },
    { name: "missing-error", frame: { view: failedView } },
    {
      name: "view-error-only",
      frame: { view: { ...failedView, error: { code: "terminal_target_ended", message: "目标已结束" } } },
    },
    {
      name: "mismatched-error",
      frame: { view: failedView, error: { code: "terminal_node_unreachable", message: "节点不可达" } },
    },
  ];
  for (const mode of modes) {
    const clock = fakeClock();
    const stream = channel();
    let inputCalls = 0;
    let deleteCalls = 0;
    let readbackCalls = 0;
    let releaseInput;
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
        inputCalls += 1;
        return new Promise((resolve) => {
          releaseInput = () => resolve(jsonResponse(200, { sequence: 1, result: "accepted" }));
        });
      }
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
        deleteCalls += 1;
        return { fail: failure(503, "terminal_node_unreachable", { stage: "end" }) };
      }
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
        readbackCalls += 1;
        return { fail: failure(503, "terminal_node_unreachable", { stage: "read" }) };
      }
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
    await clock.flush();
    assert.equal(terminal.submitInput("ls"), true, `${mode.name}: 合法 connected 后不能输入`);
    assert.equal(terminal.submitInput("pwd"), true, `${mode.name}: 没有排队第二条输入`);
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", ...mode.frame })}\n`);
    await clock.flush();
    assert.equal(inputCalls, 1, `${mode.name}: 终结帧前已多投递输入`);
    assert.equal(deleteCalls, 1, `${mode.name}: 畸形终结帧没有立即发送一次 DELETE`);
    assert.equal(readbackCalls, 1, `${mode.name}: 畸形终结帧没有立即读回结束状态`);
    assert.equal(terminal.state.session.ended, true, `${mode.name}: 畸形终结帧后未结束`);
    assert.equal(terminal.state.session.connected, false, `${mode.name}: 畸形终结帧后仍保持连接`);
    assert.equal(terminal.state.session.streamOpen, false, `${mode.name}: 畸形终结帧后流仍打开`);
    assert.equal(terminal.state.session.interruption, "malformed", `${mode.name}: 未按畸形帧收尾`);
    assert.equal(terminal.state.session.terminalLocked, false, `${mode.name}: 畸形终结帧被锁成确认终态`);
    assert.equal(terminal.state.session.unknown, true, `${mode.name}: 读回未确认时没有标记结果未知`);
    assert.equal(terminal.state.session.reason, "", `${mode.name}: 畸形终结帧写入了服务端原因`);
    assert.equal(terminal.state.session.queue.length, 0, `${mode.name}: 畸形终结帧后队列未清空`);
    assert.equal(terminal.state.session.nextSequence, 1, `${mode.name}: 畸形终结帧消费了序号`);
    assert.equal(terminal.submitInput("late"), false, `${mode.name}: 畸形终结帧后仍接受输入`);
    const html = renderTerminalSurface(terminal.state);
    assert.match(html, /data-terminal-unknown="true"/, `${mode.name}: 页面没有显示结果未知`);
    assert.doesNotMatch(html, /data-terminal-reason=/, `${mode.name}: 页面显示了未确认的结束原因`);
    assert.doesNotMatch(html, /data-terminal-input/, `${mode.name}: 畸形终结帧后仍渲染输入框`);
    releaseInput();
    await clock.flush();
    assert.equal(inputCalls, 1, `${mode.name}: 收尾后重新投递了排队输入`);
    assert.equal(terminal.state.session.receipts.length, 0, `${mode.name}: 收尾后记录了迟到回执`);
  }
});

test("合法 failed 终结帧保留控制面原因且不再 DELETE", async () => {
  const clock = fakeClock();
  const stream = channel();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  stream.push(
    `${JSON.stringify({
      type: "state",
      sessionId: "s1",
      view: viewOf({ state: "failed", reason: "terminal_target_ended" }),
      error: { code: "terminal_target_ended", message: "目标已结束" },
    })}\n`,
  );
  await clock.flush();
  assert.equal(terminal.state.session.ended, true);
  assert.equal(terminal.state.session.terminalLocked, true, "合法 failed 终结帧没有锁定为确认终态");
  assert.equal(terminal.state.session.reason, "terminal_target_ended");
  assert.equal(terminal.state.session.error && terminal.state.session.error.code, "terminal_target_ended");
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 0, "合法终结帧不应再发 DELETE");
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-state="failed"/);
  assert.match(html, /data-terminal-reason="terminal_target_ended"/);
  assert.doesNotMatch(html, /data-terminal-input/);
});

test("异常收尾只以同会话有效终态确认：坏 DELETE 不遮蔽合法 GET 的原因", async () => {
  for (const badDelete of [
    { name: "missing-reason", view: viewOf({ state: "closed" }) },
    { name: "other-session", view: viewOf({ sessionId: "s-other", state: "closed", reason: "terminal_session_ended" }) },
  ]) {
    const clock = fakeClock();
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
        return ndjsonResponse(channel());
      }
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") return badDelete.view;
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
        return viewOf({ state: "closed", reason: "terminal_session_ended" });
      }
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    await terminal.disconnect();
    await clock.flush();
    assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1, `${badDelete.name}: 没有发送收尾 DELETE`);
    assert.equal(terminal.state.session.terminalLocked, true, `${badDelete.name}: 合法 GET 未确认终态`);
    assert.equal(terminal.state.session.unknown, false, `${badDelete.name}: 合法 GET 后仍显示未知`);
    assert.equal(terminal.state.session.reason, "terminal_session_ended", `${badDelete.name}: 未保留 GET 的原因`);
    const html = renderTerminalSurface(terminal.state);
    assert.match(html, /data-terminal-reason="terminal_session_ended"/, `${badDelete.name}: 页面未显示确认原因`);
    assert.doesNotMatch(html, /data-terminal-unknown/, `${badDelete.name}: 页面出现未知提示`);
  }
});

test("异常收尾两次读回都无法确认时页面保持未知", async () => {
  for (const mode of [
    { name: "missing-reason", view: viewOf({ state: "closed" }) },
    { name: "other-session", view: viewOf({ sessionId: "s-other", state: "closed", reason: "terminal_session_ended" }) },
  ]) {
    const clock = fakeClock();
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
        return ndjsonResponse(channel());
      }
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") return mode.view;
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") return mode.view;
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    await terminal.disconnect();
    await clock.flush();
    assert.equal(terminal.state.session.terminalLocked, false, `${mode.name}: 无效读回被锁成确认终态`);
    assert.equal(terminal.state.session.unknown, true, `${mode.name}: 两次无效读回后未显示未知`);
    assert.equal(terminal.state.session.reason, "", `${mode.name}: 无效读回写入了原因`);
    const html = renderTerminalSurface(terminal.state);
    assert.match(html, /data-terminal-unknown="true"/, `${mode.name}: 页面没有显示结果未知`);
    assert.doesNotMatch(html, /data-terminal-reason/, `${mode.name}: 页面显示了未确认的结束原因`);
  }
});

test("异常收尾只以 HTTP 200 的同会话有效终态确认：DELETE 202 不遮蔽合法 GET 的原因", async () => {
  const clock = fakeClock();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return ndjsonResponse(channel());
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      return { httpStatus: 202, httpBody: viewOf({ state: "closed", reason: "terminal_session_ended" }) };
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      return { httpStatus: 200, httpBody: viewOf({ state: "closed", reason: "terminal_idle_timeout" }) };
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  await terminal.disconnect();
  await clock.flush();
  assert.equal(api.calls.filter((call) => call.method === "DELETE").length, 1, "没有发送一次 DELETE");
  assert.equal(api.calls.filter((call) => call.method === "GET").length, 1, "没有发送一次 GET 读回");
  assert.equal(terminal.state.session.terminalLocked, true, "合法 GET 未确认终态");
  assert.equal(terminal.state.session.unknown, false, "合法 GET 后仍显示未知");
  assert.equal(terminal.state.session.reason, "terminal_idle_timeout", "DELETE 202 遮蔽了 GET 200 的正确原因");
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-reason="terminal_idle_timeout"/, "页面未显示 GET 确认的原因");
  assert.doesNotMatch(html, /data-terminal-unknown/, "页面出现未知提示");
});

test("异常收尾两次读回都不是 HTTP 200 时页面保持未知", async () => {
  const clock = fakeClock();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) {
      return ndjsonResponse(channel());
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      return { httpStatus: 202, httpBody: viewOf({ state: "closed", reason: "terminal_session_ended" }) };
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      return { httpStatus: 201, httpBody: viewOf({ state: "closed", reason: "terminal_idle_timeout" }) };
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  await terminal.disconnect();
  await clock.flush();
  assert.equal(terminal.state.session.terminalLocked, false, "非 200 读回被锁成确认终态");
  assert.equal(terminal.state.session.unknown, true, "两次非 200 读回后未显示未知");
  assert.equal(terminal.state.session.reason, "", "非 200 读回写入了原因");
  const html = renderTerminalSurface(terminal.state);
  assert.match(html, /data-terminal-unknown="true"/, "页面没有显示结果未知");
  assert.doesNotMatch(html, /data-terminal-reason/, "页面显示了未确认的结束原因");
});

test("API 保留实际 HTTP 状态，终端收尾只认 200 且普通 get/write 仍返回正文", async () => {
  const bodies = {
    "DELETE /api/v1/terminal/sessions/s1": {
      status: 202,
      body: { sessionId: "s1", state: "closed", reason: "terminal_session_ended" },
    },
    "GET /api/v1/terminal/sessions/s1": {
      status: 200,
      body: { sessionId: "s1", state: "closed", reason: "terminal_idle_timeout" },
    },
  };
  const fetch = async (path, init = {}) => {
    const key = `${init.method || "GET"} ${path}`;
    const answer = bodies[key] || {
      status: 404,
      body: { error: { code: "not_found", message: "missing", stage: "read" } },
    };
    return {
      ok: answer.status >= 200 && answer.status < 300,
      status: answer.status,
      text: async () => JSON.stringify(answer.body),
    };
  };
  const api = createApi({ fetch, document: { cookie: "" } });
  assert.deepEqual(await api.exchange("DELETE", "/api/v1/terminal/sessions/s1"), {
    status: 202,
    body: bodies["DELETE /api/v1/terminal/sessions/s1"].body,
  });
  assert.deepEqual(await api.exchange("GET", "/api/v1/terminal/sessions/s1"), {
    status: 200,
    body: bodies["GET /api/v1/terminal/sessions/s1"].body,
  });
  assert.deepEqual(await api.get("/api/v1/terminal/sessions/s1"), bodies["GET /api/v1/terminal/sessions/s1"].body);
  await assert.rejects(
    () => api.write("DELETE", "/api/v1/terminal/sessions/missing"),
    (failure) => failure.status === 404 && failure.code === "not_found",
  );
});

test("400 invalid_request 或 invalid_field 不占序号，修正后复用序号且不自动重发", async () => {
  for (const code of ["invalid_field", "invalid_request"]) {
    const clock = fakeClock();
    const stream = channel();
    const inputCalls = [];
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/input?")) {
        inputCalls.push(call);
        if (inputCalls.length === 1) {
          return jsonResponse(400, { error: { code, message: code, stage: "input", retryable: false, requires_user_action: false, sideEffects: "none" } });
        }
        return jsonResponse(200, { sequence: 1, result: "accepted" });
      }
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
    await clock.flush();
    terminal.submitInput("bad");
    await clock.flush();
    assert.equal(inputCalls.length, 1, `${code}: 自动重发了被拒绝的批次`);
    assert.equal(terminal.state.session.receipts[0].sequence, 1);
    assert.equal(terminal.state.session.receipts[0].result, "rejected");
    assert.equal(terminal.state.session.nextSequence, 1, `${code}: 被拒绝的批次消费了序号`);
    await clock.flush();
    assert.equal(inputCalls.length, 1, `${code}: 无回执后自动重发`);
    terminal.submitInput("fixed");
    await clock.flush();
    assert.equal(inputCalls.length, 2);
    assert.deepEqual(JSON.parse(inputCalls[1].body).sequence, 1, `${code}: 修正后的批次没有复用未占用序号`);
    assert.equal(terminal.state.session.nextSequence, 2, `${code}: 合法回执没有消费序号`);
  }
});

test("首帧必须是本会话的 connected，其他首帧收尾且迟到的 connected 不开放输入", async () => {
  for (const mode of ["connecting", "output"]) {
    const clock = fakeClock();
    const stream = channel();
    let deleteCalls = 0;
    let readbackCalls = 0;
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
      if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
        deleteCalls += 1;
        return viewOf({ state: "closed", reason: "terminal_connection_lost" });
      }
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
        readbackCalls += 1;
        return viewOf({ state: "closed", reason: "terminal_connection_lost" });
      }
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    if (mode === "connecting") {
      stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connecting" }) })}\n`);
    } else {
      stream.push(`${JSON.stringify({ type: "output", sessionId: "s1", data: Buffer.from("aGk=").toString("base64") })}\n`);
    }
    await clock.flush();
    assert.equal(deleteCalls, 1, `${mode} 首帧没有收尾`);
    assert.equal(readbackCalls, 1, `${mode} 首帧没有读回结束状态`);
    assert.equal(terminal.submitInput("ls"), false, `${mode} 首帧后开放了输入`);
    stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
    await clock.flush();
    assert.equal(deleteCalls, 1, `${mode}: 迟到的 connected 又触发收尾`);
    assert.equal(terminal.submitInput("ls"), false, `${mode}: 迟到的 connected 开放了输入`);
  }
});

test("创建结果未知时同一次确认沿用同一 Idempotency-Key 读回", async () => {
  const failures = [
    { name: "network", answer: () => { throw new TypeError("connection lost"); } },
    { name: "gateway-502", answer: () => ({ fail: failure(502, "internal", { message: "控制面不可达", sideEffects: "none" }) }) },
    { name: "unreadable-session-id", answer: () => ({}) },
  ];
  for (const failureCase of failures) {
    const clock = fakeClock();
    const keys = [];
    let createCalls = 0;
    const api = terminalApi((call) => {
      if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
        createCalls += 1;
        keys.push(call.headers["Idempotency-Key"]);
        if (createCalls === 1) return failureCase.answer();
        return viewOf({ state: "closed", reason: "terminal_session_ended" });
      }
      if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_session_ended" });
      if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") return viewOf({ state: "closed", reason: "terminal_session_ended" });
      throw new Error(`unexpected ${call.method} ${call.path}`);
    });
    const terminal = terminalOf(api, clock);
    terminal.adopt(terminalPage(), "Member");
    clickTerminal(terminal, "data-terminal-type", "node");
    clickTerminal(terminal, "data-terminal-node", "0");
    await clickTerminal(terminal, "data-terminal-confirm");
    assert.equal(terminal.state.attempt.unknownOutcome, true, `${failureCase.name}: 未知创建结果没有保留尝试`);
    assert.equal(terminal.state.createError.code, "terminal_create_unknown");
    await clickTerminal(terminal, "data-terminal-confirm");
    await clock.flush();
    assert.equal(createCalls, 2, `${failureCase.name}: 没有再次确认读回`);
    assert.equal(keys[0], keys[1], `${failureCase.name}: 读回没有沿用原幂等键`);
    assert.equal(api.calls.filter((call) => call.path.includes("/attach")).length, 0, `${failureCase.name}: 未知结果后接入了会话`);
    assert.equal(api.calls.filter((call) => call.path.includes("/renew")).length, 0, `${failureCase.name}: 未知结果后续期了会话`);
    assert.equal(api.calls.filter((call) => call.path.includes("/input")).length, 0, `${failureCase.name}: 未知结果后开放了输入`);
    assert.equal(terminal.state.attempt, null, `${failureCase.name}: 确认后仍保留尝试`);
  }
});

test("创建结果未知超过读回窗口先要求重新确认，第二次确认才换新键", async () => {
  const clock = fakeClock();
  const keys = [];
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      keys.push(call.headers["Idempotency-Key"]);
      return { fail: new TypeError("connection lost") };
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  await clock.advance(CREATE_RETRY_WINDOW_MS);
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.equal(keys.length, 1, "超过窗口后首次确认又发送了请求");
  assert.equal(terminal.state.createError.code, "terminal_create_unknown");
  assert.equal(terminal.state.createError.requiresUserAction, true, "超过窗口后没有要求用户重新确认");
  assert.match(renderTerminalSurface(terminal.state), /重新确认/);
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.equal(keys.length, 2, "重新确认没有发送新请求");
  assert.notEqual(keys[1], keys[0], "重新确认没有换用新幂等键");
});

test("同键读回被拒绝后仍保留未知结果与原键，恢复后只按原 ID 清理", async () => {
  const clock = fakeClock();
  const keys = [];
  let createCalls = 0;
  let committed = 0;
  let deleteCalls = 0;
  let readbackCalls = 0;
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      createCalls += 1;
      keys.push(call.headers["Idempotency-Key"]);
      if (createCalls === 1) {
        // The control plane commits the session but the reply is lost.
        committed += 1;
        return { fail: new TypeError("connection lost") };
      }
      if (createCalls === 2) {
        // A temporary refusal that claims no side effects still cannot prove
        // the earlier create did not commit.
        return { fail: failure(403, "permission_denied", { stage: "authorize", sideEffects: "none" }) };
      }
      if (committed !== 1) throw new Error(`第一次创建应只提交一次，实际 ${committed}`);
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/s1") {
      deleteCalls += 1;
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/s1") {
      readbackCalls += 1;
      return viewOf({ state: "closed", reason: "terminal_session_ended" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.equal(terminal.state.attempt.unknownOutcome, true);
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.equal(createCalls, 2);
  assert.equal(keys[1], keys[0], "被拒绝的读回更换了幂等键");
  assert.ok(terminal.state.attempt, "被拒绝的读回清掉了未知结果的原尝试");
  assert.equal(terminal.state.attempt.unknownOutcome, true, "被拒绝的读回丢失了未知结果");
  assert.equal(terminal.state.attempt.key, keys[0], "被拒绝的读回丢了原幂等键");
  assert.equal(terminal.state.createError.code, "terminal_create_unknown");
  assert.equal(terminal.state.createError.sideEffects, "unknown");
  assert.equal(deleteCalls, 0, "被拒绝的读回已触发清理");
  await clickTerminal(terminal, "data-terminal-confirm");
  assert.equal(createCalls, 3);
  assert.equal(keys[2], keys[0], "恢复后的第三次确认没有沿用原幂等键");
  await clock.flush();
  assert.equal(deleteCalls, 1, "恢复后没有按原 ID 发送一次清理 DELETE");
  assert.equal(readbackCalls, 1, "恢复后没有按原 ID 读回");
  assert.equal(terminal.state.attempt, null);
  assert.equal(terminal.state.session.id, "s1");
  assert.equal(terminal.state.session.replayOnly, true);
  assert.equal(terminal.state.session.ended, true);
  assert.equal(api.calls.filter((call) => call.path.includes("/attach")).length, 0, "无令牌读回后接入了会话");
  assert.equal(api.calls.filter((call) => call.path.includes("/renew")).length, 0, "无令牌读回后续期了会话");
  assert.equal(api.calls.filter((call) => call.path.includes("/input")).length, 0, "无令牌读回后开放了输入");
});

test("离开兼容投影取消在途创建，迟到 201 只按 sessionId 清理", async () => {
  const clock = fakeClock();
  let releaseCreate;
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") {
      return new Promise((resolve) => {
        releaseCreate = () => resolve({ ...viewOf({ sessionId: "late-2" }), token: "late-token" });
      });
    }
    if (call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/late-2") {
      return viewOf({ sessionId: "late-2", state: "closed", reason: "terminal_connection_lost" });
    }
    if (call.method === "GET" && call.path === "/api/v1/terminal/sessions/late-2") {
      return viewOf({ sessionId: "late-2", state: "closed", reason: "terminal_connection_lost" });
    }
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  const pending = clickTerminal(terminal, "data-terminal-confirm");
  assert.equal(terminal.state.pending, true);
  const incompatible = terminal.adopt(terminalPage({ presentation: "terminal-v2" }), "Member");
  assert.equal(incompatible.kind, "incompatible");
  assert.equal(terminal.state.kind, "incompatible");
  assert.equal(terminal.state.pending, false, "离开兼容投影仍保持创建在途");
  releaseCreate();
  await pending;
  await clock.flush();
  assert.equal(api.calls.filter((call) => call.method === "DELETE" && call.path === "/api/v1/terminal/sessions/late-2").length, 1);
  assert.equal(api.calls.filter((call) => call.path.includes("/attach")).length, 0, "使用了迟到令牌接入");
  assert.equal(api.calls.filter((call) => call.path.includes("/renew")).length, 0, "使用了迟到令牌续期");
  assert.equal(api.calls.filter((call) => call.path.includes("/input")).length, 0, "使用了迟到会话输入");
  assert.match(renderTerminalIncompatible("terminal-v2"), /terminal-v2/);
});

test("跨帧 UTF-8 使用连续解码器保持完整字符", async () => {
  const clock = fakeClock();
  const stream = channel();
  const api = terminalApi((call) => {
    if (call.method === "POST" && call.path === "/api/v1/terminal/sessions") return { ...viewOf(), token: "tok" };
    if (call.method === "POST" && call.path.startsWith("/api/v1/terminal/sessions/s1/attach?")) return ndjsonResponse(stream);
    throw new Error(`unexpected ${call.method} ${call.path}`);
  });
  const terminal = terminalOf(api, clock);
  terminal.adopt(terminalPage(), "Member");
  clickTerminal(terminal, "data-terminal-type", "node");
  clickTerminal(terminal, "data-terminal-node", "0");
  await clickTerminal(terminal, "data-terminal-confirm");
  stream.push(`${JSON.stringify({ type: "state", sessionId: "s1", view: viewOf({ state: "connected" }) })}\n`);
  await clock.flush();
  stream.push(`${JSON.stringify({ type: "output", sessionId: "s1", data: Buffer.from([0xe4, 0xb8]).toString("base64") })}\n`);
  await clock.flush();
  assert.equal(terminal.state.session.output, "");
  stream.push(`${JSON.stringify({ type: "output", sessionId: "s1", data: Buffer.from([0xad]).toString("base64") })}\n`);
  await clock.flush();
  assert.equal(terminal.state.session.output, "中");
  assert.match(renderTerminalSurface(terminal.state), /中/);
});
