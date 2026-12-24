// Anonymous legacy-removal actions for desktop entries (DASH-C-86, DASH-C-88,
// KOSD-C-132). The browser consumes the approved `selections` in the order the
// trusted entry answered, exchanges a handle only when the user explicitly
// chooses an option, and submits only on an explicit confirmation. Until a
// read-back reports `succeeded`, nothing is reported as removed.

import { escapeHtml } from "./html.js";

// The four frozen public routes (KOSD-C-132). The BFF forwards them unchanged
// to the control plane's trusted entry (DASH-C-88).
export const LEGACY_SELECTIONS_PATH = "/api/v1/desktop-entries/legacy-removal/selections:read";
export const LEGACY_EXCHANGE_PATH = "/api/v1/desktop-entries/legacy-removal/handles:exchange";
export const LEGACY_REQUESTS_PATH = "/api/v1/desktop-entries/legacy-removal/requests";

// Stable error codes the public seam answers (KOSD-C-135, KOSD-C-138).
export const LEGACY_ERROR = {
  cutoverPending: "desktop_entry_cutover_pending",
  sourceUnavailable: "desktop_entry_source_unavailable",
  authorizationUnavailable: "legacy_removal_authorization_unavailable",
  extensionWriteUnavailable: "extension_write_unavailable",
  acceptanceUnknown: "legacy_removal_acceptance_unknown",
  targetChanged: "legacy_removal_target_changed",
  credentialExpired: "legacy_removal_credential_expired",
  credentialConsumed: "legacy_removal_credential_consumed",
  credentialRevoked: "legacy_removal_credential_revoked",
  forbidden: "legacy_removal_forbidden",
};

const UNAVAILABLE_CODES = new Set([
  LEGACY_ERROR.cutoverPending,
  LEGACY_ERROR.sourceUnavailable,
  LEGACY_ERROR.authorizationUnavailable,
  LEGACY_ERROR.extensionWriteUnavailable,
]);
const DENIED_CODES = new Set([
  LEGACY_ERROR.credentialExpired,
  LEGACY_ERROR.credentialConsumed,
  LEGACY_ERROR.credentialRevoked,
  LEGACY_ERROR.forbidden,
]);
// REQUEST_ID_PATTERN mirrors the public request id rule (KOSD-C-133).
const REQUEST_ID_PATTERN = /^[A-Za-z0-9_-]{1,64}$/;
const UNAVAILABLE_MESSAGES = {
  [LEGACY_ERROR.cutoverPending]: "旧快捷方式的清理尚未完成。",
  [LEGACY_ERROR.sourceUnavailable]: "无法读取快捷方式来源。",
  [LEGACY_ERROR.authorizationUnavailable]: "暂时无法核实授权，请稍后重试。",
  [LEGACY_ERROR.extensionWriteUnavailable]: "暂时无法完成移除，请稍后重试。",
};

let requestSequence = 0;

// legacyResultPath names the read-back route for one accepted request id.
export function legacyResultPath(requestId) {
  return `${LEGACY_REQUESTS_PATH}/${encodeURIComponent(requestId)}`;
}

// legacyRequestId mints one browser-originated request id for a new explicit
// confirmation. A retry of the same confirmation keeps it (KOSD-C-133).
export function legacyRequestId(now = Date.now(), random = Math.random) {
  requestSequence += 1;
  const stamp = Math.floor(Number(now) || 0).toString(36);
  const noise = Math.floor(random() * 0xffffffff).toString(36);
  return `legacy-${stamp}-${requestSequence.toString(36)}-${noise}`.slice(0, 64);
}

// isValidLegacyRequestId reports whether one request id fits the public rule.
export function isValidLegacyRequestId(requestId) {
  return typeof requestId === "string" && REQUEST_ID_PATTERN.test(requestId);
}

