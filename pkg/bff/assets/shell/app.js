// The shell: it signs in, renders the pages the registry lists, and keeps the
// desktop surfaces current — the dock, the launcher and the application windows
// (DASH-C-22, DASH-C-30). Visibility is never decided here: the registry answer
// already carries only the pages this session may see (KOSD-C-59), and the
// application list already omits an undeclared or invalid `App` (KOSD-C-73).

import { Failure } from "./api.js";
import { appsOf, findApp, refusalsOf } from "./apps.js";
import {
  dockLayoutOf,
  encodeWindowLayout,
  launcherLayoutOf,
  readDock,
  readLauncher,
  readWindowLayout,
  saveDock,
  saveLauncher,
  saveWindowLayout,
  withAutoHide,
  withDockPosition,
  withPinned,
  withSort,
} from "./preferences.js";
import { RECENT_STORE, readRecent, recordRecent } from "./recent.js";
import { installEntryOf, renderBoot, renderLogin, renderPasswordChange, renderShell } from "./render.js";
import {
  buildInstallManifest,
  catalogueStatus,
  configStructure,
  defaultInstallDraft,
  findCatalogueEntry,
  normalizeInstallDraft,
  validateInstallDraft,
} from "./install.js";
import { subscribeStream } from "./stream.js";
import { DESKTOP_PAGE_ID, findPage, firstPage, sourceOf } from "./registry.js";
import { TERMINAL_PAGE_ID, createTerminal } from "./terminal.js";
import { createWindowSession, emptySession, windowById, windowsOf as windowSet } from "./windows.js";
import { createWindowLayer } from "./windowlayer.js";
import { createAppHost } from "./apphost.js";
import {
  LEGACY_ERROR,
  LEGACY_EXCHANGE_PATH,
  LEGACY_REQUESTS_PATH,
  LEGACY_SELECTIONS_PATH,
  legacyFailureKind,
  legacyFailureMessage,
  legacyRequestId,
  legacyResultPath,
  legacySelectionsOf,
  legacySubmitSideEffectsUnknown,
  legacyTerminalFailed,
  legacyUnavailableMessage,
  newLegacyPanel,
  uninstallHasLegacyBlocker,
  uninstallOutcomeBlocked,
} from "./legacyremoval.js";

// NOTIFICATIONS_ITEM is the desktop item the event stream refreshes.
const NOTIFICATIONS_ITEM = "notifications";
const REGISTRY_PATH = "/api/v1/pages";
const APPS_PATH = "/api/v1/apps";
// WATCH_MS is how often the shell re-reads the window session. The front expires
// a window whose application stopped proving it runs, and that time out is
// visible only in an answer (DASH-C-74).
const WATCH_MS = 10000;

// NARROW_WIDTH is where the browser can no longer show two windows with their
// titles and main actions side by side (DASH-C-80).
const NARROW_WIDTH = 960;

