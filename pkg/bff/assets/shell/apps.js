// The installed applications the control plane answers (DASH-C-30, KOSD-C-73).
// The dock and the launcher render this one list: an application whose manifest
// satisfies the required fields appears on both surfaces, and a contribution
// that produced no entry appears on neither.

// appsOf returns the application entries an answer carries.
export function appsOf(answer) {
  const items = answer && Array.isArray(answer.items) ? answer.items : [];
  return items.filter((entry) => entry && typeof entry.id === "string" && entry.id !== "");
}

// refusalsOf returns the contributions the answer refused, with their reasons.
// A refusal is observable without surfacing an entry.
export function refusalsOf(answer) {
  return answer && Array.isArray(answer.notReady) ? answer.notReady : [];
}

// findApp resolves one installed application.
export function findApp(apps, appId) {
  const list = Array.isArray(apps) ? apps : [];
  return list.find((entry) => entry.id === appId) || null;
}

// appOrigin reads the origin the application entry lives on. A manifest whose
// entry is not an absolute address names no origin.
export function appOrigin(app) {
  if (!app || typeof app.entry !== "string" || app.entry === "") return "";
  try {
    return new URL(app.entry).origin;
  } catch {
    return "";
  }
}

// iconURL resolves the icon the shell loads for one application. A manifest
// icon declared as an absolute address on the application origin is used as
// declared; a package-relative icon is loaded only from the signed /app-assets
// address the BFF minted for it, because the application origin serves no other
// path (KOSD-C-73, DASH-C-76). An icon from another origin is never loaded, and
// a signed address whose expiry has passed is not rendered when a list refresh
// fails or is still in flight.
export function iconURL(app, nowMs = Date.now()) {
  if (!app || typeof app.icon !== "string" || app.icon === "") return "";
  const origin = appOrigin(app);
  if (!origin) return "";
  if (app.icon.includes("://")) return resolveIcon(app.icon, origin);
  if (app.icon.startsWith("/")) return "";
  if (typeof app.iconAddress !== "string" || app.iconAddress === "") return "";
  const signed = resolveIcon(app.iconAddress, origin);
  if (!signed || !signed.startsWith(`${origin}/app-assets/`)) return "";
  const expires = signedExpiryMs(signed);
  if (expires !== null && expires <= nowMs) return "";
  return signed;
}

function signedExpiryMs(raw) {
  if (typeof raw !== "string" || raw === "") return null;
  try {
    const value = Number(new URL(raw).searchParams.get("kos-exp"));
    return Number.isFinite(value) && value > 0 ? value * 1000 : null;
  } catch {
    return null;
  }
}

function resolveIcon(raw, origin) {
  let resolved = null;
  try {
    resolved = new URL(raw, `${origin}/`);
  } catch {
    return "";
  }
  if (resolved.origin !== origin) return "";
  return resolved.href;
}

// Signed icon addresses carry their expiry in kos-exp. The shell renews the
// application list before that expiry so lazy images never first become visible
// with an address the asset entry already refuses. A skewed browser clock could
// make a fresh address look expired, so an expired read waits for a retry instead
// of polling in a loop.
const ICON_RENEW_LEAD_MS = 2 * 60 * 1000;
export const ICON_RENEW_RETRY_MS = 30 * 1000;
const ICON_RENEW_MAX_MS = 60 * 60 * 1000;

export function iconRenewalDelay(apps, nowMs = Date.now()) {
  let earliest = 0;
  for (const app of Array.isArray(apps) ? apps : []) {
    if (!app || typeof app.iconAddress !== "string" || app.iconAddress === "") continue;
    const expires = signedExpiryMs(app.iconAddress);
    if (expires === null) continue;
    if (earliest === 0 || expires < earliest) earliest = expires;
  }
  if (earliest === 0) return null;
  const remaining = earliest - nowMs;
  if (remaining <= 0) return ICON_RENEW_RETRY_MS;
  const lead = Math.min(ICON_RENEW_LEAD_MS, Math.floor(remaining / 4));
  return Math.max(100, Math.min(remaining - lead, ICON_RENEW_MAX_MS));
}

// windowCounts counts the live windows of every application. A window in its
// error state has no frame left, so it never marks an application as running
// (DASH-C-30, DASH-C-74).
const LIVE_STATES = new Set(["opening", "normal", "minimized", "maximized", "fullscreen", "snapped"]);

export function windowCounts(windows) {
  const counts = new Map();
  for (const window of Array.isArray(windows) ? windows : []) {
    if (!window || typeof window.application !== "string") continue;
    if (!LIVE_STATES.has(window.state)) continue;
    counts.set(window.application, (counts.get(window.application) || 0) + 1);
  }
  return counts;
}