// legacySelectionsOf reads the ordered opaque tokens from one selection answer.
// The order is never re-sorted or padded, and no item is added by the browser.
export function legacySelectionsOf(answer) {
  const list = answer && Array.isArray(answer.selections) ? answer.selections : [];
  const tokens = [];
  for (const item of list) {
    if (item && typeof item.selectionToken === "string" && item.selectionToken !== "") {
      tokens.push(item.selectionToken);
    }
  }
  return tokens;
}

// newLegacyPanel starts one removal surface. `desktop` is the aggregate scope
// without an application context; `target` is one selected blocked instance.
export function newLegacyPanel({
  scope = "desktop",
  application = null,
  identity = null,
  rowUid = "",
  source = "",
  key = "",
  backLabel = "",
} = {}) {
  return {
    scope: scope === "target" ? "target" : "desktop",
    source,
    key,
    identity,
    application,
    rowUid: typeof rowUid === "string" ? rowUid : "",
    backLabel,
    phase: scope === "target" ? "loading" : "idle",
    selections: [],
    failure: null,
    message: "",
    expanded: false,
    choiceIndex: -1,
    busy: "",
    handle: "",
    requestId: "",
    result: null,
    notice: "",
    resume: "",
    ticket: {},
  };
}

// The control plane replaces hidden uninstall blockers with these merged
// reasons so a session never learns another account's object identity
// (DASH-C-84).
const MERGED_UNINSTALL_REASONS = [
  "仍有桌面快捷方式引用阻塞卸载",
  "仍有扩展对象引用阻塞卸载",
];

// uninstallMergedReasons extracts the merged reasons from one projection
// message. Visible blockers keep their own identity in plan.blocked.
export function uninstallMergedReasons(message) {
  const text = typeof message === "string" ? message : "";
  return MERGED_UNINSTALL_REASONS.filter((reason) => text.includes(reason));
}

// uninstallBlockedReason names the refusal text an uninstall preview carries
// when its uninstall cannot proceed: the merged warning when the authoritative
// blockers are not disclosable, the visible list when they are, or the refusal
// message.
export function uninstallBlockedReason(answer) {
  const plan = answer && answer.plan && typeof answer.plan === "object" ? answer.plan : {};
  const blocked = Array.isArray(plan.blocked) ? plan.blocked : [];
  const warnings = Array.isArray(plan.warnings) ? plan.warnings : [];
  const warning = warnings.find(
    (item) => item && item.code === "blocked" && typeof item.message === "string" && item.message !== "",
  );
  const merged = warning ? uninstallMergedReasons(warning.message) : [];
  if (merged.length > 0) return merged.join("；");
  if (blocked.length > 0) return "存在未完成项";
  if (warning) {
    // Older messages may prefix the visible list in English and join the
    // localized reason after "; ". Only the localized tail is user-facing.
    const parts = warning.message.split("; ");
    return parts[parts.length - 1];
  }
  if (answer && answer.refusal && typeof answer.refusal.message === "string") return answer.refusal.message;
  return "";
}

// uninstallHasLegacyBlocker reports whether an uninstall preview may be held
// by a desktop-entry reference. A conflictingChange refusal on an instance
// that is already uninstalling is not by itself a shortcut blocker.
export function uninstallHasLegacyBlocker(answer) {
  const plan = answer && answer.plan && typeof answer.plan === "object" ? answer.plan : {};
  if (Array.isArray(plan.blocked) && plan.blocked.length > 0) return true;
  const warnings = Array.isArray(plan.warnings) ? plan.warnings : [];
  if (warnings.some((item) => item && item.code === "blocked")) return true;
  return Boolean(answer && answer.refusal && answer.refusal.code === "uninstallBlocked");
}

