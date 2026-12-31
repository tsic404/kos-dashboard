// The built-in terminal page (DASH-C-87, KOSD-C-90..96, CONSOLE-C-8..18).
// The shell mounts this control only when the control plane's single-page
// answer names the terminal page and carries the terminal-v1 presentation;
// every other page keeps its ordinary projection. The control owns the
// selected target, the session lifecycle, the NDJSON stream and the cleanup
// the design fixes, so no terminal package asset, frame or second backend is
// ever loaded.

import { escapeHtml } from "./html.js";

export const TERMINAL_PAGE_ID = "terminal";
export const TERMINAL_PRESENTATION = "terminal-v1";
export const STREAM_TIMEOUT_MS = 45000;
// The create binding is guaranteed to outlive the first confirmation for at
// least the token lifetime (KOSD-C-90, KOSD-C-91): within this window the same
// confirmation may resend its Idempotency-Key to read back an unknown result.
export const CREATE_RETRY_WINDOW_MS = 5 * 60 * 1000;

const PRESENTATION_PATTERN = /^terminal-v[1-9][0-9]*$/;
const RENEW_MARGIN_MS = 60000;
const EMPTY_TARGETS = "无可连接目标";
const VIEW_FIELDS = [
  "sessionId",
  "targetType",
  "targetId",
  "targetUid",
  "namespace",
  "container",
  "executionIdentity",
  "state",
  "reason",
  "expiresAt",
  "idleTimeoutMinutes",
  "limits",
  "usage",
];

const STATE_LABELS = { connecting: "连接中", connected: "已连接", closed: "已关闭", failed: "失败" };
const RECEIPT_LABELS = {
  accepted: "已接收",
  rejected: "未接收",
  unknown: "结果未知",
  duplicate: "重复序号（只读回）",
};

export const TERMINAL_REASON_TEXT = {
  terminal_forbidden: "无权执行该终端操作",
  terminal_target_unavailable: "目标不可用",
  terminal_target_source_unavailable: "目标来源不可用",
  terminal_unauthenticated: "身份失效或未认证",
  terminal_target_ended: "目标已结束",
  terminal_node_unreachable: "节点不可达",
  terminal_executor_unavailable: "节点执行器不可用",
  terminal_credential_boundary_unavailable: "凭据边界不可用",
  terminal_audit_unavailable: "审计不可用",
  terminal_session_limit: "会话数量已达上限",
  terminal_session_ended: "会话已结束",
  terminal_token_expired: "令牌已过期",
  terminal_idle_timeout: "空闲超时已结束",
  terminal_connection_lost: "连接已丢失",
  terminal_component_uninstalled: "终端组件已卸载",
  terminal_component_disabled: "终端组件已停用",
  terminal_stream_unavailable: "当前控制面不提供终端交互流",
  terminal_create_unknown: "创建结果未知",
  terminal_input_receipt_invalid: "输入回执无效",
  terminal_invalid_field: "终端请求字段无效",
  internal: "控制面不可达",
  conflict: "请求冲突",
  invalid_field: "请求字段无效",
  invalid_request: "请求无效",
};

// terminalSurfaceOf recognises the terminal from the top-level fields of a
// successful single-page answer (DASH-C-87, KOSD-C-53): the id must be
// `terminal` and the presentation must be `terminal-v` plus a positive decimal
// with no leading zero, matched case-sensitively. A missing marker, another id
// or a malformed presentation keeps the ordinary page rendering; a supported
// format that names another version gets the incompatible screen and no
// terminal calls.
export function terminalSurfaceOf(page) {
  if (!page || page.id !== TERMINAL_PAGE_ID) return { kind: "plain" };
  const presentation = typeof page.presentation === "string" ? page.presentation : "";
  if (!PRESENTATION_PATTERN.test(presentation)) return { kind: "plain" };
  if (presentation === TERMINAL_PRESENTATION) return { kind: "terminal", version: presentation };
  return { kind: "incompatible", version: presentation };
}

function reasonText(code) {
  if (!code) return "—";
  return TERMINAL_REASON_TEXT[code] || code;
}

function clockTime(value) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  const pad = (part) => String(part).padStart(2, "0");
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

function stateLabel(session) {
  if (!session) return "—";
  if (session.replayOnly && !session.terminalLocked) return "仅读回";
  return STATE_LABELS[session.state] || session.state || "—";
}

function encodeBase64(bytes) {
  let binary = "";
  for (let offset = 0; offset < bytes.length; offset += 0x8000) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + 0x8000));
  }
  return btoa(binary);
}

function decodeBase64(text) {
  if (typeof text !== "string" || text.length === 0) throw new Error("empty base64");
  const binary = atob(text);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index);
  return bytes;
}

// inputEnabled states the exact condition under which the control accepts
// input: the stream's connected frame arrived, the stream is still reading and
// the session has no confirmed or unknown end behind it (DASH-C-87).
function inputEnabled(session) {
  return Boolean(
    session &&
      session.connected &&
      session.streamOpen &&
      !session.ended &&
      !session.replayOnly &&
      !session.settling &&
      !session.failure,
  );
}

// terminalFrameValid applies the terminal-frame fields fixed by KOSD-C-90: a
// closed/failed view needs a reason, and a failed frame carries an error
// object at the frame level whose code names the same reason. A frame missing
// either field is malformed and settles through the normal DELETE and readback
// instead of locking the session.
function terminalFrameValid(frame, view) {
  if (!view || typeof view !== "object") return false;
  if (view.state !== "closed" && view.state !== "failed") return false;
  if (typeof view.reason !== "string" || view.reason.trim() === "") return false;
  if (view.state === "failed") {
    if (!frame.error || typeof frame.error !== "object") return false;
    if (frame.error.code !== view.reason) return false;
  }
  return true;
}

// httpTerminalViewValid confirms an end from an HTTP session view: it must
// belong to this session and carry a terminal state with the required reason.
// HTTP views are not stream frames, so they need no stream error object.
function httpTerminalViewValid(view, sessionId) {
  if (!view || typeof view !== "object") return false;
  if (view.sessionId !== sessionId) return false;
  if (view.state !== "closed" && view.state !== "failed") return false;
  return typeof view.reason === "string" && view.reason.trim() !== "";
}

function newIdempotencyKey() {
  const random =
    globalThis.crypto && typeof globalThis.crypto.randomUUID === "function"
      ? globalThis.crypto.randomUUID()
      : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
  // 1..64 ASCII letters, digits, underscore and hyphen (KOSD-C-90).
  return `t-${random}`.replace(/[^A-Za-z0-9_-]/g, "").slice(0, 64);
}

function failureOf(status, payload) {
  const error = payload && payload.error ? payload.error : {};
  return {
    status,
    code: error.code || (status === 0 ? "network" : "internal"),
    message: error.message || "",
    stage: error.stage || "",
    retryable: Boolean(error.retryable),
    requiresUserAction: Boolean(error.requires_user_action ?? error.requiresUserAction),
    sideEffects: typeof error.sideEffects === "string" ? error.sideEffects : "",
  };
}

