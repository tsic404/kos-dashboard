// The control-plane API the BFF proxies (KOSD-C-12). Every refusal keeps the
// envelope the control plane wrote, so the shell shows the same code, message
// and stage a direct call would answer.

const CSRF_COOKIE = "kos_bff_csrf";
const CSRF_HEADER = "X-CSRF-Token";
const SAFE_METHODS = ["GET", "HEAD"];

// Failure is one refused call, carrying the control-plane envelope.
export class Failure extends Error {
  constructor(status, envelope) {
    const error = envelope && envelope.error ? envelope.error : {};
    super(error.message || `请求失败（${status}）`);
    this.name = "Failure";
    this.status = status;
    this.code = error.code || "internal";
    this.stage = error.stage || "";
    this.retryable = Boolean(error.retryable);
    // The control plane names the user-action flag in snake_case
    // (KOSD-C-135); the older camelCase field stays readable for the shell's
    // own refusals.
    this.requiresUserAction = Boolean(error.requires_user_action ?? error.requiresUserAction);
    this.sideEffects = typeof error.sideEffects === "string" ? error.sideEffects : "";
  }
}

// cookieValue reads one cookie; the CSRF token is the only cookie a page
// script may see, the session itself stays HttpOnly (KOSD-F-9).
export function cookieValue(cookie, name) {
  for (const part of String(cookie || "").split(";")) {
    const separator = part.indexOf("=");
    if (separator < 0) continue;
    if (part.slice(0, separator).trim() === name) {
      return decodeURIComponent(part.slice(separator + 1).trim());
    }
  }
  return "";
}

// createApi binds the client to one fetch and one document. Both are injected
// so the shell can be exercised without a browser.
export function createApi({ fetch: doFetch, document }) {
  async function exchange(method, path, body, extraHeaders = {}) {
    const headers = { Accept: "application/json", ...(extraHeaders || {}) };
    const init = { method, headers, credentials: "same-origin" };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    if (!SAFE_METHODS.includes(method)) {
      // A state-changing request repeats the double-submit token; the BFF
      // refuses the write without it.
      const token = cookieValue(document.cookie, CSRF_COOKIE);
      if (token) headers[CSRF_HEADER] = token;
    }
    const response = await doFetch(path, init);
    const text = await response.text();
    let payload = null;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = null;
      }
    }
    return { status: response.status, body: payload };
  }

  async function request(method, path, body, extraHeaders = {}) {
    const answer = await exchange(method, path, body, extraHeaders);
    if (answer.status < 200 || answer.status >= 300) throw new Failure(answer.status, answer.body);
    return answer.body;
  }

  return {
    get: (path) => request("GET", path),
    write: (method, path, body, headers) => request(method, path, body, headers),
    // exchange preserves the HTTP status for callers that must tell a 200
    // terminal readback from any other 2xx answer (DASH-C-87).
    exchange,
    // raw issues one request without the JSON-only assumptions, so a caller
    // that reads a byte stream or sends its own credential can set exactly the
    // headers the protocol names. A console-session write still repeats the
    // double-submit token; a request with credentials:"omit" carries its own
    // Bearer credential instead (KOSD-C-90).
    raw: (method, path, { headers = {}, body, credentials = "same-origin", signal, keepalive = false } = {}) => {
      const finalHeaders = { ...(headers || {}) };
      if (!SAFE_METHODS.includes(method) && credentials !== "omit" && !finalHeaders[CSRF_HEADER]) {
        const token = document && typeof document.cookie === "string" ? cookieValue(document.cookie, CSRF_COOKIE) : "";
        if (token) finalHeaders[CSRF_HEADER] = token;
      }
      return doFetch(path, { method, headers: finalHeaders, body, credentials, signal, keepalive });
    },
    session: () => request("GET", "/api/v1/auth/session"),
    login: (username, password) => request("POST", "/api/v1/auth/login", { username, password }),
    changePassword: (currentPassword, newPassword) =>
      request("PUT", "/api/v1/auth/password", { currentPassword, newPassword }),
    logout: () => request("POST", "/api/v1/auth/logout"),
  };
}