// uninstallOutcomeBlocked reads one uninstall progress row. The session
// projection removes hidden blockers from status.uninstall.blocked and keeps
// only the merged reason in the UninstallBlocked condition (DASH-C-84).
export function uninstallOutcomeBlocked(value) {
  const uninstall = value && value.uninstall && typeof value.uninstall === "object" ? value.uninstall : null;
  if (!uninstall) return { blocked: false, reason: "" };
  const blocked = Array.isArray(uninstall.blocked) ? uninstall.blocked : [];
  let reason = "";
  const conditions = Array.isArray(value.conditions) ? value.conditions : [];
  for (const condition of conditions) {
    if (!condition || typeof condition !== "object") continue;
    const active = (condition.type === "UninstallBlocked" && condition.status === "True") ||
      (condition.type === "Reconciled" && condition.reason === "UninstallBlocked" && condition.status === "False");
    if (!active) continue;
    const message = typeof condition.message === "string" ? condition.message.trim() : "";
    const merged = uninstallMergedReasons(message);
    if (merged.length > 0) reason = merged.join("；");
    else if (!message.startsWith("the uninstall is blocked by ")) reason = message;
    if (reason !== "") break;
  }
  return {
    blocked: blocked.length > 0 || reason !== "" || Boolean(uninstall.stalled),
    reason,
  };
}

// legacyFailureKind classifies one refusal envelope by the recovery route the
// contract assigns it (KOSD-C-135, KOSD-C-138).
export function legacyFailureKind(failure) {
  if (!failure) return "failed";
  if (failure.status === 401) return "unauthenticated";
  const code = failure.code || "";
  if (code === LEGACY_ERROR.acceptanceUnknown) return "unknown";
  if (code === LEGACY_ERROR.targetChanged) return "target_changed";
  if (DENIED_CODES.has(code)) return "denied";
  if (UNAVAILABLE_CODES.has(code)) return "unavailable";
  return "failed";
}

// legacySubmitSideEffectsUnknown reports whether a failed submit may still have
// been accepted upstream. Only an explicit sideEffects "none" confirms no
// write; a network error or any other value keeps the original request id and
// handle for read-back or an identical retry (KOSD-C-134, KOSD-C-135).
export function legacySubmitSideEffectsUnknown(failure) {
  if (!failure || typeof failure.status !== "number") return true;
  return failure.sideEffects !== "none";
}

// legacyFailureMessage picks the user-disclosable text for one refusal.
export function legacyFailureMessage(failure, fallback = "") {
  if (failure && typeof failure.message === "string" && failure.message !== "") return failure.message;
  const code = failure && failure.code ? failure.code : "";
  if (UNAVAILABLE_MESSAGES[code]) return UNAVAILABLE_MESSAGES[code];
  return fallback;
}

// legacyUnavailableMessage is the fallback text for one pre-acceptance 503.
export function legacyUnavailableMessage(code, failure, fallback = "") {
  return legacyFailureMessage(failure, UNAVAILABLE_MESSAGES[code] || fallback);
}

// legacyTerminalFailed reads a confirmed `failed` result's own error.
export function legacyTerminalFailed(result) {
  const error = result && result.error && typeof result.error === "object" ? result.error : {};
  return {
    code: typeof error.code === "string" ? error.code : "",
    message: typeof error.message === "string" && error.message !== "" ? error.message : "移除失败。",
  };
}

function choiceLabel(index) {
  return `移除选项 ${index + 1}`;
}

function retryButton(scope, label = "重试") {
  return `<button type="button" data-legacy-retry="${escapeHtml(scope)}">${escapeHtml(label)}</button>`;
}

function targetHeader(surface) {
  const identity = surface.identity || {};
  const name = [identity.namespace, identity.name].filter(Boolean).join("/");
  return `<header class="legacy-header"><h3>本人快捷方式${name ? ` · ${escapeHtml(name)}` : ""}</h3></header>`;
}

function targetBack(surface) {
  const label = surface.backLabel || "返回";
  return `<p class="legacy-back"><button type="button" data-legacy-back="target">${escapeHtml(label)}</button></p>`;
}