// createApp wires the shell to one root element. Every dependency is injected
// so the behaviour can be exercised without a browser; the window layer is
// absent when there is no document to mount frames into.
export function createApp({
  api,
  root,
  storage,
  EventSource,
  document: doc = null,
  container = null,
  window: hostWindow = null,
  location = null,
  // preflightPollMs bounds how long an accepted preflight waits for the next
  // browser event before it reads its result again.
  preflightPollMs = 2000,
  // legacyPollMs bounds how long an accepted anonymous removal waits before it
  // reads the original request id again (KOSD-C-134).
  legacyPollMs = 2000,
  // installPollMs bounds how long an accepted install waits for the next
  // browser event before it reads its application progress again.
  installPollMs = 2000,
  // liveness overrides the frame host's wait for the handshake and for the
  // application's next `alive`; the defaults are the contract's own (DASH-C-74).
  liveness = {},
  // terminalClock bounds the built-in terminal's watchdogs and renewals in
  // tests without waiting for the design's timeouts.
  terminalClock = null,
}) {
  const windows = createWindowSession({ api });
  // The built-in terminal control owns the terminal page's target selection,
  // session lifecycle and stream; the shell only renders and routes to it.
  const terminal = createTerminal({
    api,
    clock: terminalClock,
    onChange: () => render(),
    onOutput: (session) => updateTerminalOutput(session),
  });
  const layer = container && doc
    ? createWindowLayer({
        document: doc,
        container,
        host: createAppHost({
          api,
          document: doc,
          window: hostWindow,
          consoleOrigin: originOf(location),
          loadTimeout: liveness.loadTimeout,
          aliveTimeout: liveness.aliveTimeout,
          // The application proves it runs with `alive`; a frame that stops
          // reporting is a window that stopped (DASH-C-74).
          onAlive: (windowId) => {
            void reportAlive(windowId);
          },
          onUnsaved: (windowId, unsaved) => {
            void reportUnsaved(windowId, unsaved);
          },
          onFailure: (windowId, reason) => {
            void crashWindow(windowId, reason);
          },
        }),
        window: hostWindow,
        onBounds: (windowId, bounds) => {
          void applyBounds(windowId, bounds);
        },
      })
    : null;
  const state = {
    session: null,
    registry: { items: [] },
    requested: "",
    pageId: "",
    page: null,
    error: null,
    apps: [],
    refusals: [],
    dock: null,
    launcher: null,
    windows: [],
    windowSession: emptySession(),
    windowLayout: null,
    recent: [],
    launcherOpen: false,
    launcherQuery: "",
    dockMenu: null,
    surfaceError: null,
    pending: null,
    answer: null,
    // changes is the one instance history the page is showing, keyed by the row
    // that asked for it (APPSTORE-C-84).
    changes: null,
    // preflight is the one row preflight the page is showing: the plan it read,
    // the row it belongs to, and the acceptance the confirm control produced
    // (APPSTORE-C-84, KOSD-C-120, KOSD-C-122).
    preflight: null,
    // legacy is the desktop's own anonymous-removal management area: the
    // approved selections without an application context (DASH-C-84,
    // DASH-C-86). targetLegacy is the panel opened for one selected blocked
    // instance; blockedLegacy holds the per-row probe results and
    // uninstallNotice the post-removal confirmation (DASH-C-88).
    legacy: null,
    targetLegacy: null,
    blockedLegacy: {},
    uninstallNotice: {},
    // install is the one catalogue install wizard the app-center page is
    // showing: the draft, the plan and the readback of its accepted application
    // (APPSTORE-C-82, APPSTORE-C-83).
    install: null,
    // passwordPending disables the first-login password form while its write
    // is in flight.
    passwordPending: false,
    // The tray's panel, its last read of the notification centre and the
    // appearance the browser shows (DASH-C-79, DASH-C-81).
    trayOpen: false,
    trayCenter: null,
    trayError: null,
    trayLoading: false,
    theme: "light",
    // isNarrow is the browser's own layout decision: when two windows cannot
    // show side by side, only the front window is presented (DASH-C-80).
    isNarrow: isNarrowViewport(),
    desktopShown: false,
    terminal: terminal.state,
  };
  // desktopHidden names the windows the show-desktop command tucked away, so
  // the second command restores exactly those and never a window that was
  // already minimized on its own (DASH-C-77).
  let desktopHidden = new Set();
  // overlayTriggerSelector names the control that opened the launcher or the
  // tray. The re-render replaces the nodes, so closing re-resolves the entry
  // from the current document instead of focusing the detached node
  // (DASH-C-78, DASH-C-79).
  let overlayTriggerSelector = "";
  // The browser's own width decides the presentation; a resize never writes a
  // preference (DASH-C-80, DASH-C-27).
  if (hostWindow && typeof hostWindow.addEventListener === "function") {
    hostWindow.addEventListener("pagehide", () => terminal.unload());
    hostWindow.addEventListener("beforeunload", () => terminal.unload());
    hostWindow.addEventListener("resize", () => {
      const narrow = isNarrowViewport();
      if (narrow === state.isNarrow) return;
      state.isNarrow = narrow;
      if (!state.session) return;
      syncWindows();
      render();
    });
  }
  let closeStream = null;
  let isReadingSurfaces = false;
  let watch = null;
  // persistedLayout is the layout the account last kept, so a session change
  // that leaves the layout alone writes nothing.
  let persistedLayout = null;
  // layoutFailure is the layout write refusal the page now shows, so a later
  // successful write clears that one and not another surface's failure.
  let layoutFailure = null;
  // layoutWrite is the promise of the running layout write, pendingLayout the
  // newest snapshot waiting behind it, and isWritingLayout its guard: overlapping
  // session changes must not race, or an older snapshot could land after a newer
  // one (DASH-C-27).
  let layoutWrite = null;
  let pendingLayout = null;
  let isWritingLayout = false;
  let preflightPoll = null;
  let legacyPoll = null;
  let installPoll = null;
  // sessionEpoch changes whenever the session ends, so a write started for one
  // session cannot settle the next session's layout state.
  let sessionEpoch = 0;
  // stoppedWindows names the windows whose frame this page saw stop but whose
  // crash report the front did not take. Their frame is gone either way, so the
  // page keeps showing the error and the way back until the front records it, the
  // window is restarted, or it is closed (DASH-C-74).
  const stoppedWindows = new Map();

  // updateTerminalOutput writes streamed terminal bytes into the rendered
  // output node in place: an output frame must not replace the shell DOM, so
  // the input draft, focus and caret survive while bytes keep arriving
  // (DASH-C-87).
  function updateTerminalOutput(session) {
    if (!state.terminal || !state.terminal.active || state.terminal.kind !== "terminal") return;
    if (!state.terminal.session || state.terminal.session.id !== session.id) return;
    if (!root || typeof root.querySelector !== "function") return;
    const output = root.querySelector("[data-terminal-output]");
    if (!output) return;
    output.textContent = typeof session.output === "string" ? session.output : "";
    if (typeof output.scrollTop === "number" && typeof output.scrollHeight === "number") {
      output.scrollTop = output.scrollHeight;
    }
  }

  function terminalDraftOf(focused) {
    if (!focused || typeof focused.getAttribute !== "function") return null;
    if (focused.getAttribute("data-terminal-input") === null) return null;
    return {
      value: typeof focused.value === "string" ? focused.value : "",
      start: typeof focused.selectionStart === "number" ? focused.selectionStart : null,
      end: typeof focused.selectionEnd === "number" ? focused.selectionEnd : null,
    };
  }

  function restoreTerminalDraft(draft) {
    if (!draft || !root || typeof root.querySelector !== "function") return;
    const input = root.querySelector("[data-terminal-input]");
    if (!input) return;
    input.value = draft.value;
    if (typeof input.focus === "function") input.focus();
    if (draft.start !== null && typeof input.setSelectionRange === "function") {
      try {
        input.setSelectionRange(draft.start, draft.end === null ? draft.start : draft.end);
      } catch {
        // The element does not support a selection range.
      }
    }
  }

  function render() {
    // A render replaces the document, including the entry a closed panel just
    // returned the focus to. Keep that entry focused across the replacement so
    // a late read cannot drop the focus to BODY (DASH-C-78).
    const focused = doc && doc.activeElement;
    const terminalDraft = terminalDraftOf(focused);
    const focusSelector = !state.launcherOpen && !state.trayOpen && !state.dockMenu
      ? triggerSelector(focused)
      : "";
    applyAppearance();
    if (!state.session) {
      root.innerHTML = renderLogin({ error: state.error });
      return;
    }
    if (state.session.mustChangePassword) {
      root.innerHTML = renderPasswordChange({
        username: state.session.username || "",
        error: state.error,
        pending: state.passwordPending,
      });
      return;
    }
    state.recent = readRecent(storage, recentStore());
    root.innerHTML = renderShell(state);
    if (terminalDraft) restoreTerminalDraft(terminalDraft);
    if (state.focusSelector && typeof root.querySelector === "function") {
      const wanted = root.querySelector(state.focusSelector);
      state.focusSelector = "";
      if (wanted && typeof wanted.focus === "function") wanted.focus();
    } else if (focusSelector) {
      const entry = root.querySelector(focusSelector);
      if (entry && typeof entry.focus === "function") entry.focus();
    }
  }

  // applyAppearance puts the chosen appearance on the document, so the window
  // layer outside the shell's root follows the same scheme (DASH-C-81).
  function applyAppearance() {
    const target = doc && doc.documentElement;
    if (target && typeof target.setAttribute === "function") target.setAttribute("data-theme", state.theme);
  }

  // recentStore is the browser storage key the desktop page declares for its
  // local recent item; the shell never invents another key (KOSD-C-53).
  function recentStore() {
    const items = state.page && state.page.id === DESKTOP_PAGE_ID ? state.page.items : [];
    const item = (items || []).find((entry) => entry.id === "recent");
    return item && item.store ? item.store : RECENT_STORE;
  }
  // start resolves the session, then the surfaces and the page registry.
  // requested names the page the address asked for; a page the registry does
  // not list falls back to the default route.
  async function start(requested = "") {
    root.innerHTML = renderBoot();
    state.requested = requested;
    try {
      state.session = await api.session();
    } catch (failure) {
      state.session = null;
      state.error = failure.status === 401 ? null : failure;
      render();
      return;
    }
    state.error = null;
    if (state.session.mustChangePassword) {
      render();
      return;
    }
    await loadSurfaces();
    if (!state.session) {
      render();
      return;
    }
    await openRegistry(state.requested);
    await openDeepLink();
  }

  // openRegistry reads the pages this session may see and opens one of them.
  // A page the registry omits has no entry and no route: that is how a
  // disabled component disappears (DASH-C-22).
  async function openRegistry(requested = "") {
    if (!state.session) {
      render();
      return;
    }
    try {
      state.registry = await api.get(REGISTRY_PATH);
    } catch (failure) {
      state.error = failure;
      if (failure.status === 401) forgetSession();
      render();
      return;
    }
    state.error = null;
    openStream();
    const page = (requested && findPage(state.registry, requested)) || firstPage(state.registry);
    if (!page) {
      state.pageId = "";
      state.page = null;
      render();
      return;
    }
    await navigate(page.id);
  }

  // openDeepLink opens or focuses the window that shows the address the browser
  // loaded. A path no installed application declares resolves to nothing, so no
  // window appears (DASH-C-30, DASH-C-74).
  async function openDeepLink() {
    const path = deepLinkPathOf(location);
    if (path === "" || !layer) return;
    let answer = null;
    try {
      answer = await mountAnswer(await windows.openDeepLink(path), null, () => windows.openDeepLink(path));
    } catch (failure) {
      if (failure.status === 401) forgetSession();
      else if (failure.status !== 404) state.surfaceError = failure;
      render();
      return;
    }
    if (!answer) return;
    state.surfaceError = null;
    render();
  }

  // navigate renders one listed page.
  async function navigate(pageId) {
    if (!state.session) return;
    if (state.pageId === TERMINAL_PAGE_ID && pageId !== TERMINAL_PAGE_ID) terminal.leave();
    state.pageId = pageId;
    state.error = null;
    state.page = null;
    state.answer = null;
    state.changes = null;
    state.preflight = null;
    detachLegacySurfaces();
    state.legacy = null;
    state.targetLegacy = null;
    state.blockedLegacy = {};
    state.uninstallNotice = {};
    clearPreflightPoll();
    clearLegacyPoll();
    state.install = null;
    clearInstallPoll();
    if (!findPage(state.registry, pageId)) {
      state.error = pageNotFound();
      terminal.adopt(null, state.session.role || "");
      render();
      return;
    }
    render();
    try {
      state.page = await readPage(pageId);
    } catch (failure) {
      state.page = null;
      state.error = failure;
      if (failure.status === 401) forgetSession();
    }
    if (state.session) terminal.adopt(state.page, state.session.role || "");
    render();
    if (pageId === DESKTOP_PAGE_ID) void loadDesktopLegacy();
    else if (state.page) syncBlockedOutcomeProbes(state.page);
  }

  // readPage reads one page projection. The control plane serves it already
  // trimmed to the session role and refuses a page the role may not see with
  // the same answer an absent page gives (DASH-C-22, KOSD-C-59).
  async function readPage(pageId) {
    const page = await api.get(sourceOf(pageId));
    return withLocalSources(page);
  }

  // pageNotFound is the one answer for a page that is absent or withdrawn with
  // its component.
  function pageNotFound() {
    return new Failure(404, {
      error: { code: "page_not_found", message: "页面不存在或所属组件已停用", stage: "read" },
    });
  }

  // forgetSession drops everything the ended session owned — the stream, the
  // windows the browser mounted and the surfaces read for it — so the shell
  // returns to the sign-in form clean.
  function forgetSession() {
    if (closeStream) {
      closeStream();
      closeStream = null;
    }
    stopWatch();
    if (layer) layer.closeAll();
    stoppedWindows.clear();
    // The next session's layout is the account's, not the one this page read;
    // a write the ended session started must not speak for the next one.
    sessionEpoch += 1;
    pendingLayout = null;
    persistedLayout = null;
    layoutFailure = null;
    state.session = null;
    state.registry = { items: [] };
    state.pageId = "";
    state.page = null;
    state.apps = [];
    state.refusals = [];
    state.dock = null;
    state.launcher = null;
    state.windows = [];
    state.windowSession = emptySession();
    state.windowLayout = null;
    state.launcherOpen = false;
    state.launcherQuery = "";
    state.dockMenu = null;
    state.surfaceError = null;
    state.pending = null;
    state.answer = null;
    state.changes = null;
    state.preflight = null;
    detachLegacySurfaces();
    state.legacy = null;
    state.targetLegacy = null;
    state.blockedLegacy = {};
    state.uninstallNotice = {};
    state.focusSelector = "";
    state.install = null;
    state.passwordPending = false;
    clearInstallPoll();
    clearPreflightPoll();
    clearLegacyPoll();
    state.trayOpen = false;
    state.trayCenter = null;
    state.trayError = null;
    state.trayLoading = false;
    state.desktopShown = false;
    desktopHidden = new Set();
    overlayTriggerSelector = "";
    terminal.reset();
  }

  // loadSurfaces reads the installed applications, both layouts and the
  // browser session's window set. A surface that fails keeps what the shell
  // already shows and reports the refusal without replacing the current page.
  async function loadSurfaces() {
    if (isReadingSurfaces) return;
    isReadingSurfaces = true;
    try {
      const [appsRead, dockRead, launcherRead, layoutRead, windowsRead] = await Promise.allSettled([
        api.get(APPS_PATH),
        readDock(api),
        readLauncher(api),
        readWindowLayout(api, { viewport: viewport() }),
        windows.load(),
      ]);
      state.surfaceError = null;
      if (appsRead.status === "fulfilled") {
        state.apps = appsOf(appsRead.value);
        state.refusals = refusalsOf(appsRead.value);
      } else {
        absorbSurfaceFailure(appsRead.reason);
      }
      if (dockRead.status === "fulfilled") state.dock = dockRead.value;
      else absorbSurfaceFailure(dockRead.reason);
      if (launcherRead.status === "fulfilled") state.launcher = launcherRead.value;
      else absorbSurfaceFailure(launcherRead.reason);
      if (layoutRead.status === "fulfilled") {
        adoptWindowLayout(layoutRead.value);
      } else {
        state.windowLayout = null;
        absorbSurfaceFailure(layoutRead.reason);
      }
      if (windowsRead.status === "fulfilled") {
        // The window set is browser session state (DASH-C-74): the front's
        // answer settles the nodes this page mounted and never opens one by
        // itself, so a page load restores no open set.
        syncWindows();
      } else {
        absorbSurfaceFailure(windowsRead.reason);
      }
    } finally {
      isReadingSurfaces = false;
    }
  }

  // adoptWindowLayout takes the front's adapted read: the layout this browser
  // sees, already clamped and with a removed display fallen back. An
  // unsupported stored version answers the default layout with its reason, and
  // nothing is written back (DASH-C-27).
  function adoptWindowLayout(view) {
    state.windowLayout = view || null;
    if (!view || view.isSupported === false) {
      state.surfaceError = state.surfaceError || layoutUnsupported(view && view.reason);
    }
  }

  // layoutUnsupported names why the stored layout could not be honoured.
  function layoutUnsupported(reason) {
    return new Failure(409, {
      error: {
        code: "layout_unsupported",
        message: reason || "存储的布局版本不受当前桌面支持，已使用默认布局",
        stage: "read",
      },
    });
  }

  // persistLayout stores the session's layout projection as the account's
  // layout preference (DASH-C-27). The value is the front's projection, never
  // the adapted read, so a clamped answer is not written back; a projection
  // equal to the last stored one writes nothing. Writes run one at a time: a
  // snapshot taken while a write is in flight supersedes the waiting one, so the
  // last session state is always the last value stored. A refusal is presented
  // with the control plane's own reason.
  function persistLayout() {
    const layout = windows.current().layout;
    if (!layout || !Number.isInteger(layout.schemaVersion)) return Promise.resolve();
    pendingLayout = { layout, encoded: encodeWindowLayout(layout) };
    if (!isWritingLayout) {
      isWritingLayout = true;
      layoutWrite = drainLayoutWrites();
    }
    return layoutWrite;
  }

  // drainLayoutWrites writes queued snapshots one at a time until none is left;
  // a newer snapshot replaces a waiting one, never a running write.
  async function drainLayoutWrites() {
    try {
      while (pendingLayout) {
        const next = pendingLayout;
        pendingLayout = null;
        if (next.encoded === persistedLayout) continue;
        const epoch = sessionEpoch;
        try {
          await saveWindowLayout(api, next.layout);
          if (epoch !== sessionEpoch) continue;
          persistedLayout = next.encoded;
          // Only the layout's own refusal is cleared here: a surface error the
          // page already shows belongs to another read or write.
          if (state.surfaceError === layoutFailure) {
            state.surfaceError = null;
            layoutFailure = null;
          }
        } catch (failure) {
          if (epoch !== sessionEpoch) continue;
          if (failure && failure.status === 401) {
            forgetSession();
            continue;
          }
          layoutFailure = failure;
          state.surfaceError = failure;
        }
      }
    } finally {
      isWritingLayout = false;
      layoutWrite = null;
    }
  }

  // syncWindows adopts the last window-session answer and settles the mounted
  // nodes against it. A window the front no longer holds is gone, and every
  // other takes the state, geometry and focus the front answered. A window this
  // page saw stop is shown in its error state even while the front still lists it
  // as running (DASH-C-74). The presentation is the browser's own: the narrow
  // layout presents one front window and show-desktop hides the windows it
  // tucked away, without either fact entering the session or the preference
  // (DASH-C-80, DASH-C-27).
  function syncWindows() {
    state.windowSession = withStoppedWindows(windows.current());
    const live = windowSet(state.windowSession);
    const presentation = new Map();
    for (const window of live) {
      let hidden = false;
      if (state.desktopShown && desktopHidden.has(window.id)) hidden = true;
      else if (state.isNarrow && window.state !== "minimized" && !window.isFocused) hidden = true;
      if (hidden) presentation.set(window.id, true);
    }
    state.windows = layer ? layer.sync(state.windowSession, presentation) : live;
    return state.windows;
  }

  // withStoppedWindows lists the windows this page stopped but the front did not
  // record in their error state, so neither the node nor the taskbar presents them
  // as running. An answer that already has the state is the front's and wins.
  function withStoppedWindows(session) {
    if (stoppedWindows.size === 0 || !session) return session;
    const stopped = (window) => {
      if (!window || !stoppedWindows.has(window.id)) return window;
      if (window.state === "error" || window.state === "closing") return window;
      return { ...window, state: "error", errorReason: stoppedWindows.get(window.id) };
    };
    return {
      ...session,
      windows: (Array.isArray(session.windows) ? session.windows : []).map(stopped),
      taskbar: (Array.isArray(session.taskbar) ? session.taskbar : []).map(stopped),
    };
  }

  // syncAddress puts the focused window's deep link into the browser address, so
  // opening, focusing and closing keep the address and the open set together
  // (DASH-C-74).
  function syncAddress() {
    const history = hostWindow && hostWindow.history ? hostWindow.history : null;
    return windows.syncAddress(location, history);
  }

  // startWatch re-reads the window session while a window is mounted, so a
  // timeout the front settled shows up without a user action. Only a change of
  // state redraws; the address still follows the focus (DASH-C-74).
  function startWatch() {
    if (watch || typeof setInterval !== "function") return;
    watch = setInterval(async () => {
      if (!state.session || !state.windows.length) return;
      const before = statesOf(state.windows);
      try {
        await windows.load();
      } catch (failure) {
        if (failure && failure.status === 401) forgetSession();
        return;
      }
      syncWindows();
      syncAddress();
      if (statesOf(state.windows) !== before) render();
    }, WATCH_MS);
    if (watch && typeof watch.unref === "function") watch.unref();
  }

  // statesOf names the mounted windows and their states, so the watch can tell
  // whether the front changed one of them.
  function statesOf(list) {
    return list.map((window) => `${window.id}:${window.state}`).join(",");
  }

  function stopWatch() {
    if (!watch) return;
    clearInterval(watch);
    watch = null;
  }

  // reportAlive forwards the application's own liveness proof to the window
  // session: the heartbeat says the frame runs, not the page (DASH-C-74). The
  // front expires a window that stops reporting, and its answer then carries the
  // window in its error state.
  async function reportAlive(windowId) {
    if (!layer || !windowId) return;
    const before = statesOf(state.windows);
    try {
      await windows.heartbeat(windowId);
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      return;
    }
    syncWindows();
    if (statesOf(state.windows) !== before) render();
  }

  // reportUnsaved records the unsaved changes the application announced, which
  // lets one close be vetoed (DASH-C-74).
  async function reportUnsaved(windowId, unsaved) {
    if (!layer || !windowId) return;
    try {
      await windows.markUnsaved(windowId, unsaved);
      syncWindows();
      state.surfaceError = null;
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
    }
    render();
  }

  // absorbSurfaceFailure records why one surface could not be read. An ended
  // session returns to the sign-in form instead of showing stale entries.
  function absorbSurfaceFailure(failure) {
    if (failure && failure.status === 401) {
      forgetSession();
      return;
    }
    state.surfaceError = state.surfaceError || failure;
  }

  // refreshSurfaces re-reads the surfaces and the page the shell shows after
  // the event stream reports a change: an uninstalled application leaves the
  // dock and the launcher and its open window enters the error state
  // (DASH-C-30), and a page action's progress is read from the object state and
  // conditions its page read answers (KOSD-C-12).
  async function refreshSurfaces() {
    if (!state.session) return;
    await loadSurfaces();
    if (!state.session) {
      render();
      return;
    }
    if (!state.pageId) {
      render();
      return;
    }
    await refresh(state.pageId);
  }

  // withLocalSources fills every local item from browser storage; a local item
  // is never read from the control plane (KOSD-C-53).
  function withLocalSources(page) {
    const items = (page.items || []).map((item) => {
      if (item.source !== "local") return item;
      return { ...item, value: readRecent(storage, item.store) };
    });
    return { ...page, items };
  }

  // login trades a login name and password for the session the BFF seals into
  // its cookie (KOSD-C-63).
  async function login(username, password) {
    state.error = null;
    try {
      state.session = await api.login(username, password);
    } catch (failure) {
      state.error = failure;
      render();
      return;
    }
    if (state.session.mustChangePassword) {
      state.error = null;
      render();
      return;
    }
    await loadSurfaces();
    await openRegistry(state.requested);
  }

  // changePassword replaces the first-login one-time password before any
  // surface or stream is opened (KOSD-C-63). The session stays in the
  // browser, so only the change's success decides whether the desktop opens.
  async function changePassword(currentPassword, newPassword, confirmPassword) {
    if (!state.session || state.passwordPending) return;
    const current = String(currentPassword ?? "");
    const next = String(newPassword ?? "");
    const confirm = String(confirmPassword ?? "");
    if (current === "") {
      state.error = inputFailure("请输入当前口令");
      render();
      return;
    }
    if (next === "") {
      state.error = inputFailure("请输入新口令");
      render();
      return;
    }
    if (next !== confirm) {
      state.error = inputFailure("两次输入的新口令不一致");
      render();
      return;
    }
    state.error = null;
    state.passwordPending = true;
    render();
    try {
      await api.changePassword(current, next);
    } catch (failure) {
      state.passwordPending = false;
      if (failure && failure.status === 401) {
        forgetSession();
        state.error = null;
      } else {
        state.error = failure;
      }
      render();
      return;
    }
    // The control plane clears the flag on success. Re-read the session and
    // only open the desktop once the answer proves the flag cleared; a failed
    // re-read keeps the gate so an unconfirmed session never fails open.
    let session = null;
    try {
      session = await api.session();
    } catch (failure) {
      state.passwordPending = false;
      if (failure && failure.status === 401) {
        forgetSession();
        state.error = null;
        render();
        return;
      }
      if (failure && failure.code === "password_change_required") {
        state.error = inputFailure("口令修改尚未生效，请重试");
      } else {
        state.error = failure && failure.message ? failure : inputFailure("无法确认会话状态，请重试");
      }
      render();
      return;
    }
    if (!session || session.mustChangePassword !== false) {
      state.passwordPending = false;
      state.error = inputFailure("口令修改尚未生效，请重试");
      render();
      return;
    }
    state.session = session;
    state.passwordPending = false;
    state.error = null;
    await loadSurfaces();
    if (!state.session) {
      render();
      return;
    }
    await openRegistry(state.requested);
    await openDeepLink();
  }

  // logout revokes the session and returns to the sign-in form.
  async function logout() {
    try {
      await api.logout();
    } catch (failure) {
      state.error = failure;
      render();
      return;
    }
    forgetSession();
    state.error = null;
    render();
  }

  // launch opens one application from the launcher or the dock. The front
  // answers the window its manifest mode allows — a single-mode reopen focuses
  // the live window instead of adding one — and the layer mounts its frame
  // (DASH-C-74, KOSD-C-75); the recent list records the open locally
  // (KOSD-C-53).
  async function launch(appId) {
    const app = findApp(state.apps, appId);
    if (!app) {
      state.surfaceError = new Failure(404, {
        error: { code: "app_unavailable", message: "应用未安装或声明无效", stage: "authorize" },
      });
      state.launcherOpen = false;
      render();
      return;
    }
    state.launcherOpen = false;
    state.dockMenu = null;
    if (!layer) {
      render();
      return;
    }
    try {
      // The surfaces were read; a write this page issues is the only failure
      // the render that follows may present.
      state.surfaceError = null;
      await mountApp(app);
      recordRecent(storage, { id: app.id, name: app.name, openedAt: new Date().toISOString() }, recentStore());
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // mountApp asks the front to open one application's window and mounts the
  // frame its answer carries.
  function mountApp(app) {
    const workspace = state.windowSession.currentWorkspace;
    return mountAnswer(windows.open(app.id, { workspace }), app, () => windows.open(app.id, { workspace }));
  }

  // mountAnswer mounts the window one open answer carries and adopts the session
  // it answered. An instance this page holds no record of whose token was
  // already delivered can never handshake again, so it is closed and a fresh one
  // registered for the same window (KOSD-C-75).
  async function mountAnswer(pending, app, reopen) {
    let answer = await pending;
    if (answer && answer.isNew === false && answer.instance && answer.instance.hasToken && answer.window && !layer.holds(answer.window.id)) {
      await api.write("DELETE", `/api/v1/windows/${encodeURIComponent(answer.instance.id)}`).catch((failure) => {
        // An instance the front already pruned is as gone as one it just closed.
        if (!failure || failure.status !== 404) throw failure;
      });
      answer = await reopen();
    }
    if (!answer || !answer.window) return null;
    const windowId = answer.window.id;
    // An answer that names the instance whose token was already spent (a focus on
    // the window this page saw stop) cannot mount a frame that would handshake.
    // The error and its reason stay until a fresh instance runs or a close
    // settles the window (KOSD-C-75, DASH-C-74).
    if (stoppedWindows.has(windowId) && (!answer.instance || answer.instance.hasToken)) {
      syncWindows();
      syncAddress();
      return answer;
    }
    // A fresh instance runs, so an error this page kept for the window is over.
    if (answer.instance) stoppedWindows.delete(windowId);
    layer.mount(answer, app || findApp(state.apps, answer.window.application));
    startWatch();
    syncWindows();
    syncAddress();
    await persistLayout();
    return answer;
  }

  // closeWindow requests one close. While the application reports unsaved
  // changes the front vetoes the first request and the window stays; a later
  // request destroys it and its frame (DASH-C-74).
  async function closeWindow(windowId) {
    if (!layer || !windowId) return;
    try {
      const result = await windows.close(windowId);
      if (result.vetoed) {
        state.surfaceError = closeVetoed();
      } else {
        state.surfaceError = null;
        stoppedWindows.delete(windowId);
        syncAddress();
      }
      syncWindows();
      await persistLayout();
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // closeAppWindows closes every window one application owns. A window whose
  // close the application vetoes stays where it is, including an error this page
  // kept for it (DASH-C-74).
  async function closeAppWindows(appId) {
    if (!layer || !appId) return;
    state.dockMenu = null;
    let vetoed = false;
    try {
      for (const window of windowSet(windows.current()).filter((entry) => entry.application === appId)) {
        const result = await windows.close(window.id);
        if (result.vetoed) {
          vetoed = true;
          continue;
        }
        stoppedWindows.delete(window.id);
      }
      syncWindows();
      syncAddress();
      state.surfaceError = vetoed ? closeVetoed() : null;
      await persistLayout();
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // closeVetoed is the answer a vetoed close shows: the window stays because the
  // application has unsaved changes (DASH-C-74).
  function closeVetoed() {
    return new Failure(409, {
      error: { code: "close_vetoed", message: "应用有未保存的更改，关闭已被否决", stage: "authorize" },
    });
  }

  // focusWindow raises one window and moves the address with it (DASH-C-74). A
  // minimized window comes back when its taskbar entry is chosen: its frame was
  // never destroyed, so restoring shows the page state it kept.
  async function focusWindow(windowId) {
    if (!layer || !windowId) return;
    try {
      // A minimized window cannot hold the focus; restoring it brings it back
      // and focuses it in one step, so the address never points at a hidden
      // window (DASH-C-74).
      if (windowById(windows.current(), windowId)?.state === "minimized") await windows.restore(windowId);
      else await windows.focus(windowId);
      syncWindows();
      syncAddress();
      state.surfaceError = null;
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // togglePin pins or unpins one window. Pinning is a layout attribute, so it
  // goes through the window session and the layout preference carries it to the
  // account's other browsers (DASH-C-27). A pinned window stays where it is.
  async function togglePin(windowId) {
    if (!layer || !windowId) return;
    const window = windowById(windows.current(), windowId);
    if (!window) return;
    try {
      await windows.setPinned(windowId, !window.isPinned);
      syncWindows();
      state.surfaceError = null;
      await persistLayout();
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // transition applies one state change DASH-C-74 allows. Snapping fills half of
  // the viewport the browser reports.
  async function transition(windowId, command, edge = "") {
    if (!layer || !windowId) return;
    try {
      if (command === "window-minimize") await windows.minimize(windowId);
      else if (command === "window-maximize") await windows.maximize(windowId);
      else if (command === "window-fullscreen") await windows.fullscreen(windowId);
      else if (command === "window-snap") await windows.snap(windowId, edge || "left", viewport());
      else await windows.restore(windowId);
      syncWindows();
      syncAddress();
      state.surfaceError = null;
      await persistLayout();
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // restartWindow recovers an error window. The front keeps the instance key and
  // answers a fresh application instance, whose frame replaces the destroyed one
  // (DASH-C-74). A window whose crash report the front never took is reported again
  // first, so the front and this page agree before the restart.
  async function restartWindow(windowId) {
    if (!layer || !windowId) return;
    try {
      const stopped = stoppedWindows.get(windowId);
      if (stopped) {
        try {
          await windows.crash(windowId, stopped);
        } catch (failure) {
          // 409: the front already holds the window in its error state, which is
          // what the restart needs. Any other refusal keeps the error here.
          if (!failure || failure.status !== 409) throw failure;
        }
      }
      const answer = await windows.restart(windowId);
      // The frame is running again, so the error this page kept is over.
      stoppedWindows.delete(windowId);
      const application = answer && answer.window ? answer.window.application : "";
      layer.mount(answer, findApp(state.apps, application));
      startWatch();
      syncWindows();
      syncAddress();
      state.surfaceError = null;
      await persistLayout();
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // crashWindow reports a frame the layer could not keep running, so the window
  // enters its error state and offers restart and close (DASH-C-74). The report is
  // retried once; when the front still does not take it the window keeps that
  // error here, because the frame it lost is not coming back.
  async function crashWindow(windowId, reason) {
    if (!windowId) return;
    const why = reason || "应用崩溃";
    let refused = null;
    for (let attempt = 0; attempt < 2; attempt += 1) {
      try {
        await windows.crash(windowId, why);
        refused = null;
        break;
      } catch (failure) {
        if (failure && failure.status === 401) {
          forgetSession();
          render();
          return;
        }
        refused = failure;
        // 409 says the front already holds the window stopped. Read its answer
        // rather than keeping a second copy of what it settled.
        if (failure && failure.status === 409) {
          await windows.load().catch(() => {});
          if (windowById(windows.current(), windowId)?.state === "error") refused = null;
          break;
        }
      }
    }
    if (refused) {
      // The front never took the report. The frame is gone either way, so this
      // page keeps the window in its error state and the way back until a restart
      // or a close settles it (DASH-C-74).
      stoppedWindows.set(windowId, why);
      if (refused.status !== 409) state.surfaceError = refused;
    } else {
      stoppedWindows.delete(windowId);
    }
    syncWindows();
    syncAddress();
    render();
  }

  // createWorkspace makes a fresh workspace current. The windows already open
  // stay where they are; the new workspace is empty until a window joins it
  // (DASH-C-74).
  async function createWorkspace() {
    const taken = new Set(state.windowSession.workspaces || []);
    let index = taken.size + 1;
    while (taken.has(`工作区 ${index}`)) index += 1;
    return switchWorkspace(`工作区 ${index}`);
  }

  // moveWindow groups one window into another workspace; the taskbar lists only
  // the current workspace, so the window leaves the bar until the user switches
  // to its workspace (DASH-C-74).
  async function moveWindow(windowId, workspace) {
    if (!layer || !windowId || !workspace) return;
    try {
      await windows.moveToWorkspace(windowId, workspace);
      syncWindows();
      syncAddress();
      state.surfaceError = null;
      await persistLayout();
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // switchWorkspace changes which workspace the taskbar lists; the windows
  // themselves stay open where they are (DASH-C-74).
  async function switchWorkspace(workspace) {
    if (!workspace) return undefined;
    try {
      await windows.switchWorkspace(workspace);
      syncWindows();
      syncAddress();
      state.surfaceError = null;
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
    return undefined;
  }

  // addressChanged follows a back or forward step: the window showing the
  // address the browser returned to takes the focus, so the address and the open
  // set agree (DASH-C-74).
  async function addressChanged(pathname = "") {
    const target = windowSet(windows.current()).find((window) => window.address && window.address === pathname);
    if (!target) return;
    await focusWindow(target.id);
  }

  // viewport is the browser rectangle a snapped window fills half of.
  function viewport() {
    return {
      x: 0,
      y: 0,
      width: Number(hostWindow && hostWindow.innerWidth) || 0,
      height: Number(hostWindow && hostWindow.innerHeight) || 0,
    };
  }

  // isNarrowViewport is the browser's own width judgement: below the point two
  // windows cannot show their titles and main actions side by side, only one
  // window is presented (DASH-C-80).
  function isNarrowViewport() {
    const width = Number(hostWindow && hostWindow.innerWidth) || 0;
    return width > 0 && width < NARROW_WIDTH;
  }

  // applyBounds commits one drag or resize to the window session and persists
  // the session's layout projection, so the browser stores the account's
  // arrangement and never a browser-only geometry (DASH-C-27, DASH-C-77).
  async function applyBounds(windowId, bounds) {
    try {
      await windows.setBounds(windowId, bounds);
    } catch (failure) {
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      state.surfaceError = failure;
      render();
      return;
    }
    syncWindows();
    await persistLayout();
    render();
  }

  // setPinned stores one application in the dock layout. The layout belongs to
  // the account, so the write goes through the preference domain (DASH-C-27).
  function setPinned(appId, isPinned) {
    if (!state.dock) return undefined;
    return writeDock(withPinned(dockLayoutOf(state.dock), appId, isPinned));
  }

  function setDockPosition(position) {
    if (!state.dock) return undefined;
    return writeDock(withDockPosition(dockLayoutOf(state.dock), position));
  }

  function setAutoHide(autoHide) {
    if (!state.dock) return undefined;
    return writeDock(withAutoHide(dockLayoutOf(state.dock), autoHide));
  }

  function setLauncherSort(sort) {
    if (!state.launcher) return undefined;
    return writeLauncher(withSort(launcherLayoutOf(state.launcher), sort));
  }

  // writeDock stores one dock layout and answers the front's read of it; a
  // browser copy is never created.
  async function writeDock(layout) {
    state.dockMenu = null;
    try {
      state.dock = await saveDock(api, layout);
      state.surfaceError = null;
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // writeLauncher stores one launcher layout and answers the front's read.
  async function writeLauncher(layout) {
    try {
      state.launcher = await saveLauncher(api, layout);
      state.surfaceError = null;
    } catch (failure) {
      if (failure && failure.status === 401) forgetSession();
      else state.surfaceError = failure;
    }
    render();
  }

  // searchLauncher filters the launcher list; the term is interaction state and
  // never enters a preference (DASH-C-27). The input keeps focus across the
  // re-render a keystroke causes.
  function searchLauncher(query) {
    state.launcherQuery = String(query ?? "");
    render();
    if (!state.launcherOpen || typeof root.querySelector !== "function") return;
    const input = root.querySelector("[data-launcher-search]");
    if (!input) return;
    if (typeof input.focus === "function") input.focus();
    if (typeof input.setSelectionRange === "function") {
      const end = String(input.value ?? "").length;
      input.setSelectionRange(end, end);
    }
  }

  // openLauncher opens the start menu; search opens the same list with the
  // search input focused. The control that opened it is remembered, so closing
  // returns the focus there (DASH-C-78).
  function openLauncher(trigger, { search = false } = {}) {
    state.launcherOpen = true;
    state.launcherQuery = "";
    rememberTrigger(trigger);
    render();
    if (!search || typeof root.querySelector !== "function") return;
    const input = root.querySelector("[data-launcher-search]");
    if (input && typeof input.focus === "function") input.focus();
  }

  function toggleLauncher(trigger) {
    if (state.launcherOpen) closeLauncher();
    else openLauncher(trigger);
  }

  function closeLauncher() {
    state.launcherOpen = false;
    render();
    focusTrigger();
  }

  // toggleDesktop hides the visible windows and, on the next use, restores
  // exactly those; a window already minimized on its own stays minimized
  // (DASH-C-77).
  function toggleDesktop() {
    if (!state.desktopShown) {
      state.desktopShown = true;
      desktopHidden = new Set(
        state.windows
          .filter((window) => window.state !== "minimized" && window.state !== "error")
          .map((window) => window.id),
      );
    } else {
      state.desktopShown = false;
      desktopHidden = new Set();
    }
    syncWindows();
    render();
  }

  // openTray opens the notification centre. It reads the desktop projection so
  // the panel lists only the events this account may see; a failed read is
  // shown as a refusal with its code, never as an empty panel, and the close
  // entry stays reachable (DASH-C-79).
  async function openTray(trigger) {
    if (state.trayOpen) {
      closeTray();
      return;
    }
    state.trayOpen = true;
    state.trayLoading = true;
    state.trayError = null;
    state.trayCenter = null;
    rememberTrigger(trigger);
    render();
    try {
      const page = await api.get("/api/v1/desktop");
      const item = (page.items || []).find((entry) => entry.id === NOTIFICATIONS_ITEM);
      const centre = item && item.value && typeof item.value === "object" ? item.value : {};
      state.trayCenter = {
        ...centre,
        events: Array.isArray(centre.events) ? centre.events : [],
        stale: Boolean(item && item.stale),
        reason: (item && item.reason) || "",
        observedAt: centre.observedAt || (item && item.observedAt) || (page && page.observedAt) || "",
      };
      state.trayError = null;
    } catch (failure) {
      if (failure && failure.status === 401) {
        forgetSession();
        return;
      }
      state.trayError = failure;
    } finally {
      state.trayLoading = false;
      // A closed panel owns no view: re-rendering here would replace the entry
      // focusTrigger just put the focus back on (DASH-C-78).
      if (state.trayOpen) render();
    }
  }

  function closeTray() {
    state.trayOpen = false;
    render();
    focusTrigger();
  }

  // setTheme switches the desktop's appearance without touching the session or
  // any cluster object (DASH-C-81).
  function setTheme(theme) {
    state.theme = theme === "dark" ? "dark" : "light";
    render();
  }

  // rememberTrigger keeps the stable selector of the control that opened one
  // panel; its node does not survive the render (DASH-C-78, DASH-C-79).
  function rememberTrigger(trigger) {
    const selector = triggerSelector(trigger);
    if (selector) overlayTriggerSelector = selector;
  }

  // triggerSelector names one entry by the marker it carries, so the entry can
  // be found again after the shell replaced the document.
  function triggerSelector(element) {
    if (!element || typeof element.getAttribute !== "function") return "";
    for (const marker of ["data-launcher-entry", "data-search-entry", "data-tray-entry"]) {
      const value = element.getAttribute(marker);
      if (value !== null) return value ? `[${marker}="${value}"]` : `[${marker}]`;
    }
    return "";
  }

  // focusTrigger returns the focus to the entry that opened the panel, as it is
  // rendered now — not to the node the click happened on, which the render
  // already replaced (DASH-C-78, DASH-C-79).
  function focusTrigger() {
    if (!overlayTriggerSelector) return;
    if (!root || typeof root.querySelector !== "function") return;
    const entry = root.querySelector(overlayTriggerSelector);
    if (entry && typeof entry.focus === "function") entry.focus();
  }

  // closeOverlays closes the launcher, the dock menu and the tray panel; a
  // closed panel returns the focus to the entry that opened it (DASH-C-78,
  // DASH-C-79).
  function closeOverlays() {
    if (state.launcherOpen) {
      closeLauncher();
      return;
    }
    if (state.dockMenu) {
      state.dockMenu = null;
      render();
      return;
    }
    if (state.trayOpen) {
      closeTray();
      return;
    }
    if (state.targetLegacy && !state.targetLegacy.busy) {
      if (state.targetLegacy.requestId) return;
      if (state.targetLegacy.choiceIndex >= 0) void cancelLegacyChoice("target");
      else void closeLegacyTarget();
      return;
    }
    if (state.legacy && !state.legacy.busy) {
      if (state.legacy.requestId) return;
      if (state.legacy.choiceIndex >= 0) void cancelLegacyChoice("desktop");
      else if (state.legacy.expanded && state.legacy.phase === "ready") toggleLegacyPanel("desktop");
    }
  }

  // submitAction submits one action the page declares. The entry, not the
  // shell, decides the write (DASH-C-22); the answer is the acceptance and the
  // object it references, and the page is re-read so progress and the terminal
  // state come from that object's status and conditions (KOSD-C-12).
  async function submitAction(actionId, target = {}) {
    const page = state.page;
    if (!page) return;
    if (state.pending && state.pending.pageId === page.id) return;
    if (page.readOnly) {
      state.error = refusal("只读页面不提供写操作");
      render();
      return;
    }
    const action = (page.actions || []).find((candidate) => candidate.id === actionId);
    if (!action || !action.entry) {
      state.error = refusal("页面没有声明该动作");
      render();
      return;
    }
    return submitEntry(action.entry, target, actionId);
  }

  // submitRowEntry submits the write one row carries (KOSD-C-53): the row's own
  // entry names it and the row's identity fills its reference. A page action's
  // generic route never stands in for a row entry.
  async function submitRowEntry(entry, target = {}, key = "") {
    const page = state.page;
    if (!page) return;
    if (state.pending && state.pending.pageId === page.id) return;
    if (page.readOnly) {
      state.error = refusal("只读页面不提供写操作");
      render();
      return;
    }
    if (!entry || !entry.path) {
      state.error = refusal("该行没有声明写入入口");
      render();
      return;
    }
    return submitEntry(entry, target, key || entry.path);
  }

  // submitEntry sends one declared entry. The ticket names the page it belongs
  // to: a navigation during the write neither inherits the busy state nor loses
  // the answer it produced.
  async function submitEntry(entry, target, key) {
    const page = state.page;
    let path = "";
    try {
      path = fillPath(entry.path, target);
    } catch (failure) {
      state.error = failure;
      render();
      return;
    }
    state.error = null;
    state.answer = null;
    const ticket = { pageId: page.id, key };
    state.pending = ticket;
    render();
    let answer = null;
    try {
      // The entry's body travels verbatim: the page declares the write,
      // including the watermark a mark-read carries (DASH-C-22, DASH-C-27).
      answer = await api.write(entry.method, path, entry.body);
    } catch (failure) {
      if (state.pending === ticket) state.pending = null;
      // A refusal belongs to the page that submitted it: a navigation during
      // the write must not show the old page's failure above the new one.
      if (failure && failure.status === 401) forgetSession();
      else if (state.pageId === page.id) state.error = failure;
      render();
      return;
    }
    if (state.pending === ticket) state.pending = null;
    if (state.pageId !== page.id) {
      render();
      return;
    }
    if (answer && answer.accepted) {
      state.answer = { actionId: key, idempotent: Boolean(answer.idempotent), ref: answer.ref || null };
    }
    await refresh(page.id);
  }

  // refusal states why a submit was not sent, in the control-plane envelope a
  // page failure already reads (KOSD-C-12).
  function refusal(message) {
    return new Failure(400, { error: { code: "action_unavailable", message, stage: "validate" } });
  }

  function inputFailure(message) {
    return new Failure(400, { error: { code: "invalid_field", message, stage: "validate" } });
  }

  function newFormInstall(page, key, entry) {
    return {
      key,
      pageId: page.id,
      entryId: typeof entry.id === "string" ? entry.id : "",
      entrySource: typeof entry.source === "string" ? entry.source : "",
      stage: "form",
      draft: defaultInstallDraft(entry),
      errors: {},
      plan: null,
      refusal: null,
      failure: null,
      manifest: null,
      typedConfig: null,
      target: null,
      confirming: false,
      confirmFailure: null,
      accepted: null,
      result: null,
      polling: false,
    };
  }

  function installAccess() {
    const page = state.page;
    const actions = page && Array.isArray(page.actions) ? page.actions : [];
    return {
      actions,
      role: state.session && state.session.role ? state.session.role : "",
      readOnly: Boolean(page && page.readOnly),
    };
  }

  function fieldIsSensitive(entry, name) {
    return configStructure(entry).fields.some((field) => field.name === name && field.sensitive);
  }

  // readInstallForm reads the controls the user sees and keeps an already
  // entered write-only value when the password input is left blank, so a
  // validation or preflight round-trip never forces the secret to be retyped.
  function readInstallForm(form, entry, active) {
    const previous = active && active.draft ? active.draft : null;
    const draft = normalizeInstallDraft(entry, previous);
    const elements = form && form.elements ? Array.from(form.elements) : [];
    for (const element of elements) {
      if (!element || typeof element.getAttribute !== "function") continue;
      const meta = element.getAttribute("data-install-meta");
      if (meta === "name") {
        draft.name = String(element.value ?? "");
        continue;
      }
      if (meta === "namespace") {
        draft.namespace = String(element.value ?? "");
        continue;
      }
      const field = element.getAttribute("data-install-field");
      if (!field) continue;
      const isSwitch = element.getAttribute("data-install-control") === "switch" || element.type === "checkbox";
      if (isSwitch) {
        draft.fields[field] = Boolean(element.checked);
        continue;
      }
      if (element.value !== "") {
        draft.fields[field] = String(element.value ?? "");
        continue;
      }
      if (previous && previous.fields && typeof previous.fields[field] === "string" && previous.fields[field] !== "" && fieldIsSensitive(entry, field)) {
        draft.fields[field] = previous.fields[field];
        continue;
      }
      draft.fields[field] = "";
    }
    return draft;
  }

  function submitInstallForm(form) {
    if (!form || typeof form.getAttribute !== "function") return undefined;
    const key = form.getAttribute("data-install-form") || "";
    const page = state.page;
    const found = findCatalogueEntry(page, key);
    if (!found) {
      state.error = inputFailure("条目已不在当前页面，请重新读取");
      render();
      return undefined;
    }
    const active = state.install && state.install.pageId === page.id && state.install.key === key ? state.install : null;
    const draft = readInstallForm(form, found.entry, active);
    return preflightInstall(key, draft);
  }

  // preflightInstall validates the generated form and reads the plan request
  // the control plane answers without writing anything (KOSD-C-62).
  async function preflightInstall(key, draftInput) {
    const page = state.page;
    if (!page || !state.session) return;
    if (state.install && state.install.stage === "preflight" && state.install.key === key) return;
    const found = findCatalogueEntry(page, key);
    if (!found) {
      state.error = inputFailure("条目已不在当前页面，请重新读取");
      render();
      return;
    }
    const { item, entry } = found;
    const status = catalogueStatus(entry);
    if (!status.installable) {
      state.error = inputFailure(status.reason);
      render();
      return;
    }
    const action = installEntryOf(item, installAccess());
    if (!action) {
      state.error = inputFailure("当前会话没有安装入口");
      render();
      return;
    }
    const draft = normalizeInstallDraft(entry, draftInput);
    const validation = validateInstallDraft(entry, draft);
    clearInstallPoll();
    if (!validation.ok) {
      const failed = newFormInstall(page, key, entry);
      failed.draft = draft;
      failed.errors = validation.errors;
      state.install = failed;
      render();
      return;
    }
    const manifest = buildInstallManifest(entry, draft, validation.values);
    const install = {
      ...newFormInstall(page, key, entry),
      stage: "preflight",
      draft,
      manifest,
      typedConfig: validation.values,
      target: { name: manifest.metadata.name, namespace: manifest.metadata.namespace },
    };
    state.install = install;
    state.error = null;
    render();
    const epoch = sessionEpoch;
    let answer = null;
    try {
      answer = await api.write("POST", "/api/v1/plan-requests", { objects: [manifest] });
    } catch (failure) {
      if (state.install !== install || sessionEpoch !== epoch) return;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      install.stage = "preflight-failed";
      install.failure = failure;
      render();
      return;
    }
    if (state.install !== install || sessionEpoch !== epoch) return;
    const plan = answer && typeof answer.plan === "object" && answer.plan !== null ? answer.plan : null;
    const answerRefusal = answer && answer.refusal && typeof answer.refusal === "object" ? answer.refusal : null;
    if (!plan && !answerRefusal) {
      install.stage = "preflight-failed";
      install.failure = inputFailure("控制面未返回可用的安装计划");
      render();
      return;
    }
    install.stage = "plan";
    install.plan = plan || {};
    install.refusal = answerRefusal;
    render();
  }

  function editInstall(key) {
    const install = state.install;
    if (!install || install.key !== key || install.confirming || install.stage === "accepted") return undefined;
    install.stage = "form";
    install.errors = {};
    install.plan = null;
    install.refusal = null;
    install.failure = null;
    install.confirmFailure = null;
    install.manifest = null;
    install.typedConfig = null;
    render();
    return undefined;
  }

  function cancelInstall(key) {
    const install = state.install;
    if (!install) return undefined;
    if (key && install.key !== key) return undefined;
    if (install.confirming) return undefined;
    clearInstallPoll();
    state.install = null;
    render();
    return undefined;
  }

  function closeInstall(key) {
    const install = state.install;
    if (!install) return undefined;
    if (key && install.key !== key) return undefined;
    if (install.confirming) return undefined;
    clearInstallPoll();
    state.install = null;
    render();
    return undefined;
  }

  function retryPreflightInstall(key) {
    const install = state.install;
    if (!install || install.key !== key || install.stage !== "preflight-failed") return undefined;
    return preflightInstall(key, install.draft);
  }

  function sanitizeInstallAfterAccept(install, entry) {
    for (const field of configStructure(entry).fields) {
      if (!field.sensitive) continue;
      if (install.draft && install.draft.fields) delete install.draft.fields[field.name];
      if (install.typedConfig) delete install.typedConfig[field.name];
    }
    install.manifest = null;
    install.typedConfig = null;
    install.failure = null;
    install.confirmFailure = null;
  }

  // confirmInstall submits the previewed manifest through the page's install
  // action and then reads progress and result back from the page, never from
  // the acceptance response alone (APPSTORE-C-76, KOSD-C-33).
  async function confirmInstall(key) {
    const page = state.page;
    const install = state.install;
    if (!page || !install || install.key !== key || install.stage !== "plan" || install.confirming) return;
    const found = findCatalogueEntry(page, key);
    if (!found) {
      install.confirmFailure = inputFailure("条目已不在当前页面，请重新读取");
      render();
      return;
    }
    const { item, entry } = found;
    const status = catalogueStatus(entry);
    if (!status.installable) {
      install.confirmFailure = inputFailure(status.reason);
      render();
      return;
    }
    const action = installEntryOf(item, installAccess());
    if (!action) {
      install.confirmFailure = inputFailure("当前会话没有安装入口，请重新读取");
      render();
      return;
    }
    if (install.refusal) {
      install.confirmFailure = inputFailure(install.refusal.message || "预检被拒绝，不能确认");
      render();
      return;
    }
    if (!install.manifest) {
      install.confirmFailure = inputFailure("缺少已预检的安装请求，请重新预检");
      render();
      return;
    }
    const targetName = install.target && install.target.name ? install.target.name : "";
    const targetNamespace = install.target && install.target.namespace ? install.target.namespace : "";
    const path = installPath(action.path, { name: targetName, namespace: targetNamespace });
    install.confirming = true;
    install.confirmFailure = null;
    state.error = null;
    render();
    const epoch = sessionEpoch;
    let answer = null;
    try {
      answer = await api.write(action.method || "POST", path, install.manifest);
    } catch (failure) {
      if (state.install !== install || sessionEpoch !== epoch) return;
      install.confirming = false;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      install.confirmFailure = failure;
      render();
      return;
    }
    if (state.install !== install || sessionEpoch !== epoch) return;
    install.confirming = false;
    if (!answer || answer.accepted !== true) {
      install.confirmFailure = inputFailure("控制面未受理该安装请求");
      render();
      return;
    }
    install.stage = "accepted";
    install.accepted = { idempotent: Boolean(answer.idempotent), ref: answer.ref || null };
    install.result = null;
    sanitizeInstallAfterAccept(install, entry);
    render();
    await refresh(page.id);
  }

  function matchesInstalledRow(value, namespace, name) {
    return Boolean(value) && typeof value === "object" && !Array.isArray(value)
      && value.namespace === namespace && value.name === name && typeof value.phase === "string";
  }

  function findInstalledRow(page, namespace, name) {
    const items = page && Array.isArray(page.items) ? page.items : [];
    for (const item of items) {
      if (!item) continue;
      const rows = Array.isArray(item.rows) ? item.rows : [];
      for (const row of rows) {
        const value = row && row.value && typeof row.value === "object" && !Array.isArray(row.value) ? row.value : row;
        if (matchesInstalledRow(value, namespace, name)) return value;
      }
      const values = Array.isArray(item.value) ? item.value : [];
      for (const value of values) {
        if (matchesInstalledRow(value, namespace, name)) return value;
      }
    }
    return null;
  }

  function installResultTerminal(result) {
    if (!result) return false;
    if (result.failure) return true;
    const phase = result.row && result.row.phase;
    return phase === "Ready" || phase === "Failed";
  }

  function clearInstallPoll() {
    if (installPoll !== null) {
      clearTimeout(installPoll);
      installPoll = null;
    }
  }

  function scheduleInstallPoll(install) {
    if (!install || state.install !== install || install.stage !== "accepted") return;
    if (installResultTerminal(install.result)) return;
    clearInstallPoll();
    installPoll = setTimeout(() => {
      installPoll = null;
      void pollInstallResult(install);
    }, installPollMs);
    if (installPoll && typeof installPoll.unref === "function") installPoll.unref();
  }

  async function pollInstallResult(install) {
    if (state.install !== install || install.stage !== "accepted" || install.polling) return;
    if (state.pageId !== install.pageId || installResultTerminal(install.result)) return;
    install.polling = true;
    try {
      await refresh(install.pageId);
    } finally {
      install.polling = false;
    }
  }

  // syncInstallResult is called after every page refresh so the accepted
  // install always reads the application's phase and conditions, including
  // refreshes driven by the event stream.
  function syncInstallResult() {
    const install = state.install;
    if (!install || install.stage !== "accepted" || install.pageId !== state.pageId) return;
    if (state.error) {
      install.result = { ...(install.result || {}), failure: state.error, checkedAt: new Date().toISOString() };
      clearInstallPoll();
      render();
      return;
    }
    if (!install.target) return;
    const row = findInstalledRow(state.page, install.target.namespace, install.target.name);
    install.result = { row: row || null, failure: null, checkedAt: new Date().toISOString() };
    if (installResultTerminal(install.result)) clearInstallPoll();
    render();
    if (!installResultTerminal(install.result) && state.install === install) scheduleInstallPoll(install);
  }

  async function retryInstallRead(key) {
    const install = state.install;
    if (!install || install.key !== key || install.stage !== "accepted") return undefined;
    if (state.pageId !== install.pageId) return undefined;
    clearInstallPoll();
    install.result = { ...(install.result || {}), failure: null };
    render();
    await refresh(install.pageId);
    return undefined;
  }

  // readChanges reads one instance's history from the row that offered the
  // entry (APPSTORE-C-84). The row's own namespace and name address the read,
  // so a row the session may only read still reaches it; the page's links and
  // actions are not consulted (KOSD-C-53). Each request carries a ticket: a
  // response that arrives after a newer request or a page change is dropped, so
  // a late read neither overwrites the result the user is looking at nor
  // renders on a row that reused its index.
  async function readChanges(key, name, namespace) {
    const page = state.page;
    if (!page || !state.session) return;
    const current = state.changes;
    if (current && current.pending && current.pageId === page.id && current.key === key) return;
    const path = changesPath(name, namespace);
    if (path === "") return;
    const ticket = { pageId: page.id, key };
    const changes = {
      key,
      pageId: page.id,
      identity: { name, namespace },
      ticket,
      pending: true,
      answer: null,
      failure: null,
    };
    state.changes = changes;
    render();
    try {
      const answer = await api.get(path);
      if (!isCurrentChanges(ticket)) return;
      state.changes = { ...changes, pending: false, answer };
    } catch (failure) {
      if (!isCurrentChanges(ticket)) return;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      state.changes = { ...changes, pending: false, answer: null, failure };
    }
    render();
  }

  // isCurrentChanges reports whether one read's ticket still names the history
  // the page shows; an answer for a superseded read must not commit.
  function isCurrentChanges(ticket) {
    const current = state.changes;
    return Boolean(current && current.ticket === ticket);
  }

  // rowAt finds the row a preflight trigger names. The key carries the item and
  // index the row was rendered at, so the request uses the instance identity
  // the row itself carries (KOSD-C-53, APPSTORE-C-84).
  function rowAt(page, rowKey) {
    const items = page && Array.isArray(page.items) ? page.items : [];
    for (const item of items) {
      const prefix = `row:${item.id}:`;
      if (!rowKey.startsWith(prefix)) continue;
      const index = Number(rowKey.slice(prefix.length));
      const rows = Array.isArray(item.rows) ? item.rows : [];
      if (!Number.isInteger(index) || index < 0 || index >= rows.length) return null;
      const record = rows[index];
      const value = record && record.value && typeof record.value === "object" && !Array.isArray(record.value)
        ? record.value
        : {};
      return { item, index, row: record, value };
    }
    return null;
  }

  // preflightRow resolves the row the preflight still owns in the latest
  // projection by instance identity, not by the index at open time: removing
  // an earlier row must not make a blocked target look gone or bind another
  // instance (KOSD-C-53, KOSD-C-122).
  function preflightRow(page, preflight) {
    if (!page || !preflight || !preflight.identity) return null;
    const items = Array.isArray(page.items) ? page.items : [];
    for (const item of items) {
      if (!item || (preflight.itemId && item.id !== preflight.itemId)) continue;
      const rows = Array.isArray(item.rows) ? item.rows : [];
      for (let index = 0; index < rows.length; index += 1) {
        const record = rows[index];
        const value = record && record.value && typeof record.value === "object" && !Array.isArray(record.value)
          ? record.value
          : {};
        if (value.name !== preflight.identity.name || value.namespace !== preflight.identity.namespace) continue;
        return { item, index, row: record, value };
      }
    }
    return null;
  }

  // openPreflight reads one row preflight. It keeps the plan the control plane
  // answered instead of discarding it on a non-acceptance, and its ticket makes
  // a late answer from a superseded trigger drop instead of replacing the plan
  // the reader is looking at (APPSTORE-C-84, KOSD-C-120, KOSD-C-122).
  async function openPreflight({ kind, rowKey, itemId, path, name, namespace, value }) {
    const page = state.page;
    if (!page || !state.session || !rowKey || !path) return;
    const key = `${rowKey}:${kind}`;
    const current = state.preflight;
    if (current && current.pending && current.pageId === page.id && current.key === key) return;
    clearPreflightPoll();
    clearLegacyPoll();
    if (state.targetLegacy) state.targetLegacy.ticket = {};
    state.targetLegacy = null;
    const preflight = {
      key,
      rowKey,
      itemId,
      pageId: page.id,
      kind,
      identity: { name, namespace },
      path,
      value: value || {},
      uid: value && (value.instanceUID || value.uid) || "",
      ticket: {},
      pending: true,
      answer: null,
      failure: null,
      confirming: false,
      confirmFailure: null,
      accepted: null,
      result: null,
      baseline: null,
      legacy: null,
      legacyTicket: {},
      legacyOpen: false,
      successNotice: "",
      provenance: { state: "reading", failure: null },
    };
    state.preflight = preflight;
    render();
    await loadPreflight(preflight);
  }

  // readPreflightBaseline captures the records that already existed before
  // this confirmation. A same-name predecessor's terminal record must never be
  // attributed to the new instance, and only a record created after this
  // baseline can belong to the confirmation (KOSD-C-123).
  async function readPreflightBaseline(preflight, epoch) {
    const path = changesPath(preflight.identity.name, preflight.identity.namespace);
    if (path === "") return { ok: false, failure: refusal("没有可用的变更记录地址") };
    try {
      const answer = await api.get(path);
      const items = answer && Array.isArray(answer.items) ? answer.items : [];
      return {
        ok: true,
        ids: new Set(items.map((item) => item && item.id).filter((id) => typeof id === "string" && id !== "")),
      };
    } catch (failure) {
      if (failure && failure.status === 401 && sessionEpoch === epoch) forgetSession();
      return { ok: false, failure: failure || refusal("变更记录读取失败") };
    }
  }

  // readPreflightUID captures the instance identity before a confirmation
  // removes it. Change records outlive the instance name, so a result can be
  // attributed to this confirmation only by the UID it was written for
  // (KOSD-C-123).
  async function readPreflightUID(preflight, epoch) {
    const path = `/api/v1/resources/Application/${encodeURIComponent(preflight.identity.name)}?namespace=${encodeURIComponent(preflight.identity.namespace)}`;
    try {
      const answer = await api.get(path);
      const object = answer && answer.object;
      const metadata = object && object.metadata;
      if (metadata && typeof metadata.uid === "string" && metadata.uid !== "") {
        return { ok: true, uid: metadata.uid };
      }
      return { ok: false, failure: refusal("没有读到实例 UID，无法归属本次结果") };
    } catch (failure) {
      if (failure && failure.status === 401 && sessionEpoch === epoch) forgetSession();
      return { ok: false, failure: failure || refusal("实例 UID 读取失败") };
    }
  }

  // loadPreflightProvenance reads the UID and the record baseline before the
  // confirmation is offered. While either read is pending, or after one fails,
  // no confirm control is rendered and no write can be submitted; a failure
  // carries its reason and a retry for the same plan (KOSD-C-123).
  async function loadPreflightProvenance(preflight) {
    preflight.provenance = { state: "reading", failure: null };
    preflight.confirmFailure = null;
    render();
    const epoch = sessionEpoch;
    const [baseline, uid] = await Promise.all([
      readPreflightBaseline(preflight, epoch),
      preflight.uid ? Promise.resolve({ ok: true, uid: preflight.uid }) : readPreflightUID(preflight, epoch),
    ]);
    if (state.preflight !== preflight) {
      render();
      return undefined;
    }
    if (!baseline.ok || !uid.ok || !uid.uid) {
      preflight.provenance = {
        state: "failed",
        failure: baseline.failure || uid.failure || refusal("没有读到实例 UID，无法归属本次结果"),
      };
    } else {
      preflight.baseline = baseline.ids;
      preflight.uid = uid.uid;
      preflight.provenance = { state: "ready", failure: null };
      if (preflight.kind === "uninstall") void probePreflightLegacy(preflight);
    }
    render();
    return undefined;
  }

  // loadPreflight sends the preflight request and stores its plan or refusal.
  async function loadPreflight(preflight) {
    const epoch = sessionEpoch;
    preflight.legacy = null;
    preflight.legacyTicket = {};
    preflight.legacyOpen = false;
    if (state.targetLegacy && state.targetLegacy.source === "preflight" && state.targetLegacy.key === preflight.key) {
      state.targetLegacy.ticket = {};
      state.targetLegacy = null;
    }
    try {
      const answer = await api.write("POST", preflight.path);
      if (state.preflight !== preflight || sessionEpoch !== epoch) return;
      preflight.answer = answer;
      preflight.pending = false;
      if (!answer || !answer.refusal) {
        await loadPreflightProvenance(preflight);
        return;
      }
      preflight.provenance = { state: "ready", failure: null };
      render();
      if (preflight.kind === "uninstall") void probePreflightLegacy(preflight);
      return;
    } catch (failure) {
      if (sessionEpoch !== epoch || state.preflight !== preflight) return;
      preflight.pending = false;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      preflight.provenance = { state: "ready", failure: null };
      preflight.failure = failure;
    }
    render();
  }

  // retryPreflight repeats a failed preflight read for the same row.
  function retryPreflight(key) {
    const current = state.preflight;
    if (!current || current.key !== key || current.pending) return undefined;
    clearPreflightPoll();
    clearLegacyPoll();
    if (state.targetLegacy) state.targetLegacy.ticket = {};
    state.targetLegacy = null;
    const next = {
      ...current,
      ticket: {},
      pending: true,
      answer: null,
      failure: null,
      confirming: false,
      confirmFailure: null,
      accepted: null,
      result: null,
      baseline: null,
      legacy: null,
      legacyTicket: {},
      legacyOpen: false,
      successNotice: "",
      provenance: { state: "reading", failure: null },
    };
    state.preflight = next;
    render();
    return loadPreflight(next);
  }

  // cancelPreflight closes the plan without submitting anything; a response
  // still in flight is dropped by the ticket check.
  function cancelPreflight(key) {
    const current = state.preflight;
    if (!current || current.key !== key || current.confirming) return undefined;
    clearPreflightPoll();
    clearLegacyPoll();
    if (state.targetLegacy && state.targetLegacy.source === "preflight" && state.targetLegacy.key === key) {
      state.targetLegacy.ticket = {};
      state.targetLegacy = null;
    }
    state.preflight = null;
    render();
    return undefined;
  }

  // legacySurface resolves one anonymous-removal surface by the marker its
  // controls carry: the desktop management area or the selected instance.
  function legacySurface(scope) {
    if (scope === "desktop") return state.legacy;
    if (scope === "target") return state.targetLegacy;
    return null;
  }

  // detachLegacySurfaces invalidates in-flight responses for panels the next
  // page or session no longer owns.
  function detachLegacySurfaces() {
    if (state.legacy) state.legacy.ticket = {};
    if (state.targetLegacy) state.targetLegacy.ticket = {};
  }

  // canRemoveLegacy mirrors the desktop-entry writer rule: only an Owner who
  // has finished any initial password change sees anonymous options
  // (KOSD-C-59, DASH-C-84).
  function canRemoveLegacy() {
    return Boolean(state.session && state.session.role === "Owner" && !state.session.mustChangePassword);
  }

  // legacyBody builds the selection request body: no application context for
  // the desktop aggregate, and the selected application's UID and version for
  // the program-management entry (KOSD-C-133).
  function legacyBody(application) {
    if (!application || !application.uid || !application.resourceVersion) return {};
    return { application: { uid: application.uid, resourceVersion: application.resourceVersion } };
  }

  function clearLegacyPoll() {
    if (legacyPoll !== null) {
      clearTimeout(legacyPoll);
      legacyPoll = null;
    }
  }

  // readLegacyApplication re-reads the selected instance identity. Selection
  // tokens and handles bind to the application UID and version, so a target
  // re-read after a change must use the current pair (DASH-C-84, KOSD-C-133).
  async function readLegacyApplication(identity) {
    const name = identity && typeof identity.name === "string" ? identity.name : "";
    const namespace = identity && typeof identity.namespace === "string" ? identity.namespace : "";
    if (name === "" || namespace === "") return null;
    const answer = await api.get(
      `/api/v1/resources/Application/${encodeURIComponent(name)}?namespace=${encodeURIComponent(namespace)}`,
    );
    const metadata = answer && answer.object && answer.object.metadata ? answer.object.metadata : {};
    const uid = typeof metadata.uid === "string" ? metadata.uid : "";
    const resourceVersion = typeof metadata.resourceVersion === "string" ? metadata.resourceVersion : "";
    if (uid === "" || resourceVersion === "") return null;
    return { uid, resourceVersion, namespace, name };
  }

  // focusLegacyAfterRead returns focus to the first available choice, the
  // management trigger, or the desktop grid when the last item is gone.
  function focusLegacyAfterRead(surface, focus) {
    if (!focus || !surface) return;
    if (surface.phase !== "ready") {
      state.focusSelector = `[data-legacy-retry="${surface.scope}"]`;
      return;
    }
    if (surface.scope === "target") {
      state.focusSelector = surface.selections.length > 0
        ? `[data-legacy-choice="target"][data-legacy-index="0"]`
        : `[data-legacy-back="target"]`;
      return;
    }
    if (surface.selections.length === 0) {
      state.focusSelector = ".desktop-icons button";
    } else if (surface.expanded) {
      state.focusSelector = `[data-legacy-choice="desktop"][data-legacy-index="0"]`;
    } else {
      state.focusSelector = `[data-legacy-toggle="desktop"]`;
    }
  }

  // readLegacySelections reads the approved selections for one surface in the
  // trusted entry's order. It never invents an option or consumes a token.
  async function readLegacySelections(surface, { showLoading = true, keepNotice = false, focus = false } = {}) {
    if (!surface || surface.busy) return;
    const ticket = {};
    surface.ticket = ticket;
    if (showLoading) {
      surface.phase = "loading";
      surface.failure = null;
      surface.message = "";
      surface.selections = [];
      surface.choiceIndex = -1;
      surface.handle = "";
      surface.requestId = "";
      surface.result = null;
      surface.resume = "";
    }
    if (!keepNotice) surface.notice = "";
    render();
    if (surface.scope === "target") {
      let application = null;
      try {
        application = await readLegacyApplication(surface.identity);
      } catch (failure) {
        if (surface.ticket !== ticket) return;
        if (failure && failure.status === 401) {
          forgetSession();
          render();
          return;
        }
        const kind = legacyFailureKind(failure);
        surface.phase = kind === "unavailable" ? "unavailable" : kind === "denied" ? "denied" : "failed";
        surface.failure = failure;
        surface.message = legacyFailureMessage(failure, "无法核对所选实例，暂时不能管理本人快捷方式。");
        surface.selections = [];
        surface.choiceIndex = -1;
        surface.handle = "";
        surface.requestId = "";
        surface.result = null;
        surface.busy = "";
        surface.resume = "";
        focusLegacyAfterRead(surface, focus);
        render();
        return;
      }
      if (surface.ticket !== ticket) return;
      if (!application) {
        surface.phase = "failed";
        surface.failure = null;
        surface.message = "无法核对所选实例，暂时不能管理本人快捷方式。";
        surface.selections = [];
        surface.choiceIndex = -1;
        surface.handle = "";
        surface.requestId = "";
        surface.result = null;
        surface.busy = "";
        surface.resume = "";
        focusLegacyAfterRead(surface, focus);
        render();
        return;
      }
      surface.application = application;
    }
    let answer = null;
    try {
      answer = await api.write("POST", LEGACY_SELECTIONS_PATH, legacyBody(surface.application));
    } catch (failure) {
      if (surface.ticket !== ticket) return;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      const kind = legacyFailureKind(failure);
      surface.phase = kind === "unavailable" ? "unavailable" : kind === "denied" ? "denied" : "failed";
      surface.failure = failure;
      surface.message = legacyFailureMessage(failure, "无法读取本人快捷方式。");
      surface.selections = [];
      surface.choiceIndex = -1;
      surface.handle = "";
      surface.requestId = "";
      surface.result = null;
      surface.busy = "";
      surface.resume = "";
      focusLegacyAfterRead(surface, focus);
      render();
      return;
    }
    if (surface.ticket !== ticket) return;
    surface.phase = "ready";
    surface.failure = null;
    surface.message = "";
    surface.selections = legacySelectionsOf(answer);
    surface.choiceIndex = -1;
    surface.handle = "";
    surface.requestId = "";
    surface.result = null;
    surface.busy = "";
    surface.resume = "";
    focusLegacyAfterRead(surface, focus);
    render();
  }

  // loadDesktopLegacy refreshes the desktop's own management area when the
  // desktop surface is entered (DASH-C-84).
  async function loadDesktopLegacy() {
    if (!canRemoveLegacy()) {
      state.legacy = null;
      render();
      return;
    }
    if (!state.legacy) state.legacy = newLegacyPanel({ scope: "desktop" });
    state.legacy.expanded = false;
    await readLegacySelections(state.legacy, { showLoading: true });
  }

  function toggleLegacyPanel(scope) {
    const surface = legacySurface(scope);
    if (!surface || scope !== "desktop" || surface.phase !== "ready" || surface.busy || surface.choiceIndex >= 0) {
      return undefined;
    }
    surface.expanded = !surface.expanded;
    state.focusSelector = surface.expanded
      ? `[data-legacy-choice="desktop"][data-legacy-index="0"]`
      : `[data-legacy-toggle="desktop"]`;
    render();
    return undefined;
  }

  // chooseLegacyOption exchanges the explicitly chosen option for one handle.
  // Nothing is exchanged merely by opening the management area (DASH-C-88).
  function chooseLegacyOption(scope, index) {
    const surface = legacySurface(scope);
    if (!surface || surface.phase !== "ready" || surface.busy) return undefined;
    return exchangeLegacySelection(surface, index);
  }

  async function exchangeLegacySelection(surface, index) {
    if (!surface || surface.busy) return;
    if (!Number.isInteger(index) || index < 0 || index >= surface.selections.length) return;
    const token = surface.selections[index];
    if (typeof token !== "string" || token === "") return;
    const ticket = {};
    surface.ticket = ticket;
    surface.choiceIndex = index;
    surface.handle = "";
    surface.requestId = "";
    surface.result = null;
    surface.busy = "exchange";
    surface.notice = "";
    surface.message = "";
    surface.failure = null;
    surface.resume = "";
    state.focusSelector = `[data-legacy-cancel="${surface.scope}"]`;
    render();
    let answer = null;
    try {
      answer = await api.write("POST", LEGACY_EXCHANGE_PATH, { selectionToken: token });
    } catch (failure) {
      if (surface.ticket !== ticket) return;
      applyLegacyOperationFailure(surface, failure, "exchange");
      render();
      return;
    }
    if (surface.ticket !== ticket) return;
    const handle = answer && typeof answer.legacyRemovalHandle === "string" ? answer.legacyRemovalHandle : "";
    surface.busy = "";
    if (handle === "") {
      surface.phase = "failed";
      surface.message = "未能取得移除句柄。";
      surface.choiceIndex = -1;
      surface.resume = "";
      render();
      return;
    }
    surface.handle = handle;
    state.focusSelector = `[data-legacy-cancel="${surface.scope}"]`;
    render();
  }

  // cancelLegacyChoice abandons the selected option. The exchange consumed the
  // selection token, so fresh options are read before another choice
  // (DASH-C-86).
  async function cancelLegacyChoice(scope) {
    const surface = legacySurface(scope);
    if (!surface || surface.choiceIndex < 0 || surface.busy) return undefined;
    surface.choiceIndex = -1;
    surface.handle = "";
    surface.requestId = "";
    surface.result = null;
    surface.resume = "";
    await readLegacySelections(surface, { showLoading: true, keepNotice: true, focus: true });
    return undefined;
  }

  // confirmLegacyRemoval submits the handle only after an explicit
  // confirmation. One confirmation keeps its original request id for retries
  // (KOSD-C-133).
  async function confirmLegacyRemoval(scope) {
    const surface = legacySurface(scope);
    if (!surface || surface.phase !== "ready" || surface.busy || surface.choiceIndex < 0 || !surface.handle) return;
    if (!surface.requestId) surface.requestId = legacyRequestId();
    await submitLegacyRequest(surface);
  }

  async function submitLegacyRequest(surface) {
    if (!surface || !surface.handle || !surface.requestId) return;
    const ticket = {};
    surface.ticket = ticket;
    surface.phase = "ready";
    surface.busy = "submit";
    surface.notice = "";
    surface.message = "";
    surface.failure = null;
    render();
    let result = null;
    try {
      result = await api.write("POST", LEGACY_REQUESTS_PATH, {
        legacyRemovalHandle: surface.handle,
        requestId: surface.requestId,
      });
    } catch (failure) {
      if (surface.ticket !== ticket) return;
      applyLegacyOperationFailure(surface, failure, "submit");
      render();
      return;
    }
    if (surface.ticket !== ticket) return;
    surface.busy = "";
    applyLegacyResult(surface, result);
  }

  // applyLegacyResult interprets one result object the trusted entry answered.
  // Only `succeeded` reports the item removed; `accepted` and any unrecognised
  // state keep reading the original request id (KOSD-C-134).
  function applyLegacyResult(surface, result) {
    if (!result || typeof result !== "object") {
      surface.phase = "failed";
      surface.busy = "";
      surface.message = "移除结果无效。";
      render();
      return;
    }
    const stateName = typeof result.state === "string" ? result.state : "";
    if (stateName === "succeeded") {
      finishLegacySuccess(surface);
      return;
    }
    if (stateName === "failed") {
      const failure = legacyTerminalFailed(result);
      surface.phase = "removed";
      surface.message = failure.message;
      surface.busy = "";
      surface.choiceIndex = -1;
      surface.handle = "";
      surface.requestId = "";
      surface.result = null;
      surface.resume = "";
      state.focusSelector = `[data-legacy-retry="${surface.scope}"]`;
      render();
      return;
    }
    surface.result = result;
    surface.phase = "ready";
    surface.busy = "result";
    surface.resume = "";
    render();
    scheduleLegacyPoll(surface);
  }

  function finishLegacySuccess(surface) {
    clearLegacyPoll();
    surface.handle = "";
    surface.requestId = "";
    surface.result = null;
    surface.busy = "";
    surface.choiceIndex = -1;
    surface.resume = "";
    surface.notice = "succeeded";
    surface.expanded = false;
    surface.message = "";
    if (surface.scope === "target") {
      void finishTargetLegacySuccess(surface);
      return;
    }
    surface.selections = [];
    state.focusSelector = `[data-legacy-toggle="desktop"]`;
    void readLegacySelections(surface, { showLoading: false, keepNotice: true, focus: true });
  }

  // applyLegacyOperationFailure maps one refusal to the recovery the public
  // contract assigns it (KOSD-C-135, KOSD-C-138).
  function applyLegacyOperationFailure(surface, failure, stage) {
    if (failure && failure.status === 401) {
      forgetSession();
      render();
      return;
    }
    surface.failure = failure;
    surface.busy = "";
    if (stage === "submit" && legacySubmitSideEffectsUnknown(failure)) {
      // The trusted entry may already have accepted the submission; keep the
      // original handle and request id so the browser can read back that id or
      // retry the identical request (KOSD-C-134, KOSD-C-135).
      surface.phase = "unknown";
      surface.message = "请重新读取本次请求的结果。";
      surface.resume = "submit";
      state.focusSelector = `[data-legacy-retry-result="${surface.scope}"]`;
      return;
    }
    const kind = legacyFailureKind(failure);
    const code = failure && failure.code ? failure.code : "";
    const message = legacyFailureMessage(failure, "");
    switch (kind) {
      case "unavailable":
        surface.phase = "unavailable";
        surface.message = legacyUnavailableMessage(code, failure, "快捷方式暂不可用。");
        if (code === LEGACY_ERROR.cutoverPending || code === LEGACY_ERROR.sourceUnavailable) {
          // The old options and confirmation are withdrawn; a retry only
          // re-reads the original scope.
          surface.selections = [];
          surface.choiceIndex = -1;
          surface.handle = "";
          surface.requestId = "";
          surface.result = null;
          surface.resume = "";
        } else {
          // The credential was not consumed: retry the same step with it.
          surface.resume = stage;
        }
        break;
      case "target_changed":
        surface.phase = "stale";
        surface.selections = [];
        surface.choiceIndex = -1;
        surface.handle = "";
        surface.requestId = "";
        surface.result = null;
        surface.resume = "";
        break;
      case "unknown":
        surface.phase = "unknown";
        surface.message = "请重新读取本次请求的结果。";
        surface.resume = "submit";
        break;
      case "denied":
        surface.phase = "denied";
        surface.selections = [];
        surface.choiceIndex = -1;
        surface.handle = "";
        surface.requestId = "";
        surface.result = null;
        surface.resume = "";
        break;
      default:
        surface.phase = "failed";
        surface.message = message || "移除请求失败。";
        surface.selections = [];
        surface.choiceIndex = -1;
        surface.handle = "";
        surface.requestId = "";
        surface.result = null;
        surface.resume = "";
        break;
    }
    state.focusSelector = surface.phase === "unknown"
      ? `[data-legacy-retry-result="${surface.scope}"]`
      : `[data-legacy-retry="${surface.scope}"]`;
  }

  async function retryLegacy(scope) {
    const surface = legacySurface(scope);
    if (!surface || surface.busy) return;
    if (surface.phase === "unavailable" && surface.resume === "exchange") {
      surface.phase = "ready";
      await exchangeLegacySelection(surface, surface.choiceIndex);
      return;
    }
    if (surface.phase === "unavailable" && surface.resume === "submit") {
      await retryLegacySubmit(scope);
      return;
    }
    await readLegacySelections(surface, { showLoading: true, focus: true });
  }

  async function retryLegacySubmit(scope) {
    const surface = legacySurface(scope);
    if (!surface || surface.busy || !surface.requestId || !surface.handle) return;
    surface.resume = "";
    await submitLegacyRequest(surface);
  }

  async function retryLegacyResult(scope) {
    const surface = legacySurface(scope);
    if (!surface || surface.busy || !surface.requestId) return;
    surface.resume = "";
    await readLegacyResult(surface);
  }

  async function readLegacyResult(surface) {
    if (!surface || !surface.requestId) return;
    const ticket = {};
    surface.ticket = ticket;
    surface.phase = "ready";
    surface.busy = "result";
    surface.message = "";
    render();
    let answer = null;
    try {
      answer = await api.get(legacyResultPath(surface.requestId));
    } catch (failure) {
      if (surface.ticket !== ticket) return;
      surface.busy = "";
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      const kind = legacyFailureKind(failure);
      surface.phase = "unknown";
      surface.resume = kind === "denied" ? "submit" : "result";
      surface.message = kind === "denied"
        ? "尚未读到受理记录，可按原请求重试。"
        : "请重新读取本次请求的结果。";
      render();
      return;
    }
    if (surface.ticket !== ticket) return;
    surface.busy = "";
    applyLegacyResult(surface, answer);
  }

  function scheduleLegacyPoll(surface) {
    clearLegacyPoll();
    if (!surface || surface.busy !== "result" || !surface.requestId) return;
    if (typeof setTimeout !== "function") return;
    legacyPoll = setTimeout(() => {
      legacyPoll = null;
      void pollLegacyResult(surface);
    }, legacyPollMs);
    if (legacyPoll && typeof legacyPoll.unref === "function") legacyPoll.unref();
  }

  async function pollLegacyResult(surface) {
    if (!surface || legacySurface(surface.scope) !== surface) return;
    if (surface.busy !== "result" || !surface.requestId) return;
    await readLegacyResult(surface);
  }

  function preflightApplication(preflight) {
    const plan = preflight && preflight.answer && preflight.answer.plan && typeof preflight.answer.plan === "object"
      ? preflight.answer.plan
      : {};
    const uid = preflight && typeof preflight.uid === "string" ? preflight.uid : "";
    const resourceVersion = typeof plan.resourceVersion === "string" ? plan.resourceVersion : "";
    if (uid === "" || resourceVersion === "") return null;
    const identity = preflight && preflight.identity ? preflight.identity : {};
    return {
      uid,
      resourceVersion,
      namespace: typeof identity.namespace === "string" ? identity.namespace : "",
      name: typeof identity.name === "string" ? identity.name : "",
    };
  }

  // probePreflightLegacy asks the trusted entry whether the session has its
  // own approved legacy items for the blocked instance; only then does the
  // preflight offer 「管理本人的快捷方式」 (DASH-C-84, DASH-C-88).
  async function probePreflightLegacy(preflight) {
    if (!preflight || preflight.kind !== "uninstall" || !canRemoveLegacy()) return;
    if (!uninstallHasLegacyBlocker(preflight.answer)) return;
    const ticket = {};
    preflight.legacyTicket = ticket;
    preflight.legacy = { phase: "loading", selections: [], message: "", failure: null };
    render();
    if (!preflight.uid) {
      const uid = await readPreflightUID(preflight, sessionEpoch);
      if (preflight.legacyTicket !== ticket || state.preflight !== preflight) {
        if (!state.session) render();
        return;
      }
      if (!uid.ok || !uid.uid) {
        preflight.legacy = {
          phase: "failed",
          selections: [],
          message: legacyFailureMessage(uid.failure, "无法核对实例身份，暂时不能管理本人快捷方式。"),
          failure: uid.failure || null,
        };
        render();
        return;
      }
      preflight.uid = uid.uid;
    }
    const application = preflightApplication(preflight);
    if (!application) {
      preflight.legacy = {
        phase: "failed",
        selections: [],
        message: "无法核对实例身份，暂时不能管理本人快捷方式。",
        failure: null,
      };
      render();
      return;
    }
    let answer = null;
    try {
      answer = await api.write("POST", LEGACY_SELECTIONS_PATH, legacyBody(application));
    } catch (failure) {
      if (preflight.legacyTicket !== ticket || state.preflight !== preflight) return;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      const kind = legacyFailureKind(failure);
      preflight.legacy = {
        phase: kind === "unavailable" ? "unavailable" : "failed",
        selections: [],
        message: legacyFailureMessage(failure, "无法读取快捷方式来源。"),
        failure,
      };
      render();
      return;
    }
    if (preflight.legacyTicket !== ticket || state.preflight !== preflight) return;
    preflight.legacy = { phase: "ready", selections: legacySelectionsOf(answer), message: "", failure: null };
    render();
  }

  async function retryLegacyProbe(scope, rowKey = "") {
    if (scope === "preflight") {
      await probePreflightLegacy(state.preflight);
      return;
    }
    const probe = rowKey ? state.blockedLegacy[rowKey] : null;
    if (!probe || !probe.identity) return;
    await probeOutcomeLegacy(rowKey, probe.identity, probe.rowUid || "");
  }

  // syncBlockedOutcomeProbes checks each blocked uninstall row once and keeps
  // the probe results for the rows the page still lists (DASH-C-84).
  function syncBlockedOutcomeProbes(page) {
    if (!page || page.id !== "app-center") return;
    const rows = [];
    const items = Array.isArray(page.items) ? page.items : [];
    for (const item of items) {
      if (!item) continue;
      const list = Array.isArray(item.rows) ? item.rows : [];
      list.forEach((row, index) => {
        const value = row && row.value && typeof row.value === "object" && !Array.isArray(row.value) ? row.value : {};
        const uninstall = value.uninstall && typeof value.uninstall === "object" ? value.uninstall : null;
        if (!uninstall || !uninstallOutcomeBlocked(value).blocked) return;
        const name = typeof value.name === "string" ? value.name : "";
        const namespace = typeof value.namespace === "string" ? value.namespace : "";
        if (name === "" || namespace === "") return;
        rows.push({
          rowKey: `row:${item.id}:${index}`,
          identity: { name, namespace },
          rowUid: typeof value.uid === "string" ? value.uid : "",
        });
      });
    }
    const kept = {};
    for (const row of rows) {
      if (state.blockedLegacy[row.rowKey]) kept[row.rowKey] = state.blockedLegacy[row.rowKey];
    }
    state.blockedLegacy = kept;
    if (!canRemoveLegacy()) return;
    for (const row of rows) {
      const existing = kept[row.rowKey];
      if (existing && existing.phase === "loading") continue;
      if (existing && existing.rowUid === row.rowUid) continue;
      void probeOutcomeLegacy(row.rowKey, row.identity, row.rowUid);
    }
  }

  async function probeOutcomeLegacy(rowKey, identity, rowUid = "") {
    if (!canRemoveLegacy() || !rowKey || !identity) return;
    const probe = {
      phase: "loading",
      selections: [],
      message: "",
      failure: null,
      identity: { name: identity.name, namespace: identity.namespace },
      rowUid,
      application: null,
    };
    state.blockedLegacy = { ...state.blockedLegacy, [rowKey]: probe };
    render();
    let application = null;
    try {
      application = await readLegacyApplication(identity);
    } catch (failure) {
      if (state.blockedLegacy[rowKey] !== probe) return;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      state.blockedLegacy = {
        ...state.blockedLegacy,
        [rowKey]: { ...probe, phase: "failed", message: legacyFailureMessage(failure, "无法核对本人可移除的快捷方式。") },
      };
      render();
      return;
    }
    if (state.blockedLegacy[rowKey] !== probe) return;
    if (!application) {
      state.blockedLegacy = {
        ...state.blockedLegacy,
        [rowKey]: { ...probe, phase: "failed", message: "无法核对实例身份，暂时不能管理本人快捷方式。" },
      };
      render();
      return;
    }
    let answer = null;
    try {
      answer = await api.write("POST", LEGACY_SELECTIONS_PATH, legacyBody(application));
    } catch (failure) {
      if (state.blockedLegacy[rowKey] !== probe) return;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      const kind = legacyFailureKind(failure);
      state.blockedLegacy = {
        ...state.blockedLegacy,
        [rowKey]: {
          ...probe,
          application,
          phase: kind === "unavailable" ? "unavailable" : "failed",
          message: legacyFailureMessage(failure, "无法读取快捷方式来源。"),
          failure,
        },
      };
      render();
      return;
    }
    if (state.blockedLegacy[rowKey] !== probe) return;
    state.blockedLegacy = {
      ...state.blockedLegacy,
      [rowKey]: { ...probe, application, phase: "ready", selections: legacySelectionsOf(answer) },
    };
    render();
  }

  function openLegacyTarget(source, rowKey = "") {
    if (source === "preflight") {
      const preflight = state.preflight;
      if (!preflight || !preflight.legacy || preflight.legacy.phase !== "ready") return undefined;
      if (!preflight.legacy.selections.length) return undefined;
      const surface = newLegacyPanel({
        scope: "target",
        application: preflightApplication(preflight),
        identity: preflight.identity,
        source: "preflight",
        key: preflight.key,
        backLabel: "返回卸载预检",
      });
      surface.phase = "ready";
      surface.selections = preflight.legacy.selections.slice();
      preflight.legacyOpen = true;
      state.targetLegacy = surface;
      state.focusSelector = `[data-legacy-choice="target"][data-legacy-index="0"]`;
      render();
      return undefined;
    }
    if (source === "outcome") {
      const probe = rowKey ? state.blockedLegacy[rowKey] : null;
      if (!probe || probe.phase !== "ready" || !probe.selections.length) return undefined;
      const surface = newLegacyPanel({
        scope: "target",
        application: probe.application,
        identity: probe.identity,
        rowUid: probe.rowUid || "",
        source: "outcome",
        key: rowKey,
        backLabel: "返回卸载进度",
      });
      surface.phase = "ready";
      surface.selections = probe.selections.slice();
      state.targetLegacy = surface;
      state.focusSelector = `[data-legacy-choice="target"][data-legacy-index="0"]`;
      render();
      return undefined;
    }
    return undefined;
  }

  async function closeLegacyTarget() {
    const surface = state.targetLegacy;
    if (!surface || surface.busy) return;
    const { source, key } = surface;
    state.targetLegacy = null;
    clearLegacyPoll();
    if (source === "outcome") {
      // The probe's selection tokens were bound to the opened panel. Drop the
      // cached probe so the page refresh issues a fresh selection read instead
      // of reopening with a possibly consumed token (DASH-C-84, KOSD-C-128).
      const remaining = { ...state.blockedLegacy };
      delete remaining[key];
      state.blockedLegacy = remaining;
    }
    if (source === "preflight" && state.preflight && state.preflight.key === key) {
      state.preflight.legacyOpen = false;
      state.focusSelector = `[data-legacy-open="preflight"]`;
      render();
      await loadPreflight(state.preflight);
      return;
    }
    render();
    if (state.pageId) await refresh(state.pageId);
  }

  async function finishTargetLegacySuccess(surface) {
    const { source, key } = surface;
    clearLegacyPoll();
    if (source === "preflight" && state.preflight && state.preflight.key === key) {
      const preflight = state.preflight;
      preflight.legacyOpen = false;
      preflight.successNotice = "已移除所选快捷方式。";
      state.targetLegacy = null;
      render();
      await loadPreflight(preflight);
      return;
    }
    state.targetLegacy = null;
    state.uninstallNotice = {
      ...state.uninstallNotice,
      [key]: { message: "已移除所选快捷方式。", rowUid: surface.rowUid || "" },
    };
    const remaining = { ...state.blockedLegacy };
    delete remaining[key];
    state.blockedLegacy = remaining;
    render();
    if (state.pageId) await refresh(state.pageId);
  }

  // confirmPreflight submits the confirmed plan through the page action the
  // projection declared: rollback travels as an action request naming both
  // digests, uninstall as the addressed application delete carrying the
  // resourceVersion as If-Match (APPSTORE-C-84, KOSD-C-120, KOSD-C-122).
  async function confirmPreflight(key) {
    const epoch = sessionEpoch;
    const page = state.page;
    const preflight = state.preflight;
    if (!page || !preflight || preflight.key !== key) return;
    if (preflight.pending || preflight.confirming || preflight.accepted) return;
    const answer = preflight.answer;
    if (!answer || answer.refusal) return;
    if (!preflight.provenance || preflight.provenance.state !== "ready") {
      preflight.confirmFailure = preflight.provenance && preflight.provenance.failure
        ? preflight.provenance.failure
        : refusal("结果归属依据尚未就绪，请稍候");
      render();
      return;
    }
    const currentRow = preflightRow(page, preflight);
    if (!currentRow) {
      preflight.confirmFailure = refusal("该实例已不在当前列表或已失效，请重新预检");
      render();
      return;
    }
    if (!currentRow.row || !currentRow.row.writable) {
      const reason = currentRow.row && currentRow.row.reason ? currentRow.row.reason : "当前会话无权修改该目标";
      preflight.confirmFailure = refusal(reason);
      render();
      return;
    }
    const actionId = preflight.kind === "rollback" ? "rollback" : preflight.kind === "uninstall" ? "uninstall" : "";
    const action = (page.actions || []).find((candidate) => candidate && candidate.id === actionId);
    let request = null;
    try {
      if (!action || !action.entry || !action.entry.path) throw refusal("页面没有声明该动作");
      request = preflightRequest(preflight, action);
    } catch (failure) {
      preflight.confirmFailure = failure;
      render();
      return;
    }
    preflight.confirming = true;
    preflight.confirmFailure = null;
    state.error = null;
    render();
    try {
      const result = await api.write(request.method, request.path, request.body, request.headers);
      if (state.preflight !== preflight || sessionEpoch !== epoch) return;
      if (!result || result.accepted !== true) {
        preflight.confirming = false;
        preflight.confirmFailure = refusal("控制面未受理该操作");
        render();
        return;
      }
      if (result.application && typeof result.application.uid === "string" && result.application.uid) {
        preflight.uid = result.application.uid;
      }
      preflight.result = null;
      preflight.accepted = { idempotent: Boolean(result.idempotent), ref: result.ref || null };
      state.answer = { actionId: key, idempotent: Boolean(result.idempotent), ref: result.ref || null };
    } catch (failure) {
      if (sessionEpoch !== epoch || state.preflight !== preflight) return;
      preflight.confirming = false;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      preflight.confirmFailure = failure;
      render();
      return;
    }
    preflight.confirming = false;
    render();
    await refresh(page.id);
    schedulePreflightResultPoll(preflight);
  }

  // attributableRecord picks one new record carrying the instance UID read
  // before confirmation and absent from the baseline, preferring the
  // lifecycle terminal state over accepted regardless of same-time ordering.
  // A same-name predecessor's record, or an earlier record of this instance,
  // can never be shown as this result or stop the result read (KOSD-C-123).
  function attributableRecord(preflight, answer) {
    const baseline = preflight.baseline;
    const uid = preflight.uid;
    if (!baseline || !uid) return null;
    const kind = preflight.kind === "rollback" ? "userRollback" : "uninstall";
    const items = answer && Array.isArray(answer.items) ? answer.items : [];
    const terminal = [];
    let accepted = null;
    for (const item of items) {
      if (!item || item.kind !== kind || item.instanceUID !== uid) continue;
      if (typeof item.id !== "string" || item.id === "" || baseline.has(item.id)) continue;
      if (item.instance) {
        if (item.instance.name !== preflight.identity.name || item.instance.namespace !== preflight.identity.namespace) continue;
      }
      if (item.state === "ready" || item.state === "failed") terminal.push(item);
      else if (item.state === "accepted") accepted = item;
    }
    if (terminal.length === 0) return accepted;
    return terminal.find((item) => item.state === "failed") || terminal[terminal.length - 1];
  }

  // readPreflightResult reads the instance's change history after the row left
  // the installed list, so the same session reads the terminal result instead
  // of inferring success from an empty list (APPSTORE-C-84, KOSD-C-123).
  async function readPreflightResult(preflight) {
    const epoch = sessionEpoch;
    const path = changesPath(preflight.identity.name, preflight.identity.namespace);
    if (path === "") return;
    const ticket = {};
    preflight.result = { ticket, pending: true, answer: null, failure: null };
    render();
    try {
      const answer = await api.get(path);
      if (state.preflight !== preflight || preflight.result.ticket !== ticket || sessionEpoch !== epoch) return;
      const record = attributableRecord(preflight, answer);
      preflight.result = {
        ticket,
        pending: false,
        answer,
        record,
        rowPresent: Boolean(preflightRow(state.page, preflight)),
        kind: preflight.kind,
        failure: null,
      };
    } catch (failure) {
      if (sessionEpoch !== epoch || state.preflight !== preflight || preflight.result.ticket !== ticket) return;
      if (failure && failure.status === 401) {
        forgetSession();
        render();
        return;
      }
      preflight.result = { ticket, pending: false, answer: null, failure };
    }
    render();
  }

  // clearPreflightPoll stops the accepted preflight's next result read.
  function clearPreflightPoll() {
    if (preflightPoll !== null) {
      clearTimeout(preflightPoll);
      preflightPoll = null;
    }
  }

  // schedulePreflightResultPoll keeps an accepted preflight reading until its
  // own terminal result, even when no browser event or page refresh arrives
  // (KOSD-C-123).
  function schedulePreflightResultPoll(preflight) {
    if (!preflight || state.preflight !== preflight || !preflight.accepted) return;
    clearPreflightPoll();
    preflightPoll = setTimeout(() => {
      preflightPoll = null;
      void pollPreflightResult(preflight);
    }, preflightPollMs);
    if (preflightPoll && typeof preflightPoll.unref === "function") preflightPoll.unref();
  }

  async function pollPreflightResult(preflight) {
    if (state.preflight !== preflight || !preflight.accepted) return;
    if (preflight.result && preflight.result.pending) {
      schedulePreflightResultPoll(preflight);
      return;
    }
    if (preflight.result && preflight.result.failure) return;
    if (preflightResultTerminal(preflight.result)) return;
    const pageId = preflight.pageId;
    if (state.pageId !== pageId) return;
    await refresh(pageId, { sync: false });
    if (state.preflight !== preflight || !preflight.accepted) return;
    await readPreflightResult(preflight);
    if (state.preflight === preflight && preflight.accepted && !preflightResultTerminal(preflight.result)) {
      schedulePreflightResultPoll(preflight);
    }
  }

  // retryPreflightProvenance retries a failed UID or baseline read for the same
  // plan without sending the preflight or confirmation again (KOSD-C-123).
  function retryPreflightProvenance(key) {
    const preflight = state.preflight;
    if (!preflight || preflight.key !== key || preflight.accepted) return undefined;
    if (!preflight.provenance || preflight.provenance.state !== "failed") return undefined;
    return loadPreflightProvenance(preflight);
  }

  // retryPreflightResult retries a record read at the reader's request, so a
  // failing source is shown with its reason and is not hammered automatically.
  function retryPreflightResult(key) {
    const preflight = state.preflight;
    if (!preflight || preflight.key !== key || !preflight.accepted) return undefined;
    if (preflight.result && preflight.result.pending) return undefined;
    preflight.result = null;
    render();
    const read = readPreflightResult(preflight);
    void read.then(() => {
      if (state.preflight === preflight && preflight.accepted && !preflightResultTerminal(preflight.result)) {
        schedulePreflightResultPoll(preflight);
      }
    });
    return read;
  }

  // preflightResultTerminal reports whether the record read already holds the
  // one result that belongs to this confirmation (KOSD-C-123).
  function preflightResultTerminal(result) {
    const record = result && result.record;
    if (!record) return false;
    if (record.state === "failed") return true;
    if (record.state !== "ready") return false;
    return !(result.kind === "uninstall" && result.rowPresent);
  }

  // syncPreflightResult reads the terminal record after an accepted preflight,
  // even while the refreshed page still lists the old row, and re-reads a
  // non-terminal record when the page refreshes (KOSD-C-123). A failed read
  // keeps its reason and retry.
  async function syncPreflightResult() {
    const preflight = state.preflight;
    if (!preflight || !preflight.accepted) return;
    if (preflight.result && preflight.result.pending) return;
    if (preflight.result && preflight.result.failure) return;
    if (preflightResultTerminal(preflight.result)) return;
    await readPreflightResult(preflight);
  }

  // preflightRequest builds the confirmation the selected plan and the page
  // action describe. A plan that lost the pair a confirmation binds never
  // reaches the network.
  function preflightRequest(preflight, action) {
    const answer = preflight.answer || {};
    const plan = answer.plan && typeof answer.plan === "object" ? answer.plan : {};
    if (preflight.kind === "rollback") {
      const target = plan.target && typeof plan.target === "object" ? plan.target : {};
      if (!target.renderDigest || !plan.baseline) throw refusal("回滚预检缺少目标摘要或生效摘要，请重新预检");
      const kind = answer.application && typeof answer.application.kind === "string" && answer.application.kind
        ? answer.application.kind
        : "Application";
      return {
        method: action.entry.method || "POST",
        path: fillPath(action.entry.path, {}),
        body: {
          kind,
          namespace: preflight.identity.namespace,
          name: preflight.identity.name,
          action: "rollback",
          targetDigest: target.renderDigest,
          baselineDigest: plan.baseline,
        },
        headers: {},
      };
    }
    if (preflight.kind === "uninstall") {
      if (typeof plan.resourceVersion !== "string" || plan.resourceVersion === "") {
        throw refusal("卸载预检缺少对象版本，请重新预检");
      }
      if (preflight.identity.name === "") throw refusal("卸载预检缺少实例名称，请重新预检");
      return {
        method: action.entry.method || "DELETE",
        path: uninstallPath(action.entry.path, preflight.identity),
        body: undefined,
        headers: { "If-Match": plan.resourceVersion },
      };
    }
    throw refusal("未知的预检动作");
  }

  // uninstallPath names the instance the page action's collection route
  // addresses. A route that already carries placeholders is filled, and the
  // namespace travels as the query parameter the resource route reads.
  function uninstallPath(template, { name = "", namespace = "" } = {}) {
    const base = String(template || "");
    let path = base;
    if (base.includes("{name}") || base.includes("{namespace}")) {
      path = fillPath(base, { name, namespace });
    } else {
      const mark = base.indexOf("?");
      const collection = mark < 0 ? base : base.slice(0, mark);
      const query = mark < 0 ? "" : base.slice(mark);
      path = `${collection.replace(/\/$/, "")}/${encodeURIComponent(name)}${query}`;
    }
    if (!path.includes("namespace=")) {
      path += `${path.includes("?") ? "&" : "?"}namespace=${encodeURIComponent(namespace)}`;
    }
    return path;
  }

  // retry repeats the step that failed: the session, the surfaces or the page.
  function retry() {
    if (!state.session) return start();
    if (!state.pageId) return refreshSurfaces();
    return navigate(state.pageId);
  }

  // handleClick maps one click to an action: a navigation entry, a page action,
  // a launch, a surface command or a shell command. It returns the promise the
  // action settles with.
  function handleClick(event) {
    // A click lands on the element under the pointer: an icon, a glyph, or a
    // text span inside the entry button. Resolve the entry once, so every
    // panel remembers the node that can be found again after a render.
    const trigger = panelEntry(event.target);
    const legacyToggle = closest(event.target, "data-legacy-toggle");
    if (legacyToggle) return toggleLegacyPanel(legacyToggle.getAttribute("data-legacy-toggle") || "");
    const legacyChoice = closest(event.target, "data-legacy-choice");
    if (legacyChoice) {
      const rawIndex = legacyChoice.getAttribute("data-legacy-index");
      return chooseLegacyOption(
        legacyChoice.getAttribute("data-legacy-choice") || "",
        rawIndex === null || rawIndex === "" ? NaN : Number(rawIndex),
      );
    }
    const legacyCancel = closest(event.target, "data-legacy-cancel");
    if (legacyCancel) return cancelLegacyChoice(legacyCancel.getAttribute("data-legacy-cancel") || "");
    const legacyConfirm = closest(event.target, "data-legacy-confirm");
    if (legacyConfirm) return confirmLegacyRemoval(legacyConfirm.getAttribute("data-legacy-confirm") || "");
    const legacyRetry = closest(event.target, "data-legacy-retry");
    if (legacyRetry) return retryLegacy(legacyRetry.getAttribute("data-legacy-retry") || "");
    const legacyRetryResult = closest(event.target, "data-legacy-retry-result");
    if (legacyRetryResult) return retryLegacyResult(legacyRetryResult.getAttribute("data-legacy-retry-result") || "");
    const legacyResubmit = closest(event.target, "data-legacy-resubmit");
    if (legacyResubmit) return retryLegacySubmit(legacyResubmit.getAttribute("data-legacy-resubmit") || "");
    const legacyOpen = closest(event.target, "data-legacy-open");
    if (legacyOpen) {
      return openLegacyTarget(
        legacyOpen.getAttribute("data-legacy-open") || "",
        legacyOpen.getAttribute("data-legacy-row") || "",
      );
    }
    const legacyBack = closest(event.target, "data-legacy-back");
    if (legacyBack) return closeLegacyTarget();
    if (state.terminal && state.terminal.active && state.terminal.kind === "terminal") {
      const terminalAction = terminal.click(event.target);
      if (terminalAction !== undefined) return terminalAction;
    }
    const legacyProbeRetry = closest(event.target, "data-legacy-probe-retry");
    if (legacyProbeRetry) {
      return retryLegacyProbe(
        legacyProbeRetry.getAttribute("data-legacy-probe-retry") || "",
        legacyProbeRetry.getAttribute("data-legacy-row") || "",
      );
    }
    const navigation = closest(event.target, "data-nav");
    if (navigation) {
      return navigate(navigation.getAttribute("data-nav"));
    }
    const preflight = closest(event.target, "data-row-preflight");
    if (preflight) {
      const rowKey = preflight.getAttribute("data-preflight-row") || "";
      const row = rowAt(state.page, rowKey);
      return openPreflight({
        kind: preflight.getAttribute("data-row-preflight") || "",
        rowKey,
        itemId: row ? row.item.id : "",
        path: preflight.getAttribute("data-row-path") || "",
        name: preflight.getAttribute("data-name") || "",
        namespace: preflight.getAttribute("data-namespace") || "",
        value: row ? row.value : {},
      });
    }
    const confirm = closest(event.target, "data-preflight-confirm");
    if (confirm) return confirmPreflight(confirm.getAttribute("data-preflight-confirm") || "");
    const cancel = closest(event.target, "data-preflight-cancel");
    if (cancel) return cancelPreflight(cancel.getAttribute("data-preflight-cancel") || "");
    const preflightRetry = closest(event.target, "data-preflight-retry");
    const preflightResultRetry = closest(event.target, "data-preflight-result-retry");
    const preflightProvenanceRetry = closest(event.target, "data-preflight-provenance-retry");
    if (preflightProvenanceRetry) {
      return retryPreflightProvenance(preflightProvenanceRetry.getAttribute("data-preflight-provenance-retry") || "");
    }
    if (preflightResultRetry) return retryPreflightResult(preflightResultRetry.getAttribute("data-preflight-result-retry") || "");
    if (preflightRetry) return retryPreflight(preflightRetry.getAttribute("data-preflight-retry") || "");
    const installConfirm = closest(event.target, "data-install-confirm");
    if (installConfirm) return confirmInstall(installConfirm.getAttribute("data-install-confirm") || "");
    const installEdit = closest(event.target, "data-install-edit");
    if (installEdit) return editInstall(installEdit.getAttribute("data-install-edit") || "");
    const installCancel = closest(event.target, "data-install-cancel");
    if (installCancel) return cancelInstall(installCancel.getAttribute("data-install-cancel") || "");
    const installClose = closest(event.target, "data-install-close");
    if (installClose) return closeInstall(installClose.getAttribute("data-install-close") || "");
    const installRetryPreflight = closest(event.target, "data-install-retry-preflight");
    if (installRetryPreflight) return retryPreflightInstall(installRetryPreflight.getAttribute("data-install-retry-preflight") || "");
    const installRetryRead = closest(event.target, "data-install-retry-read");
    if (installRetryRead) return retryInstallRead(installRetryRead.getAttribute("data-install-retry-read") || "");
    const action = closest(event.target, "data-action-id");
    if (action) {
      return submitAction(action.getAttribute("data-action-id"), {
        name: action.getAttribute("data-name") || "",
        namespace: action.getAttribute("data-namespace") || "",
      });
    }
    const rowEntry = closest(event.target, "data-row-path");
    if (rowEntry) {
      return submitRowEntry(
        {
          method: rowEntry.getAttribute("data-row-method") || "",
          path: rowEntry.getAttribute("data-row-path") || "",
        },
        {
          name: rowEntry.getAttribute("data-name") || "",
          namespace: rowEntry.getAttribute("data-namespace") || "",
        },
        rowEntry.getAttribute("data-row-key") || "",
      );
    }
    const history = closest(event.target, "data-changes");
    if (history) {
      return readChanges(
        history.getAttribute("data-changes") || "",
        history.getAttribute("data-name") || "",
        history.getAttribute("data-namespace") || "",
      );
    }
    const opener = closest(event.target, "data-open-app");
    if (opener) {
      return launch(opener.getAttribute("data-open-app"));
    }
    const command = closest(event.target, "data-command");
    if (command) {
      return runCommand(command, trigger || event.target);
    }
    const windowNode = closest(event.target, "data-window");
    if (windowNode && layer) {
      return focusWindow(windowNode.getAttribute("data-window"));
    }
    const named = closest(event.target, "data-action");
    if (!named) return undefined;
    switch (named.getAttribute("data-action")) {
      case "logout":
        return logout();
      case "retry":
        return retry();
      case "launcher":
        toggleLauncher(trigger || event.target);
        return undefined;
      case "search":
        openLauncher(trigger || event.target, { search: true });
        return undefined;
      case "launcher-close":
        closeLauncher();
        return undefined;
      default:
        return undefined;
    }
  }

  // runCommand runs one dock, taskbar or launcher command. Every command maps
  // either to the preference domain, a window operation or a shell surface
  // (DASH-C-27, DASH-C-30, DASH-C-77).
  function runCommand(element, trigger = null) {
    const name = element.getAttribute("data-command");
    const appId = element.getAttribute("data-app");
    switch (name) {
      case "menu-close":
        state.dockMenu = null;
        render();
        return undefined;
      case "open":
        return launch(appId);
      case "pin":
        return setPinned(appId, true);
      case "unpin":
        return setPinned(appId, false);
      case "position":
        return setDockPosition(element.getAttribute("data-position"));
      case "autohide":
        return setAutoHide(!(state.dock && state.dock.autoHide));
      case "close-windows":
        return closeAppWindows(appId);
      case "launcher-sort":
        return setLauncherSort(element.getAttribute("data-sort"));
      case "window-close":
        return closeWindow(element.getAttribute("data-window"));
      case "window-minimize":
      case "window-maximize":
      case "window-fullscreen":
      case "window-restore":
        return transition(element.getAttribute("data-window"), name);
      case "window-snap":
        return transition(element.getAttribute("data-window"), name, element.getAttribute("data-edge"));
      case "window-focus":
        return focusWindow(element.getAttribute("data-window"));
      case "window-pin":
        return togglePin(element.getAttribute("data-window"));
      case "window-restart":
        return restartWindow(element.getAttribute("data-window"));
      case "workspace":
        return switchWorkspace(element.getAttribute("data-workspace"));
      case "workspace-create":
        return createWorkspace();
      case "show-desktop":
        return toggleDesktop();
      case "tray":
        return openTray(trigger);
      case "tray-close":
        return closeTray();
      case "theme":
        return setTheme(element.getAttribute("data-theme"));
      case "desktop":
        return navigate(DESKTOP_PAGE_ID);
      default:
        return undefined;
    }
  }

  // updateInstallDraft keeps typed catalogue values across unrelated page
  // refreshes without re-rendering the form the user is editing.
  function updateInstallDraft(event) {
    const target = event && event.target ? event.target : null;
    if (!target || typeof target.getAttribute !== "function" || typeof target.closest !== "function") return false;
    const form = target.closest("[data-install-form]");
    if (!form) return false;
    const page = state.page;
    if (!page) return false;
    const key = form.getAttribute("data-install-form") || "";
    const found = findCatalogueEntry(page, key);
    if (!found) return false;
    let install = state.install;
    if (!install || install.pageId !== page.id || install.key !== key || install.stage !== "form") {
      install = newFormInstall(page, key, found.entry);
      state.install = install;
    }
    const meta = target.getAttribute("data-install-meta");
    if (meta === "name") {
      install.draft.name = String(target.value ?? "");
      delete install.errors.$name;
      return true;
    }
    if (meta === "namespace") {
      install.draft.namespace = String(target.value ?? "");
      delete install.errors.$namespace;
      return true;
    }
    const field = target.getAttribute("data-install-field");
    if (!field) return false;
    const isSwitch = target.getAttribute("data-install-control") === "switch" || target.type === "checkbox";
    install.draft.fields[field] = isSwitch ? Boolean(target.checked) : String(target.value ?? "");
    delete install.errors[field];
    return true;
  }

  function handleInput(event) {
    updateInstallDraft(event);
    return undefined;
  }

  // submitTerminalForm sends the text typed into the built-in terminal
  // control's own form; the shell's other forms keep their own handling.
  function submitTerminalForm(form) {
    if (!state.terminal || !state.terminal.active || state.terminal.kind !== "terminal") return;
    const input = form && typeof form.querySelector === "function" ? form.querySelector("[data-terminal-input]") : null;
    if (!input) return;
    const value = input.value === undefined ? "" : input.value;
    if (!terminal.submitInput(value)) return;
    const current = root && typeof root.querySelector === "function" ? root.querySelector("[data-terminal-input]") : input;
    if (current) current.value = "";
    else input.value = "";
  }

  // handleChange maps one select to its command: moving a window into another
  // workspace is the only choice the desktop offers as a list (DASH-C-74).
  function handleChange(event) {
    if (updateInstallDraft(event)) return undefined;
    const control = closest(event.target, "data-window-workspace");
    if (!control) return undefined;
    const workspace = event.target && typeof event.target.value === "string" ? event.target.value : "";
    return moveWindow(control.getAttribute("data-window-workspace"), workspace);
  }

  // handleContextMenu opens the dock menu for one entry or for the dock itself.
  function handleContextMenu(event) {
    const item = closest(event.target, "data-dock-app");
    if (item) {
      if (typeof event.preventDefault === "function") event.preventDefault();
      state.dockMenu = { kind: "app", appId: item.getAttribute("data-dock-app") };
      render();
      return true;
    }
    const dock = closest(event.target, "data-dock");
    if (dock) {
      if (typeof event.preventDefault === "function") event.preventDefault();
      state.dockMenu = { kind: "dock" };
      render();
      return true;
    }
    return false;
  }

  // openStream follows the event stream, so the notification centre shows what
  // the object route answers and says so when the read stops (KOSD-C-13). Read
  // state is a control-plane projection (DASH-C-27), so a delivered read
  // refreshes the page rather than being merged with a guessed flag.
  function openStream() {
    if (closeStream) return;
    closeStream = subscribeStream("/api/v1/stream", {
      EventSource,
      onEvents: () => {
        void refreshSurfaces();
      },
      onStale: (notice) => markNotificationsStale(notice),
    });
  }

  // refresh re-reads a page the shell already shows, without clearing it; a
  // page whose read is refused reports the refusal and drops the projection it
  // can no longer show.
  async function refresh(pageId, { sync = true } = {}) {
    if (!state.session || state.pageId !== pageId) return;
    const epoch = sessionEpoch;
    let invalidated = false;
    try {
      const page = await readPage(pageId);
      if (state.pageId !== pageId || sessionEpoch !== epoch) return;
      state.page = page;
      state.error = null;
    } catch (failure) {
      if (sessionEpoch !== epoch) return;
      if (failure && failure.status === 401) {
        forgetSession();
        invalidated = true;
      } else {
        state.error = failure;
        if (failure && failure.code === "page_not_found") state.page = null;
      }
    }
    if (!invalidated && state.session) terminal.adopt(state.page, state.session.role || "");
    if (!invalidated && sessionEpoch !== epoch) return;
    render();
    if (!invalidated && state.page) syncBlockedOutcomeProbes(state.page);
    if (!invalidated && sync) {
      syncInstallResult();
      await syncPreflightResult();
    }
  }

  // markNotificationsStale keeps the last observation and says why it may be
  // old, instead of showing the history as empty (KOSD-C-64).
  function markNotificationsStale(notice) {
    const reason = notice && notice.reason ? notice.reason : "事件流已断开";
    if (state.page && state.page.id === DESKTOP_PAGE_ID) {
      state.page = {
        ...state.page,
        items: (state.page.items || []).map((item) =>
          item.id === NOTIFICATIONS_ITEM ? { ...item, stale: true, reason } : item,
        ),
      };
    }
    if (state.trayOpen && state.trayCenter) {
      state.trayCenter = { ...state.trayCenter, stale: true, reason };
    }
    render();
  }

  return {
    start,
    navigate,
    login,
    changePassword,
    logout,
    preflightInstall,
    submitInstallForm,
    confirmInstall,
    editInstall,
    cancelInstall,
    closeInstall,
    retryPreflightInstall,
    retryInstallRead,
    submitAction,
    retry,
    handleClick,
    handleChange,
    handleInput,
    handleContextMenu,
    launch,
    closeWindow,
    addressChanged,
    searchLauncher,
    closeOverlays,
    submitTerminalForm,
    state,
  };
}

// originOf reads the origin of one document address; an address that does not
// parse names no console origin.
function originOf(location) {
  if (!location || typeof location.origin !== "string") return "";
  return location.origin;
}

// deepLinkPathOf names the application path the address carries. The shell's
// own routes and static files are not deep links; every other document path is
// offered to the installed applications' declarations (DASH-C-30).
export function deepLinkPathOf(location) {
  const pathname = location && typeof location.pathname === "string" ? location.pathname : "";
  if (pathname === "" || pathname === "/" || pathname === "/index.html") return "";
  if (/\.[a-z0-9]+$/i.test(pathname)) return "";
  return pathname;
}

// changesPath names the per-instance history read (APPSTORE-C-84). The row's
// own namespace and name address it, so the read never depends on the row's
// write links or the page's actions; an identity the row lacks names no read.
export function changesPath(name, namespace) {
  if (!name || !namespace) return "";
  return `/api/v1/instances/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/changes`;
}

// fillPath fills the object reference an action declares. A path that still
// names a placeholder is refused rather than sent half-built.
export function fillPath(path, { name = "", namespace = "" } = {}) {
  const template = String(path);
  const empty = (template.includes("{name}") && name === "") || (template.includes("{namespace}") && namespace === "");
  const filled = template.replaceAll("{name}", name).replaceAll("{namespace}", namespace);
  if (empty || filled.includes("{")) {
    throw new Failure(400, {
      error: { code: "action_unresolved", message: "动作缺少对象引用，无法提交", stage: "validate" },
    });
  }
  return filled;
}

// installPath fills an install entry's placeholders and carries the target
// namespace as the query parameter the resource collection route reads.
function installPath(template, { name = "", namespace = "" } = {}) {
  let path = String(template || "");
  if (path.includes("{")) path = fillPath(path, { name, namespace });
  if (!path.includes("namespace=")) {
    path += `${path.includes("?") ? "&" : "?"}namespace=${encodeURIComponent(namespace)}`;
  }
  return path;
}

// panelEntry resolves the button that opened a panel from the node the click
// actually hit, so a nested icon or glyph still names the entry (DASH-C-78).
function panelEntry(node) {
  for (const attribute of ["data-launcher-entry", "data-search-entry", "data-tray-entry"]) {
    const entry = closest(node, attribute);
    if (entry) return entry;
  }
  return null;
}

// closest resolves the nearest ancestor carrying one attribute.
function closest(node, attribute) {
  if (!node || typeof node.closest !== "function") return null;
  return node.closest(`[${attribute}]`);
}