// createOutcomeUnknown distinguishes a refusal that proves nothing was created
// (an explicit control-plane sideEffects:none envelope) from a lost answer, a
// network error or a gateway 502/504, where the control plane may have created
// the session and the confirmation must keep its key for a readback.
function createOutcomeUnknown(failure) {
  if (!failure) return true;
  const status = typeof failure.status === "number" ? failure.status : 0;
  if (status === 0 || status === 502 || status === 504) return true;
  if (failure.sideEffects !== "none") return true;
  return failure.code === "internal" || failure.code === "network";
}

async function readEnvelope(response) {
  const text = await response.text();
  if (!text) return null;
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

function viewOf(payload) {
  const view = {};
  if (!payload || typeof payload !== "object") return view;
  for (const key of VIEW_FIELDS) {
    if (payload[key] !== undefined && payload[key] !== null) view[key] = payload[key];
  }
  return view;
}

function readItems(page, role) {
  const items = page && Array.isArray(page.items) ? page.items : [];
  const valueOf = (id) => {
    const item = items.find((entry) => entry && entry.id === id);
    return item ? item.value : null;
  };
  const types = valueOf("target-types") || {};
  const nodeValue = valueOf("node-targets") || {};
  const podValue = valueOf("pod-targets") || {};
  const node = types.node || {};
  const pod = types.pod || {};
  const nodeAvailable = typeof node.available === "boolean" ? node.available : role === "Owner";
  const podAvailable = typeof pod.available === "boolean" ? pod.available : role === "Owner" || role === "Member";
  return {
    node: { available: nodeAvailable, identity: node.identity || "root@node", requiredRole: node.requiredRole || "Owner" },
    pod: { available: podAvailable, requiredRole: pod.requiredRole || "Member" },
    nodeTargets: Array.isArray(nodeValue.items) ? nodeValue.items : [],
    nodeReason: typeof nodeValue.reason === "string" ? nodeValue.reason : "",
    nodeEmpty: typeof nodeValue.empty === "string" && nodeValue.empty ? nodeValue.empty : EMPTY_TARGETS,
    podTargets: Array.isArray(podValue.items) ? podValue.items : [],
    podReason: typeof podValue.reason === "string" ? podValue.reason : "",
    podEmpty: typeof podValue.empty === "string" && podValue.empty ? podValue.empty : EMPTY_TARGETS,
  };
}

function emptyItems() {
  return {
    node: { available: false, identity: "root@node", requiredRole: "Owner" },
    pod: { available: false, requiredRole: "Member" },
    nodeTargets: [],
    nodeReason: "",
    nodeEmpty: EMPTY_TARGETS,
    podTargets: [],
    podReason: "",
    podEmpty: EMPTY_TARGETS,
  };
}

function targetKey(target) {
  return [target.targetType, target.namespace || "", target.targetId || "", target.targetUid || "", target.container || ""].join("\u0000");
}

function targetStillListed(target, items) {
  if (!target) return false;
  if (target.targetType === "node") {
    return items.nodeTargets.some(
      (node) => node.targetId === target.targetId && (node.targetUid || "") === (target.targetUid || ""),
    );
  }
  if (target.targetType === "pod") {
    return items.podTargets.some(
      (pod) =>
        pod.namespace === target.namespace &&
        pod.pod === target.targetId &&
        (pod.targetUid || "") === (target.targetUid || "") &&
        (pod.containers || []).includes(target.container),
    );
  }
  return false;
}

function targetSummary(target) {
  if (!target) return "—";
  if (target.targetType === "node") return `节点 ${target.targetId || "—"}`;
  if (target.targetType === "pod") {
    const application = target.application ? `（${target.application}）` : "";
    return `Pod ${target.namespace || "—"}/${target.targetId || "—"} · 容器 ${target.container || "—"}${application}`;
  }
  return target.targetId || "—";
}

function sessionTargetSummary(session) {
  const view = (session && session.view) || {};
  const target = {
    targetType: view.targetType,
    targetId: view.targetId,
    namespace: view.namespace,
    container: view.container,
    application: session && session.application,
  };
  return targetSummary(target);
}

function limitsText(view) {
  const limits = view && view.limits;
  if (!limits || typeof limits !== "object") return "—";
  const account = Number.isFinite(limits.account) ? limits.account : "—";
  const target = Number.isFinite(limits.target) ? limits.target : "—";
  return `账号 ${account} · 目标 ${target}`;
}

function usageText(session) {
  if (!session || session.unknown) return "未知";
  const usage = session.view && session.view.usage;
  if (!usage || typeof usage !== "object") return "未知";
  const account = Number.isFinite(usage.account) ? usage.account : "未知";
  const target = Number.isFinite(usage.target) ? usage.target : "未知";
  return `账号 ${account} · 目标 ${target}`;
}

const DEFAULT_CLOCK = {
  now: () => Date.now(),
  setTimeout: (callback, delay) => setTimeout(callback, delay),
  clearTimeout: (handle) => clearTimeout(handle),
};

// createTerminal owns one terminal page's control: target selection, session
// creation, attach streaming, ordered input and the single idempotent end with
// its readback. The clock is injected so the 45 second watchdogs and renewals
// are exercised without waiting.
export function createTerminal({ api, clock = DEFAULT_CLOCK, onChange = () => {}, onOutput = null } = {}) {
  const timer = clock && typeof clock.setTimeout === "function" ? clock : DEFAULT_CLOCK;
  const now = typeof timer.now === "function" ? () => timer.now() : () => Date.now();
  const state = {
    active: false,
    kind: "plain",
    version: "",
    step: "select",
    type: "",
    items: emptyItems(),
    selected: null,
    pending: false,
    createError: null,
    notice: null,
    session: null,
    inputNotice: "",
    attempt: null,
  };
  let unloaded = false;

  function emit() {
    if (!unloaded) onChange();
  }

  // abandonAttempt detaches any in-flight create from this confirmation so a
  // late 201 is only cleaned up by its session id and never attached
  // (DASH-C-87, DASH-TC-166).
  function abandonAttempt() {
    if (state.attempt) state.attempt.abandoned = true;
    state.attempt = null;
  }

  function resetSelection() {
    state.step = "select";
    state.type = "";
    state.selected = null;
    state.pending = false;
    state.createError = null;
    state.notice = null;
    state.inputNotice = "";
    abandonAttempt();
  }

  function typeAvailable(type, items) {
    if (type === "node") return Boolean(items.node && items.node.available);
    if (type === "pod") return Boolean(items.pod && items.pod.available);
    return false;
  }

  function clearWatchdog(session) {
    if (session.timer !== null && session.timer !== undefined) {
      timer.clearTimeout(session.timer);
      session.timer = null;
    }
  }

  function clearRenew(session) {
    if (session.renewTimer !== null && session.renewTimer !== undefined) {
      timer.clearTimeout(session.renewTimer);
      session.renewTimer = null;
    }
  }

  function clearTimers(session) {
    clearWatchdog(session);
    clearRenew(session);
  }

  function armWatchdog(session) {
    clearWatchdog(session);
    if (session.ended) return;
    session.timer = timer.setTimeout(() => {
      session.timer = null;
      if (session.ended) return;
      session.interruption = "timeout";
      void streamFailure(session, "timeout");
    }, STREAM_TIMEOUT_MS);
  }

  function stopStream(session) {
    const abort = session.streamAbort;
    session.streamAbort = null;
    session.reader = null;
    session.streamOpen = false;
    if (abort) {
      try {
        abort.abort();
      } catch {
        // The stream is already closed.
      }
    }
  }

  function clearInput(session) {
    session.queue = [];
    session.inFlight = null;
  }

  // flushOutput emits any bytes the continuous decoder held back for a
  // complete UTF-8 sequence once the byte stream has ended.
  function flushOutput(session) {
    if (!session || !session.decoder) return;
    try {
      session.output += session.decoder.decode();
    } catch {
      // The decoder was already flushed.
    }
  }

  function stopEverything(session) {
    session.ended = true;
    session.connected = false;
    session.token = "";
    flushOutput(session);
    clearTimers(session);
    stopStream(session);
    clearInput(session);
  }

  function applyView(session, incoming) {
    if (!incoming || typeof incoming !== "object") return;
    const terminal = incoming.state === "closed" || incoming.state === "failed";
    // A late non-terminal view never overwrites a confirmed terminal state.
    if (session.ended && !terminal) return;
    if (session.terminalLocked) return;
    for (const key of VIEW_FIELDS) {
      if (incoming[key] !== undefined && incoming[key] !== null) session.view[key] = incoming[key];
    }
    if (typeof incoming.state === "string") session.state = incoming.state;
    if (typeof incoming.reason === "string") session.reason = incoming.reason;
    if (incoming.error && typeof incoming.error === "object") session.error = incoming.error;
    if (terminal) session.terminalLocked = true;
  }

  function newSession(payload, target) {
    const view = { ...(target ? viewOf(target) : {}), ...viewOf(payload) };
    if (!view.sessionId && payload && payload.sessionId) view.sessionId = payload.sessionId;
    return {
      id: view.sessionId || "",
      token: "",
      view,
      state: view.state || "connecting",
      reason: view.reason || "",
      error: null,
      connected: false,
      sawFrame: false,
      streamOpen: false,
      ended: false,
      unknown: false,
      terminalLocked: false,
      replayOnly: false,
      output: "",
      decoder: new TextDecoder("utf-8"),
      receipts: [],
      queue: [],
      inFlight: null,
      nextSequence: 1,
      timer: null,
      renewTimer: null,
      streamAbort: null,
      reader: null,
      failure: null,
      interruption: "",
      settling: null,
      audit: { events: [], nextCursor: "", loaded: false, loading: false, error: null },
    };
  }

  function finishTerminal(session, view, error) {
    applyView(session, view);
    if (error && typeof error === "object") session.error = error;
    session.state = view.state;
    session.reason = typeof view.reason === "string" ? view.reason : session.reason;
    session.ended = true;
    session.connected = false;
    session.terminalLocked = true;
    session.token = "";
    flushOutput(session);
    clearTimers(session);
    stopStream(session);
    clearInput(session);
    emit();
  }

  // settleEnd is the one idempotent DELETE and GET readback every abnormal end
  // and active disconnect shares (DASH-C-87, DASH-TC-166). A confirmed terminal
  // view keeps the control plane's state and reason; anything else is reported
  // as unknown instead of a released session.
  function settleEnd(session) {
    if (!session || !session.id) return Promise.resolve();
    if (session.settling) return session.settling;
    session.ended = true;
    session.connected = false;
    session.token = "";
    flushOutput(session);
    clearTimers(session);
    stopStream(session);
    clearInput(session);
    emit();
    session.settling = (async () => {
      const path = `/api/v1/terminal/sessions/${encodeURIComponent(session.id)}`;
      let deleted = null;
      try {
        deleted = await api.exchange("DELETE", path);
      } catch {
        deleted = null;
      }
      let readback = null;
      try {
        readback = await api.exchange("GET", path);
      } catch {
        readback = null;
      }
      const confirmed = [deleted, readback].find(
        (answer) => answer && answer.status === 200 && httpTerminalViewValid(answer.body, session.id),
      );
      const terminal = confirmed && confirmed.body;
      if (terminal) {
        applyView(session, terminal);
        session.state = terminal.state;
        session.reason = terminal.reason;
        session.terminalLocked = true;
        session.unknown = false;
      } else {
        session.unknown = true;
      }
      emit();
    })();
    return session.settling;
  }

  async function cleanupById(sessionId) {
    if (!sessionId) return;
    const path = `/api/v1/terminal/sessions/${encodeURIComponent(sessionId)}`;
    try {
      await api.write("DELETE", path);
    } catch {
      // The best effort cleanup continues with the readback.
    }
    try {
      await api.get(path);
    } catch {
      // The cleanup result stays unknown; no session state is shown.
    }
  }

  function streamFailure(session, kind) {
    if (!session || session.ended) return Promise.resolve();
    if (kind !== "timeout" && kind !== "input" && kind !== "attach") {
      if (!session.failure) session.interruption = session.interruption || kind;
    }
    return settleEnd(session);
  }

  function inputCancelled(session) {
    session.queue = [];
    session.inFlight = null;
  }

  function inputFailure(session, failure) {
    if (!session || session.ended) return;
    session.failure = failure;
    session.interruption = "input";
    inputCancelled(session);
    void settleEnd(session);
  }

  function sendInput(session, sequence, data) {
    const request = api.raw(
      "POST",
      `/api/v1/terminal/sessions/${encodeURIComponent(session.id)}/input?${attachQuery(session.view)}`,
      {
        headers: {
          Accept: "application/json",
          "Content-Type": "application/json",
          Authorization: `Bearer ${session.token}`,
        },
        credentials: "omit",
        body: JSON.stringify({ sequence, data }),
      },
    );
    request
      .then(async (response) => {
        const payload = await readEnvelope(response);
        if (session.ended) return;
        session.inFlight = null;
        if (response.status === 200) {
          const duplicateValid =
            payload === null ||
            typeof payload !== "object" ||
            payload.duplicate === undefined ||
            typeof payload.duplicate === "boolean";
          const valid =
            payload &&
            typeof payload === "object" &&
            payload.sequence === sequence &&
            ["accepted", "rejected", "unknown"].includes(payload.result) &&
            duplicateValid;
          if (!valid) {
            // A 200 whose body was lost, unreadable or does not match the
            // sent sequence or receipt types is not a receipt: stop input and
            // settle instead of consuming the number or resending the batch
            // (DASH-C-87, KOSD-C-90).
            inputFailure(session, {
              status: response.status,
              code: "terminal_input_receipt_invalid",
              message: TERMINAL_REASON_TEXT.terminal_input_receipt_invalid,
              stage: "input",
              retryable: false,
              requiresUserAction: false,
              sideEffects: "unknown",
            });
            return;
          }
          const receipt = {
            sequence: payload.sequence,
            result: payload.result,
            duplicate: Boolean(payload.duplicate),
          };
          session.receipts.push(receipt);
          session.nextSequence = Math.max(session.nextSequence, receipt.sequence + 1);
          emit();
          pumpInput(session);
          return;
        }
        const failure = failureOf(response.status, payload);
        if (failure.status === 400 && (failure.code === "invalid_field" || failure.code === "invalid_request")) {
          // A rejected batch never consumes its sequence number: the next new
          // batch reuses it, and this batch is not resent automatically.
          session.receipts.push({ sequence, result: "rejected", code: failure.code });
          emit();
          pumpInput(session);
          return;
        }
        inputFailure(session, failure);
      })
      .catch(() => {
        if (session.ended) return;
        session.inFlight = null;
        inputFailure(session, {
          status: 0,
          code: "terminal_input_unreachable",
          message: "输入请求未收到回执",
          stage: "input",
          retryable: false,
          requiresUserAction: false,
          sideEffects: "unknown",
        });
      });
  }

  function pumpInput(session) {
    if (!inputEnabled(session) || session.inFlight || session.queue.length === 0) return;
    const data = session.queue.shift();
    const sequence = session.nextSequence;
    session.inFlight = { sequence };
    sendInput(session, sequence, data);
  }

  function handleFrame(session, frame) {
    if (!frame || typeof frame !== "object") return false;
    if (typeof frame.type !== "string" || frame.sessionId !== session.id) return false;
    if (session.ended) return true;
    if (!session.sawFrame) {
      const firstView = frame.type === "state" ? frame.view : null;
      if (!firstView || typeof firstView !== "object" || firstView.state !== "connected") return false;
      session.sawFrame = true;
    }
    switch (frame.type) {
      case "state": {
        const view = frame.view;
        if (!view || typeof view !== "object") return false;
        if (view.sessionId && view.sessionId !== session.id) return false;
        if (view.state === "connected") {
          if (session.terminalLocked) return true;
          applyView(session, view);
          session.connected = true;
          session.streamOpen = true;
          armWatchdog(session);
          emit();
          return true;
        }
        if (view.state === "closed" || view.state === "failed") {
          if (!terminalFrameValid(frame, view)) return false;
          finishTerminal(session, view, frame.error);
          return true;
        }
        // A state frame without a protocol state is malformed: it must not
        // refresh the watchdog or keep input enabled (DASH-C-87).
        return false;
      }
      case "output": {
        if (!session.connected || session.ended) return false;
        let bytes;
        try {
          bytes = decodeBase64(frame.data);
        } catch {
          return false;
        }
        if (bytes.length < 1 || bytes.length > 65536) return false;
        // One continuous decoder keeps multibyte UTF-8 sequences split across
        // frames intact, and the bytes are shown as literal text.
        session.output += session.decoder.decode(bytes, { stream: true });
        armWatchdog(session);
        if (onOutput) onOutput(session);
        else emit();
        return true;
      }
      case "heartbeat": {
        if (!session.connected) return false;
        armWatchdog(session);
        return true;
      }
      default:
        return false;
    }
  }

  function attachQuery(view) {
    const query = new URLSearchParams();
    query.set("targetType", view.targetType || "");
    query.set("targetId", view.targetId || "");
    query.set("targetUid", view.targetUid || "");
    query.set("namespace", view.namespace || "");
    query.set("container", view.container || "");
    return query.toString();
  }

  function attachRefused(session, failure) {
    session.failure = failure;
    session.interruption = "attach";
    void settleEnd(session);
  }

  async function attach(session) {
    if (session.ended || !session.id || !session.token) return;
    const abort = new AbortController();
    session.streamAbort = abort;
    session.streamOpen = true;
    armWatchdog(session);
    let response;
    try {
      response = await api.raw(
        "POST",
        `/api/v1/terminal/sessions/${encodeURIComponent(session.id)}/attach?${attachQuery(session.view)}`,
        {
          headers: { Accept: "application/x-ndjson", Authorization: `Bearer ${session.token}` },
          credentials: "omit",
          signal: abort.signal,
        },
      );
    } catch {
      if (session.ended) return;
      void streamFailure(session, "attach");
      return;
    }
    if (session.ended) {
      try {
        if (response.body && typeof response.body.cancel === "function") await response.body.cancel();
      } catch {
        // The body is already gone.
      }
      return;
    }
    if (!response.ok) {
      let payload = null;
      try {
        payload = await readEnvelope(response);
      } catch {
        payload = null;
      }
      attachRefused(session, failureOf(response.status, payload));
      return;
    }
    const contentType =
      response.headers && typeof response.headers.get === "function" ? response.headers.get("content-type") || "" : "";
    if (!contentType.toLowerCase().startsWith("application/x-ndjson") || !response.body || typeof response.body.getReader !== "function") {
      // A control plane without the native stream is never treated as usable
      // and never downgraded to the JSON attach mode (DASH-C-87, DASH-TC-166).
      session.failure = {
        status: response.status,
        code: "terminal_stream_unavailable",
        message: TERMINAL_REASON_TEXT.terminal_stream_unavailable,
        stage: "connect",
        retryable: false,
        requiresUserAction: false,
        sideEffects: "none",
      };
      session.interruption = "stream";
      void settleEnd(session);
      return;
    }
    const reader = response.body.getReader();
    session.reader = reader;
    const decoder = new TextDecoder();
    let buffer = "";
    try {
      for (;;) {
        const chunk = await reader.read();
        if (session.ended) return;
        if (chunk.done) {
          if (buffer.trim() !== "") {
            void streamFailure(session, "malformed");
          } else {
            void streamFailure(session, "eof");
          }
          return;
        }
        buffer += decoder.decode(chunk.value, { stream: true });
        let index;
        while ((index = buffer.indexOf("\n")) >= 0) {
          let line = buffer.slice(0, index);
          buffer = buffer.slice(index + 1);
          if (line.endsWith("\r")) line = line.slice(0, -1);
          if (line.trim() === "") {
            void streamFailure(session, "malformed");
            return;
          }
          let frame;
          try {
            frame = JSON.parse(line);
          } catch {
            void streamFailure(session, "malformed");
            return;
          }
          if (!handleFrame(session, frame)) {
            void streamFailure(session, "malformed");
            return;
          }
          if (session.ended) return;
        }
      }
    } catch {
      if (!session.ended) void streamFailure(session, "stream");
    }
  }

  function scheduleRenew(session) {
    clearRenew(session);
    if (session.ended || !session.view || !session.view.expiresAt) return;
    const expires = Date.parse(session.view.expiresAt);
    if (!Number.isFinite(expires)) return;
    const delay = Math.max(1000, expires - now() - RENEW_MARGIN_MS);
    session.renewTimer = timer.setTimeout(() => {
      session.renewTimer = null;
      void renewToken(session);
    }, delay);
  }

  async function renewToken(session) {
    if (session.ended || !session.id) return;
    const expires = Date.parse(session.view.expiresAt);
    if (Number.isFinite(expires) && expires <= now()) {
      session.interruption = "token";
      void settleEnd(session);
      return;
    }
    try {
      const payload = await api.write("POST", `/api/v1/terminal/sessions/${encodeURIComponent(session.id)}/renew`);
      if (session.ended) return;
      if (payload && typeof payload.token === "string" && payload.token) session.token = payload.token;
      applyView(session, payload || {});
      scheduleRenew(session);
      emit();
    } catch (failure) {
      if (session.ended) return;
      if (failure && (failure.code === "terminal_session_ended" || failure.status === 401)) {
        session.failure = failureOf(failure.status || 0, { error: failure });
        void settleEnd(session);
        return;
      }
      const remaining = Number.isFinite(expires) ? expires - now() : 0;
      if (remaining <= 1000) {
        session.interruption = "token";
        void settleEnd(session);
        return;
      }
      session.renewTimer = timer.setTimeout(() => {
        session.renewTimer = null;
        void renewToken(session);
      }, Math.min(remaining - 1000, 15000));
    }
  }

  async function confirmTarget() {
    if (!state.selected || state.pending) return;
    const target = state.selected;
    const key = targetKey(target);
    if (state.attempt && state.attempt.targetKey === key && state.attempt.unknownOutcome) {
      if (now() - state.attempt.confirmedAt >= CREATE_RETRY_WINDOW_MS) {
        // The binding is not guaranteed past the retry window: never resend
        // the old key and never swap in a new key silently under this
        // confirmation. The user has to confirm again for a fresh session.
        abandonAttempt();
        state.createError = {
          status: 0,
          code: "terminal_create_unknown",
          message: "已超过读回窗口，无法读回上次会话；请重新确认后再新建会话",
          stage: "connect",
          retryable: false,
          requiresUserAction: true,
          sideEffects: "unknown",
        };
        emit();
        return;
      }
    }
    if (!state.attempt || state.attempt.targetKey !== key) {
      state.attempt = {
        key: newIdempotencyKey(),
        targetKey: key,
        target,
        abandoned: false,
        unknownOutcome: false,
        confirmedAt: now(),
      };
    }
    const attempt = state.attempt;
    state.pending = true;
    state.createError = null;
    state.notice = null;
    emit();
    const body = {
      extension: "kos-console",
      targetType: target.targetType,
      targetId: target.targetId || "",
      targetUid: target.targetUid || "",
      namespace: target.namespace || "",
      container: target.container || "",
    };
    let payload;
    try {
      payload = await api.write("POST", "/api/v1/terminal/sessions", body, { "Idempotency-Key": attempt.key });
    } catch (failure) {
      if (attempt.abandoned || state.attempt !== attempt) return;
      state.pending = false;
      const priorUnknown = attempt.unknownOutcome;
      if (failure && failure.code === "terminal_target_unavailable") {
        if (!priorUnknown) state.attempt = null;
        state.selected = null;
        state.step = "select";
        state.notice = { code: "terminal_target_unavailable", message: "目标不可用" };
        emit();
        return;
      }
      const info = {
        status: failure && failure.status ? failure.status : 0,
        code: (failure && failure.code) || "internal",
        message: (failure && failure.message) || "",
        stage: (failure && failure.stage) || "",
        retryable: Boolean(failure && failure.retryable),
        requiresUserAction: Boolean(failure && failure.requiresUserAction),
        sideEffects: (failure && failure.sideEffects) || "",
      };
      // Once a create answer was lost, a later same-key readback refusal that
      // claims no side effects cannot prove the original create did not
      // happen: keep the unknown result and its key until the session id is
      // confirmed, the attempt is abandoned or the retry window ends.
      const unknown = priorUnknown || createOutcomeUnknown(info);
      if (unknown) {
        info.code = "terminal_create_unknown";
        if (priorUnknown && !createOutcomeUnknown(info)) {
          info.message = "读回暂未得到结果；可再次确认并沿用同一幂等键读回原会话";
        } else if (info.status === 0) {
          info.message = "可再次确认并沿用同一幂等键读回原会话";
        }
        info.sideEffects = "unknown";
        info.retryable = false;
        attempt.unknownOutcome = true;
      }
      state.createError = info;
      if (!unknown && !info.retryable) state.attempt = null;
      emit();
      return;
    }
    if (attempt.abandoned || state.attempt !== attempt) {
      // A create that lands after the page left or the attempt was abandoned
      // is cleaned up by its session id only; its token is never used.
      if (payload && payload.sessionId) void cleanupById(payload.sessionId);
      return;
    }
    state.pending = false;
    if (!payload || typeof payload !== "object" || !payload.sessionId) {
      // A successful status without a readable session id still may have
      // created a session; the confirmation keeps its key for a readback.
      attempt.unknownOutcome = true;
      state.createError = {
        status: 0,
        code: "terminal_create_unknown",
        message: "可再次确认并沿用同一幂等键读回原会话",
        stage: "connect",
        retryable: false,
        requiresUserAction: false,
        sideEffects: "unknown",
      };
      emit();
      return;
    }
    state.attempt = null;
    const session = newSession(payload, target);
    state.session = session;
    state.step = "session";
    if (!payload.token) {
      // A 200 replay without a token is only readback: the session cannot be
      // attached, so it is cleaned up by its id and input stays disabled.
      session.replayOnly = true;
      emit();
      void settleEnd(session);
      return;
    }
    session.token = payload.token;
    emit();
    if (session.terminalLocked || session.ended) return;
    scheduleRenew(session);
    // The stream stays open for the whole session, so it runs beside the
    // confirm step instead of blocking the click that started it.
    void attach(session);
  }

  function chooseType(type) {
    if (!typeAvailable(type, state.items)) return;
    state.type = type;
    state.step = "select";
    state.selected = null;
    state.createError = null;
    state.notice = null;
    abandonAttempt();
    emit();
  }

  function confirmSelection(target) {
    state.selected = target;
    state.step = "confirm";
    state.createError = null;
    state.notice = null;
    abandonAttempt();
    emit();
  }

  function chooseNode(index) {
    const node = state.items.nodeTargets[index];
    if (!node) return;
    const identities = Array.isArray(node.executionIdentities) ? node.executionIdentities : [];
    confirmSelection({
      targetType: "node",
      targetId: node.targetId,
      targetUid: node.targetUid || "",
      namespace: "",
      container: "",
      executionIdentity: identities[0] || state.items.node.identity || "root@node",
    });
  }

  function choosePod(index, container) {
    const pod = state.items.podTargets[index];
    if (!pod || !Array.isArray(pod.containers) || !pod.containers.includes(container)) return;
    confirmSelection({
      targetType: "pod",
      targetId: pod.pod,
      targetUid: pod.targetUid || "",
      namespace: pod.namespace || "",
      container,
      application: pod.application || "",
    });
  }

  function back() {
    state.createError = null;
    state.notice = null;
    abandonAttempt();
    if (state.step === "confirm") {
      state.selected = null;
      state.step = "select";
    } else if (state.step === "select" && state.type) {
      state.type = "";
      state.selected = null;
    }
    emit();
  }

  function disconnect() {
    const session = state.session;
    if (!session || session.ended) return Promise.resolve();
    session.interruption = session.interruption || "user";
    return settleEnd(session);
  }

  function startNew() {
    const session = state.session;
    if (!session) return;
    if (!session.ended && !session.terminalLocked) return;
    stopEverything(session);
    state.session = null;
    state.step = "select";
    state.selected = null;
    state.type = "";
    state.createError = null;
    state.notice = null;
    abandonAttempt();
    state.inputNotice = "";
    emit();
  }

  function leaveSession() {
    abandonAttempt();
    const session = state.session;
    state.session = null;
    if (session && !session.ended && !session.settling) void settleEnd(session);
    else if (session) stopEverything(session);
    state.step = "select";
    state.selected = null;
    state.type = "";
    state.createError = null;
    state.notice = null;
    state.inputNotice = "";
  }

  function adopt(page, role = "") {
    const surface = terminalSurfaceOf(page);
    if (surface.kind !== "terminal") {
      if (state.session) leaveSession();
      // Leaving the compatible projection abandons an in-flight create even
      // when its 201 has not arrived yet; the late answer is cleaned up by id.
      abandonAttempt();
      state.pending = false;
      state.createError = null;
      state.notice = null;
      state.inputNotice = "";
      state.selected = null;
      state.step = "select";
      state.type = "";
      if (surface.kind === "incompatible") {
        state.active = true;
        state.kind = "incompatible";
        state.version = surface.version;
      } else {
        state.active = false;
        state.kind = "plain";
        state.version = "";
      }
      return surface;
    }
    if (state.kind !== "terminal") {
      resetSelection();
      state.session = null;
    }
    state.active = true;
    state.kind = "terminal";
    state.version = surface.version;
    state.items = readItems(page, role || "");
    if (state.type && !typeAvailable(state.type, state.items)) {
      state.type = "";
      state.selected = null;
      if (state.step === "confirm") state.step = "select";
    }
    if (state.selected && !targetStillListed(state.selected, state.items)) {
      state.selected = null;
      if (state.step === "confirm") state.step = "select";
    }
    return surface;
  }

  function leave() {
    leaveSession();
    state.active = false;
    state.kind = "plain";
    state.version = "";
  }

  function reset() {
    abandonAttempt();
    const session = state.session;
    state.session = null;
    if (session) stopEverything(session);
    state.active = false;
    state.kind = "plain";
    state.version = "";
    state.items = emptyItems();
    resetSelection();
  }

  function unload() {
    if (unloaded) return;
    unloaded = true;
    abandonAttempt();
    const session = state.session;
    state.session = null;
    if (!session) return;
    const live = !session.ended && Boolean(session.id);
    stopEverything(session);
    if (live) {
      const path = `/api/v1/terminal/sessions/${encodeURIComponent(session.id)}`;
      try {
        void api.raw("DELETE", path, { credentials: "same-origin", keepalive: true }).catch(() => {});
      } catch {
        // The page is leaving; the control plane ends the token's session.
      }
    }
  }

  function submitInput(text) {
    const session = state.session;
    if (!inputEnabled(session)) return false;
    // A single-line submit is a terminal line: without the terminator a real
    // non-TTY shell never executes the command (CONSOLE-TC-24).
    const value = `${String(text ?? "")}\n`;
    const bytes = new TextEncoder().encode(value);
    if (bytes.length < 1 || bytes.length > 65536) {
      state.inputNotice = "输入长度须为 1 至 65536 字节";
      emit();
      return false;
    }
    session.queue.push(encodeBase64(bytes));
    state.inputNotice = "";
    emit();
    pumpInput(session);
    return true;
  }

  async function loadAudit(cursor = "") {
    const session = state.session;
    if (!session || !session.id || session.audit.loading) return;
    session.audit.loading = true;
    session.audit.error = null;
    emit();
    const query = cursor ? `?cursor=${encodeURIComponent(cursor)}` : "";
    const path = `/api/v1/terminal/sessions/${encodeURIComponent(session.id)}/audit${query}`;
    try {
      const payload = await api.get(path);
      if (state.session !== session) return;
      const items = payload && Array.isArray(payload.items) ? payload.items : [];
      session.audit.events = cursor ? [...session.audit.events, ...items] : items;
      session.audit.nextCursor = payload && payload.nextCursor ? String(payload.nextCursor) : "";
      session.audit.loaded = true;
    } catch (failure) {
      if (state.session !== session) return;
      session.audit.error = {
        code: (failure && failure.code) || "internal",
        message: (failure && failure.message) || "审计读取失败",
        status: (failure && failure.status) || 0,
      };
    } finally {
      if (state.session === session) {
        session.audit.loading = false;
        emit();
      }
    }
  }

  function closestWith(target, attribute) {
    if (!target || typeof target.closest !== "function") return null;
    return target.closest(`[${attribute}]`);
  }

  // click handles the terminal control's own buttons; anything else returns
  // undefined so the shell's ordinary click routing keeps working.
  function click(target) {
    if (!state.active || state.kind !== "terminal") return undefined;
    const typeButton = closestWith(target, "data-terminal-type");
    if (typeButton) {
      chooseType(typeButton.getAttribute("data-terminal-type") || "");
      return undefined;
    }
    const containerButton = closestWith(target, "data-terminal-container");
    if (containerButton) {
      const podIndex = Number(containerButton.getAttribute("data-terminal-pod"));
      const container = containerButton.getAttribute("data-terminal-container") || "";
      choosePod(podIndex, container);
      return undefined;
    }
    const nodeButton = closestWith(target, "data-terminal-node");
    if (nodeButton) {
      chooseNode(Number(nodeButton.getAttribute("data-terminal-node")));
      return undefined;
    }
    const podButton = closestWith(target, "data-terminal-pod");
    if (podButton) {
      const pod = state.items.podTargets[Number(podButton.getAttribute("data-terminal-pod"))];
      if (pod && pod.selectedContainer) choosePod(Number(podButton.getAttribute("data-terminal-pod")), pod.selectedContainer);
      return undefined;
    }
    if (closestWith(target, "data-terminal-confirm")) return confirmTarget();
    if (closestWith(target, "data-terminal-back")) {
      back();
      return undefined;
    }
    if (closestWith(target, "data-terminal-end")) return disconnect();
    if (closestWith(target, "data-terminal-new")) {
      startNew();
      return undefined;
    }
    if (closestWith(target, "data-terminal-audit")) return loadAudit();
    const more = closestWith(target, "data-terminal-audit-more");
    if (more) return loadAudit(more.getAttribute("data-terminal-audit-more") || "");
    return undefined;
  }

  return {
    state,
    adopt,
    leave,
    reset,
    unload,
    click,
    submitInput,
    disconnect,
    loadAudit,
  };
}

// renderTerminalIncompatible is the whole page for a supported presentation
// format that names a version this host does not implement: no generic
// projection and no terminal session request (DASH-C-87, DASH-TC-166).
export function renderTerminalIncompatible(version) {
  return `<section class="terminal terminal-version" data-terminal-version="${escapeHtml(version)}">
  <h2>终端版本不兼容</h2>
  <p data-terminal-version-note>当前桌面不支持该终端页面声明的版本 <code>${escapeHtml(version)}</code>，未启动任何终端会话。</p>
</section>`;
}

function renderFailureBlock(failure, kind) {
  if (!failure) return "";
  const code = failure.code || "internal";
  const message = failure.message || reasonText(code);
  const attrs = kind ? ` data-terminal-${escapeHtml(kind)}="true"` : "";
  return `<section class="failure terminal-failure" data-terminal-error data-code="${escapeHtml(code)}"${attrs}>
  <p>${escapeHtml(reasonText(code))}${message && message !== reasonText(code) ? `：${escapeHtml(message)}` : ""}</p>
  ${failure.retryable ? `<p class="hint" data-terminal-retryable="true">可重新确认连接；本次确认沿用同一幂等键。</p>` : ""}
</section>`;
}

function renderEmptyList(reason, empty) {
  if (reason) {
    return `<p class="terminal-empty" data-terminal-empty="source" data-code="${escapeHtml(reason)}">${escapeHtml(reasonText(reason))}</p>`;
  }
  return `<p class="terminal-empty" data-terminal-empty="none">${escapeHtml(empty || EMPTY_TARGETS)}</p>`;
}

function renderTypeStep(state) {
  const buttons = [];
  if (state.items.node.available) {
    buttons.push(
      `<button type="button" class="terminal-type" data-terminal-type="node">
  <strong>节点</strong>
  <span class="hint">执行身份 ${escapeHtml(state.items.node.identity || "root@node")}</span>
</button>`,
    );
  }
  if (state.items.pod.available) {
    buttons.push(
      `<button type="button" class="terminal-type" data-terminal-type="pod">
  <strong>Pod 容器</strong>
  <span class="hint">进入获准应用的 Pod 容器</span>
</button>`,
    );
  }
  if (buttons.length === 0) return renderEmptyList("", EMPTY_TARGETS);
  return `<section class="terminal-step terminal-types" data-terminal-step="type">
  <h2>选择目标类型</h2>
  <div class="terminal-type-list">${buttons.join("")}</div>
</section>`;
}

function renderNodeStep(state) {
  const items = state.items.nodeTargets;
  if (items.length === 0) return renderEmptyList(state.items.nodeReason, state.items.nodeEmpty);
  const rows = items
    .map((node, index) => {
      const identities = Array.isArray(node.executionIdentities) ? node.executionIdentities.join("、") : "";
      const stale = node.stale
        ? `<span class="stale" data-stale="true">观测于 ${escapeHtml(clockTime(node.observedAt))}</span>`
        : "";
      return `<li>
  <button type="button" class="terminal-target" data-terminal-node="${index}">
    <strong>${escapeHtml(node.targetId || "—")}</strong>
    ${identities ? `<span class="hint">执行身份 ${escapeHtml(identities)}</span>` : ""}
    ${stale}
  </button>
</li>`;
    })
    .join("");
  return `<section class="terminal-step terminal-targets" data-terminal-step="node-targets">
  <h2>选择节点</h2>
  <ul class="terminal-list">${rows}</ul>
</section>`;
}

function renderPodStep(state) {
  const items = state.items.podTargets;
  if (items.length === 0) return renderEmptyList(state.items.podReason, state.items.podEmpty);
  const rows = items
    .map((pod, index) => {
      const containers = Array.isArray(pod.containers) ? pod.containers : [];
      const buttons = containers
        .map((container) => {
          const preselected = pod.selectedContainer === container;
          return `<button type="button" class="terminal-container" data-terminal-pod="${index}" data-terminal-container="${escapeHtml(container)}"${preselected ? ' data-terminal-preselected="true"' : ""}>${escapeHtml(container)}</button>`;
        })
        .join("");
      const stale = pod.stale
        ? `<span class="stale" data-stale="true">观测于 ${escapeHtml(clockTime(pod.observedAt))}</span>`
        : "";
      return `<li class="terminal-pod">
  <div class="terminal-pod-head">
    <strong>${escapeHtml(pod.namespace || "—")}/${escapeHtml(pod.pod || "—")}</strong>
    ${pod.application ? `<span class="hint">应用 ${escapeHtml(pod.application)}</span>` : ""}
    ${stale}
  </div>
  <div class="terminal-containers" role="group" aria-label="容器">${buttons}</div>
</li>`;
    })
    .join("");
  return `<section class="terminal-step terminal-targets" data-terminal-step="pod-targets">
  <h2>选择 Pod 容器</h2>
  <ul class="terminal-list">${rows}</ul>
</section>`;
}

function renderSelectStep(state) {
  const parts = [];
  if (state.notice) {
    const attrs = state.notice.code ? ` data-code="${escapeHtml(state.notice.code)}"` : "";
    parts.push(`<p class="terminal-notice" data-terminal-notice="true"${attrs}>${escapeHtml(state.notice.message || reasonText(state.notice.code))}</p>`);
  }
  if (!state.type) {
    parts.push(renderTypeStep(state));
    return parts.join("");
  }
  parts.push(
    `<div class="terminal-step-bar"><button type="button" class="terminal-back" data-terminal-back="true">返回类型</button></div>`,
  );
  parts.push(state.type === "node" ? renderNodeStep(state) : renderPodStep(state));
  return `<section class="terminal-step terminal-select" data-terminal-step="targets">${parts.join("")}</section>`;
}

function renderConfirmStep(state) {
  const target = state.selected;
  if (!target) return renderSelectStep(state);
  const node = target.targetType === "node";
  const impact = node
    ? `<p class="terminal-impact" data-terminal-impact="node">影响可能超出单个应用，请确认后再连接。</p>`
    : `<p class="terminal-impact" data-terminal-impact="pod">会话只进入所选 Pod 容器。</p>`;
  const retry = state.createError && state.createError.retryable ? "重试连接" : "连接";
  return `<section class="terminal-step terminal-confirm" data-terminal-step="confirm">
  <h2>确认连接</h2>
  <dl class="terminal-meta">
    <div data-terminal-meta="target"><dt>目标</dt><dd data-terminal-confirm-target>${escapeHtml(targetSummary(target))}</dd></div>
    <div data-terminal-meta="identity"><dt>执行身份</dt><dd data-terminal-confirm-identity>${escapeHtml(target.executionIdentity || "—")}</dd></div>
  </dl>
  ${impact}
  ${renderFailureBlock(state.createError, "create-error")}
  <div class="terminal-actions">
    <button type="button" class="terminal-primary" data-terminal-confirm="true"${state.pending ? " disabled" : ""}>${state.pending ? "正在连接…" : retry}</button>
    <button type="button" class="terminal-back" data-terminal-back="true"${state.pending ? " disabled" : ""}>返回选择</button>
  </div>
</section>`;
}

function renderReceipts(session) {
  if (!session.receipts || session.receipts.length === 0) return "";
  const rows = session.receipts
    .map((receipt) => {
      const duplicate = receipt.duplicate || receipt.result === "duplicate";
      const label = duplicate
        ? RECEIPT_LABELS.duplicate
        : RECEIPT_LABELS[receipt.result] || receipt.result || "结果未知";
      const code = receipt.code ? `（${escapeHtml(receipt.code)}）` : "";
      return `<li data-terminal-receipt data-sequence="${escapeHtml(receipt.sequence ?? "")}" data-result="${escapeHtml(duplicate ? "duplicate" : receipt.result || "unknown")}">#${escapeHtml(receipt.sequence ?? "—")} ${escapeHtml(label)}${code}</li>`;
    })
    .join("");
  return `<section class="terminal-receipts-section" data-terminal-receipts>
  <h3>输入回执</h3>
  <ol class="terminal-receipts">${rows}</ol>
</section>`;
}

function renderAudit(session) {
  const audit = session.audit;
  const events = audit.events
    .map((event) => {
      const parts = [event.event || "—", event.result || "—", event.actor || "—", clockTime(event.occurredAt)];
      if (event.sequence !== undefined && event.sequence !== null) parts.push(`序号 ${event.sequence}`);
      if (event.receipt) parts.push(String(event.receipt));
      return `<li data-terminal-audit-event="${escapeHtml(event.event || "")}" data-result="${escapeHtml(event.result || "")}">${escapeHtml(parts.join(" · "))}</li>`;
    })
    .join("");
  const error = audit.error
    ? `<p class="terminal-audit-error" data-terminal-audit-error data-code="${escapeHtml(audit.error.code)}">${escapeHtml(reasonText(audit.error.code))}${audit.error.message && audit.error.message !== reasonText(audit.error.code) ? `：${escapeHtml(audit.error.message)}` : ""}</p>`
    : "";
  const control = audit.loaded && audit.nextCursor
    ? `<button type="button" class="terminal-back" data-terminal-audit-more="${escapeHtml(audit.nextCursor)}"${audit.loading ? " disabled" : ""}>加载更多审计</button>`
    : `<button type="button" class="terminal-back" data-terminal-audit="true"${audit.loading ? " disabled" : ""}>${audit.loading ? "正在读取审计…" : "读取审计"}</button>`;
  return `<section class="terminal-audit" data-terminal-audit-section>
  <h3>会话审计</h3>
  ${control}
  ${error}
  ${events ? `<ol class="terminal-audit-list" data-terminal-audit-list>${events}</ol>` : ""}
</section>`;
}

function renderSessionStep(state) {
  const session = state.session;
  if (!session) return renderSelectStep(state);
  const view = session.view || {};
  const live = inputEnabled(session);
  const ended = session.ended || session.terminalLocked;
  const stateText = stateLabel(session);
  const reason = session.reason || (session.error && session.error.code) || "";
  const reasonBlock =
    session.terminalLocked || (ended && reason)
      ? `<p class="terminal-reason" data-terminal-reason="${escapeHtml(reason)}">结束原因：${escapeHtml(reasonText(reason))}</p>`
      : "";
  const unknownBlock = session.unknown
    ? `<p class="terminal-unknown" data-terminal-unknown="true">结束结果未知：未能确认会话已结束，占用可能尚未释放。</p>`
    : "";
  const readbackBlock =
    session.replayOnly && !session.terminalLocked
      ? `<p class="terminal-readback" data-terminal-readback="true">该会话只能读回，缺少可用令牌，正在清理且不会接入。</p>`
      : "";
  const interruptionBlock =
    session.interruption && !session.failure && !session.terminalLocked && session.unknown
      ? `<p class="terminal-interruption" data-terminal-interruption="${escapeHtml(session.interruption)}">连接中断，已停止输入并尝试结束会话。</p>`
      : "";
  const inputNotice = state.inputNotice
    ? `<p class="terminal-input-notice" data-terminal-input-notice="true">${escapeHtml(state.inputNotice)}</p>`
    : "";
  const form = live
    ? `<form class="terminal-form" data-terminal-form>
  <input class="terminal-input" data-terminal-input name="input" autocomplete="off" spellcheck="false" aria-label="终端输入" placeholder="输入后回车发送">
  <button type="submit">发送</button>
</form>`
    : "";
  const newButton = ended
    ? `<div class="terminal-actions"><button type="button" class="terminal-primary" data-terminal-new="true">重新确认并新建会话</button></div>`
    : "";
  const endButton = ended
    ? ""
    : `<button type="button" class="terminal-end" data-terminal-end="true">断开</button>`;
  return `<section class="terminal-session" data-terminal-session data-terminal-state="${escapeHtml(session.state)}" data-terminal-session-id="${escapeHtml(session.id)}">
  <header class="terminal-session-head">
    <h2>终端会话</h2>
    <span class="terminal-state" data-terminal-state-label>${escapeHtml(stateText)}</span>
    ${endButton}
  </header>
  <dl class="terminal-meta">
    <div data-terminal-meta="target"><dt>目标</dt><dd data-terminal-target>${escapeHtml(sessionTargetSummary(session))}</dd></div>
    <div data-terminal-meta="identity"><dt>执行身份</dt><dd data-terminal-identity>${escapeHtml(view.executionIdentity || "—")}</dd></div>
    <div data-terminal-meta="session"><dt>会话标识</dt><dd data-terminal-id>${escapeHtml(session.id || "—")}</dd></div>
    <div data-terminal-meta="state"><dt>状态</dt><dd data-terminal-state-value>${escapeHtml(stateText)}</dd></div>
    <div data-terminal-meta="expires"><dt>令牌到期</dt><dd data-terminal-expires>${escapeHtml(clockTime(view.expiresAt))}</dd></div>
    <div data-terminal-meta="idle"><dt>空闲时限</dt><dd data-terminal-idle>${escapeHtml(Number.isFinite(view.idleTimeoutMinutes) ? `${view.idleTimeoutMinutes} 分钟` : "—")}</dd></div>
    <div data-terminal-meta="limits"><dt>上限</dt><dd data-terminal-limits>${escapeHtml(limitsText(view))}</dd></div>
    <div data-terminal-meta="usage"><dt>占用</dt><dd data-terminal-usage>${escapeHtml(usageText(session))}</dd></div>
  </dl>
  ${failureBlock(session)}
  ${unknownBlock}
  ${readbackBlock}
  ${interruptionBlock}
  ${reasonBlock}
  <pre class="terminal-output" data-terminal-output tabindex="0" aria-label="终端输出">${escapeHtml(session.output)}</pre>
  ${inputNotice}
  ${form}
  ${newButton}
  ${renderReceipts(session)}
  ${renderAudit(session)}
</section>`;
}

function failureBlock(session) {
  if (!session.failure) return "";
  return renderFailureBlock(session.failure, "session-error");
}

// renderTerminalSurface renders the built-in control for one terminal-v1
// page. The caller has already chosen this control from terminalSurfaceOf, so
// no generic projection is rendered beside or instead of it (DASH-C-87).
export function renderTerminalSurface(terminal, role = "") {
  if (!terminal || !terminal.active) return "";
  if (terminal.kind === "incompatible") return renderTerminalIncompatible(terminal.version);
  if (terminal.kind !== "terminal") return "";
  if (terminal.step === "session" && terminal.session) return renderSessionStep(terminal);
  if (terminal.step === "confirm" && terminal.selected) return renderConfirmStep(terminal);
  return renderSelectStep(terminal);
}