// renderLegacyPanel renders one removal surface: the desktop's management
// area or the panel opened for one selected blocked instance.
export function renderLegacyPanel(surface) {
  if (!surface || surface.phase === "idle") return "";
  const scope = surface.scope === "target" ? "target" : "desktop";
  const phase = surface.phase || "loading";
  const body = legacyBody(surface, scope);
  if (body === "") return "";
  const header = scope === "target" ? targetHeader(surface) : "";
  const back = scope === "target" ? targetBack(surface) : "";
  return `<section class="legacy-removal" data-legacy-panel="${scope}" data-legacy-state="${escapeHtml(phase)}">
  ${header}${body}${back}
</section>`;
}

function legacyBody(surface, scope) {
  const succeeded = surface.notice === "succeeded"
    ? `<div class="notice done" data-legacy-notice="succeeded">已移除所选快捷方式${scope === "target" ? "。" : ""}</div>`
    : "";
  switch (surface.phase) {
    case "loading":
      return `<p class="notice" data-legacy-notice="loading">正在读取本人快捷方式…</p>`;
    case "unavailable": {
      const message = surface.message || "旧快捷方式的清理尚未完成。";
      return `${succeeded}<div class="notice warn" data-legacy-notice="unavailable"><b>快捷方式暂不可用</b>${escapeHtml(message)}${retryButton(scope)}</div>`;
    }
    case "failed":
      return `${succeeded}<div class="notice error" data-legacy-notice="failed"><b>无法完成</b>${escapeHtml(surface.message || "请求失败")}${retryButton(scope)}</div>`;
    case "denied":
      return `${succeeded}<div class="notice error" data-legacy-notice="denied">请求未获授权。${retryButton(scope, "重新读取")}</div>`;
    case "stale":
      return `${succeeded}<div class="notice error" data-legacy-notice="target_changed"><b>未能移除</b>选项已变更，请重新选择。${retryButton(scope, "重新读取")}</div>`;
    case "removed":
      return `${succeeded}<div class="notice error" data-legacy-notice="failed"><b>未能移除</b>${escapeHtml(surface.message || "移除失败。")}${retryButton(scope, "重新读取")}</div>`;
    case "unknown": {
      const resubmit = surface.resume === "submit"
        ? `<button type="button" data-legacy-resubmit="${escapeHtml(scope)}">重试原请求</button>`
        : "";
      return `${succeeded}<div class="notice error" data-legacy-notice="unknown"><b>无法确认移除结果</b>${escapeHtml(surface.message || "请重新读取本次请求的结果。")}<div class="legacy-actions"><button type="button" data-legacy-retry-result="${escapeHtml(scope)}">重新读取结果</button>${resubmit}</div></div>`;
    }
    default:
      return legacyReady(surface, scope, succeeded);
  }
}

function legacyReady(surface, scope, succeeded) {
  const selections = Array.isArray(surface.selections) ? surface.selections : [];
  if (scope === "desktop" && selections.length === 0) {
    // With no approved option left the management area disappears; the
    // success notice alone remains for this removal (DASH-C-84).
    return succeeded;
  }
  if (scope === "desktop" && !surface.expanded && surface.choiceIndex < 0) {
    return `${succeeded}
  <div class="legacy-head"><b>本人快捷方式</b><button type="button" class="legacy-toggle" data-legacy-toggle="desktop" aria-expanded="false">更多操作 ▾</button></div>
  <small>遗留快捷方式无法启动，可逐条移除。</small>`;
  }
  if (selections.length === 0) {
    return `<p class="empty" data-legacy-empty="true">没有可移除的旧快捷方式。</p>`;
  }
  const head = scope === "desktop"
    ? `<div class="legacy-head"><b>本人快捷方式</b><button type="button" class="legacy-toggle" data-legacy-toggle="desktop" aria-expanded="true">更多操作 ▴</button></div>`
    : `<small>遗留快捷方式无法启动</small>`;
  const confirming = surface.choiceIndex >= 0 && surface.choiceIndex < selections.length;
  if (confirming) {
    return `${succeeded}${head}${legacyConfirm(surface, scope)}`;
  }
  const choices = selections
    .map((_, index) => `<button type="button" class="legacy-choice" data-legacy-choice="${escapeHtml(scope)}" data-legacy-index="${index}">${choiceLabel(index)}</button>`)
    .join("");
  return `${succeeded}${head}
  <small>选择一项，再确认移除。编号仅用于本次选择。</small>
  <div class="legacy-choices" data-legacy-choices="${escapeHtml(scope)}">${choices}</div>`;
}

