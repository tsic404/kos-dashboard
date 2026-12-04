// The window layer: the document surface the shell's re-renders never replace,
// so a mounted frame keeps its document (DASH-C-74). One node per desktop window
// carrying the state, geometry, z-order and focus the session answered; the
// frame lives in the node's body so a state change never reloads it.
//
// A page load restores no open set: this layer mounts only the windows this page
// opened and holds a frame for. The layer also owns what the browser alone
// decides: which windows the present layout hides and which the show-desktop
// command tucks away, plus dragging or resizing a normal window, whose result is
// committed to the window session (DASH-C-74, DASH-C-80).

import { escapeHtml } from "./html.js";
import { renderWindowChrome, renderWindowErrorBody } from "./windowbar.js";
import { windowsOf } from "./windows.js";

// MIN_WIDTH and MIN_HEIGHT bound a resize, so a pointer cannot collapse a
// window below its own chrome.
const MIN_WIDTH = 240;
const MIN_HEIGHT = 180;

// createWindowLayer binds the window nodes to one container, one frame host and
// the browser window the pointer events arrive on. onBounds commits one moved or
// resized rectangle to the window session; without it the geometry is presentational.
export function createWindowLayer({
  document: doc,
  container,
  host,
  window: hostWindow = null,
  onBounds = null,
}) {
  const records = new Map();
  let workspaces = [];
  let drag = null;

  if (hostWindow && typeof hostWindow.addEventListener === "function") {
    hostWindow.addEventListener("pointermove", moveDrag);
    hostWindow.addEventListener("pointerup", endDrag);
  }

  // mount renders one window the front opened and attaches its frame. An answer
  // that carries no frame (a focus on an existing window) keeps the node it
  // already shows.
  function mount(answer, app = null) {
    const window = answer && answer.window;
    if (!window || typeof window.id !== "string") return null;
    let record = records.get(window.id);
    if (!record) {
      record = create(window, app);
      records.set(window.id, record);
    }
    if (app) record.app = app;
    if (Array.isArray(answer.workspaces)) workspaces = answer.workspaces;
    if (answer.instance && window.state !== "error") {
      // A window that recovered from its error state has the error text in its
      // body; the fresh frame replaces it (DASH-C-74).
      if (record.state === "error") record.body.innerHTML = "";
      host.mount(
        {
          windowId: window.id,
          instance: answer.instance,
          frame: answer.frame,
          frameError: answer.frameError,
          sandbox: answer.sandbox,
          name: titleOf(record.app, window),
        },
        record.body,
      );
    }
    apply(record, window);
    return record;
  }

  // sync settles every mounted node against the session's answer: a window the
  // session no longer holds is gone, and every other window takes the state,
  // the geometry, the focus and the presentation it was given. It answers the
  // windows this page mounted, in the session's order.
  function sync(session, presentation = null) {
    const windows = windowsOf(session);
    if (Array.isArray(session && session.workspaces)) workspaces = session.workspaces;
    const byID = new Map(windows.map((window) => [window.id, window]));
    for (const windowId of [...records.keys()]) {
      const window = byID.get(windowId);
      if (!window) {
        destroy(windowId);
        continue;
      }
      apply(records.get(windowId), window, presentation);
    }
    return windows.filter((window) => records.has(window.id));
  }

  // destroy drops one window and its frame.
  function destroy(windowId) {
    const record = records.get(windowId);
    if (!record) return;
    host.unmount(windowId);
    if (typeof container.removeChild === "function") container.removeChild(record.node);
    records.delete(windowId);
  }

  // closeAll drops every window and frame, which is what a sign-out does.
  function closeAll() {
    for (const windowId of [...records.keys()]) destroy(windowId);
  }

  // holds reports whether this page mounted one window.
  function holds(windowId) {
    return records.has(windowId);
  }

  // ids lists the windows this page mounted.
  function ids() {
    return [...records.keys()];
  }

  return { mount, sync, destroy, closeAll, holds, ids };

  // create builds one window node: its chrome, the body the frame mounts in,
  // and the resize handle. Dragging the chrome moves the window; dragging the
  // handle resizes it (DASH-C-77).
  function create(window, app) {
    const node = doc.createElement("section");
    node.className = "window";
    node.setAttribute("data-window", window.id);
    const bar = doc.createElement("header");
    bar.className = "window-bar";
    const body = doc.createElement("div");
    body.className = "window-body";
    const handle = doc.createElement("span");
    handle.className = "window-resize";
    handle.setAttribute("data-resize", window.id);
    node.appendChild(bar);
    node.appendChild(body);
    node.appendChild(handle);
    container.appendChild(node);
    const record = { node, bar, body, handle, app, bounds: {} };
    if (typeof bar.addEventListener === "function") {
      bar.addEventListener("pointerdown", (event) => beginDrag(record, event, "move"));
    }
    if (typeof handle.addEventListener === "function") {
      handle.addEventListener("pointerdown", (event) => beginDrag(record, event, "resize"));
    }
    return record;
  }

  // apply writes one session window onto its node. A frame state never renders
  // the frame: an error window offers restart and close instead of a frame
  // (DASH-C-74), and a window that recovered from one mounts a fresh frame
  // before this runs.
  function apply(record, window, presentation = null) {
    const { node, bar, body } = record;
    const title = titleOf(record.app, window);
    record.state = window.state;
    record.window = window;
    record.bounds = { ...(window.bounds || {}) };
    node.setAttribute("data-app", window.application);
    node.setAttribute("data-state", window.state);
    node.setAttribute("data-focused", String(Boolean(window.isFocused)));
    node.setAttribute("data-workspace", window.workspace || "");
    node.setAttribute("data-instance", String(window.instance ?? ""));
    const hidden = Boolean(presentation && typeof presentation.get === "function" && presentation.get(window.id));
    node.setAttribute("data-hidden", String(hidden));
    draw(record, window.bounds || {});
    if (window.state === "error") {
      host.unmount(window.id);
      bar.innerHTML = `<span class="window-title">${escapeHtml(title)}</span>`;
      body.innerHTML = renderWindowErrorBody(window);
      return;
    }
    bar.innerHTML = renderWindowChrome(window, record.app, workspaces);
  }

  // beginDrag records where one pointer started and the rectangle it started
  // from. A pointer that is not the primary button is not a drag.
  function beginDrag(record, event, mode) {
    if (!onBounds || !record.window) return;
    if (typeof event.button === "number" && event.button !== 0) return;
    const bounds = record.bounds || {};
    drag = {
      record,
      mode,
      startX: Number(event.clientX) || 0,
      startY: Number(event.clientY) || 0,
      bounds: {
        x: Number(bounds.x) || 0,
        y: Number(bounds.y) || 0,
        width: Number(bounds.width) || 0,
        height: Number(bounds.height) || 0,
      },
    };
    if (typeof event.preventDefault === "function") event.preventDefault();
  }

  // moveDrag draws the candidate rectangle while the pointer moves; the front
  // is written once, on release.
  function moveDrag(event) {
    if (!drag) return;
    const dx = (Number(event.clientX) || 0) - drag.startX;
    const dy = (Number(event.clientY) || 0) - drag.startY;
    const from = drag.bounds;
    drag.next =
      drag.mode === "resize"
        ? {
            x: from.x,
            y: from.y,
            width: Math.max(from.width + dx, MIN_WIDTH),
            height: Math.max(from.height + dy, MIN_HEIGHT),
          }
        : { x: from.x + dx, y: from.y + dy, width: from.width, height: from.height };
    draw(drag.record, drag.next);
    if (typeof event.preventDefault === "function") event.preventDefault();
  }

  // endDrag commits the rectangle the pointer settled on.
  function endDrag() {
    if (!drag) return;
    const { record, next } = drag;
    drag = null;
    if (next && onBounds) onBounds(record.window.id, next);
  }

  // draw writes a rectangle onto one node as its CSS geometry.
  function draw(record, bounds) {
    record.node.style.setProperty("--window-x", `${Number(bounds.x) || 0}px`);
    record.node.style.setProperty("--window-y", `${Number(bounds.y) || 0}px`);
    record.node.style.setProperty("--window-width", `${Number(bounds.width) || 0}px`);
    record.node.style.setProperty("--window-height", `${Number(bounds.height) || 0}px`);
    record.node.style.setProperty("--window-z", String(Number(record.window && record.window.z) || 1));
  }
}

// titleOf names one window: the application's declared name, or its identity
// when the manifest is gone.
function titleOf(app, window) {
  if (app && typeof app.name === "string" && app.name !== "") return app.name;
  return window.application;
}