function legacyConfirm(surface, scope) {
  const index = surface.choiceIndex;
  if (surface.busy === "result" || (surface.result && surface.result.state === "accepted")) {
    return `<div class="notice" data-legacy-notice="accepted"><b>移除请求已受理</b>正在核对移除结果…</div>`;
  }
  if (surface.busy === "exchange" || surface.handle === "") {
    return `<div class="legacy-confirm" data-legacy-confirm-panel="${escapeHtml(scope)}">
    <h3>${choiceLabel(index)}？</h3>
    <p class="legacy-state" data-legacy-state="exchange">正在准备移除…</p>
    <div class="legacy-actions"><button type="button" data-legacy-cancel="${escapeHtml(scope)}">取消</button></div>
  </div>`;
  }
  const submitting = surface.busy === "submit";
  const confirmText = submitting ? "正在提交…" : "确认移除";
  return `<div class="legacy-confirm" data-legacy-confirm-panel="${escapeHtml(scope)}">
    <h3>${choiceLabel(index)}？</h3>
    <p>只移除所选快捷方式。程序和卷不受影响。</p>
    <div class="legacy-actions">
      <button type="button" data-legacy-cancel="${escapeHtml(scope)}"${submitting ? " disabled" : ""}>取消</button>
      <button type="button" class="legacy-primary" data-legacy-confirm="${escapeHtml(scope)}"${submitting ? " disabled" : ""}${submitting ? ' data-pending="true"' : ""}>${confirmText}</button>
    </div>
  </div>`;
}

// renderLegacyProbe renders the management entry a blocked uninstall shows
// after checking whether the session has its own approved legacy items for the
// selected instance (DASH-C-84, DASH-C-88).
export function renderLegacyProbe(probe, { scope = "preflight", row = "" } = {}) {
  if (!probe) return "";
  const rowAttribute = row ? ` data-legacy-row="${escapeHtml(row)}"` : "";
  if (probe.phase === "loading") {
    return `<p class="reason" data-legacy-probe="loading">正在核对本人可移除的快捷方式…</p>`;
  }
  if (probe.phase === "unavailable") {
    return `<div class="notice warn" data-legacy-probe="unavailable"><b>快捷方式暂不可用</b>${escapeHtml(probe.message || "旧快捷方式的清理尚未完成。")}<button type="button" data-legacy-probe-retry="${escapeHtml(scope)}"${rowAttribute}>重试</button></div>`;
  }
  if (probe.phase === "failed") {
    return `<div class="notice error" data-legacy-probe="failed"><b>快捷方式暂不可用</b>${escapeHtml(probe.message || "无法读取快捷方式来源。")}<button type="button" data-legacy-probe-retry="${escapeHtml(scope)}"${rowAttribute}>重试</button></div>`;
  }
  if (probe.phase === "ready" && Array.isArray(probe.selections) && probe.selections.length > 0) {
    return `<div class="legacy-manage" data-legacy-manage="${escapeHtml(scope)}"><p>遗留快捷方式及其引用仍在。系统未代为移除。</p><button type="button" data-legacy-open="${escapeHtml(scope)}"${rowAttribute}>管理本人的快捷方式</button></div>`;
  }
  return "";
}
