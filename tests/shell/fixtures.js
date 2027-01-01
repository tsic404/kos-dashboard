// The desktop page as the BFF projects it: the four display items DASH-C-52
// declares, each with the source type it is read from (KOSD-C-53), the actions
// the page declares with the role each one requires (DASH-C-22, KOSD-C-59) and
// the notification centre's read state (DASH-C-27).
const markReadEntry = {
  method: "PUT",
  path: "/api/v1/preferences/kos-dashboard/read",
  body: { value: '{"schemaVersion":1,"readThrough":"2026-03-01T12:00:00Z"}' },
};

export const desktopPage = {
  id: "desktop",
  title: "桌面",
  location: "desktop",
  readOnly: false,
  sources: ["object", "local"],
  items: [
    {
      id: "entries",
      label: "桌面条目",
      source: "object",
      action: "remove-entry",
      entry: {
        method: "DELETE",
        path: "/api/v1/resources/DesktopEntry/{name}?apiVersion=desktop.kos.tsic.top/v1&namespace={namespace}",
      },
      observedAt: "2026-03-01T11:59:00Z",
      stale: false,
      value: [
        {
          name: "media-desktop",
          namespace: "default",
          application: "media",
          displayName: "媒体",
          visibility: "everyone",
          order: 1,
          isAvailable: true,
          endpoint: "media.test",
          address: "https://media.test",
        },
        {
          name: "player-desktop",
          namespace: "default",
          application: "player",
          displayName: "播放器",
          visibility: "owner",
          order: 2,
          isAvailable: false,
          reason: "应用不可用：阶段 Failed",
        },
      ],
    },
    {
      id: "applications",
      label: "已安装应用",
      source: "object",
      observedAt: "2026-03-01T11:59:00Z",
      stale: false,
      reason: "桌面只打开应用，不修改应用",
      value: [
        { name: "media", namespace: "default", phase: "Ready", health: "Healthy" },
        { name: "player", namespace: "default", phase: "Failed", health: "Degraded" },
      ],
    },
    {
      id: "recent",
      label: "最近使用",
      source: "local",
      store: "desktop.recent",
      reason: "最近使用只存在于浏览器",
      value: null,
    },
    {
      id: "notifications",
      label: "通知中心",
      source: "object",
      action: "mark-notifications-read",
      entry: markReadEntry,
      observedAt: "2026-03-01T12:00:00Z",
      stale: false,
      reason: "只读展示最近事件",
      value: {
        observedAt: "2026-03-01T12:00:00Z",
        window: "1h",
        readThrough: "2026-03-01T11:55:00Z",
        unread: 1,
        events: [
          {
            name: "media.1",
            namespace: "default",
            type: "Normal",
            reason: "Created",
            message: "应用已创建",
            count: 2,
            lastSeen: "2026-03-01T11:50:00Z",
            read: true,
            involvedObject: { kind: "Application", namespace: "default", name: "media" },
          },
          {
            name: "media.2",
            namespace: "default",
            type: "Warning",
            reason: "Failed",
            message: "应用重试中",
            count: 1,
            lastSeen: "2026-03-01T11:58:00Z",
            read: false,
            involvedObject: { kind: "Application", namespace: "default", name: "media" },
          },
        ],
      },
    },
  ],
  actions: [
    {
      id: "add-entry",
      requiredRole: "Owner",
      entry: {
        method: "POST",
        path: "/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace={namespace}",
      },
    },
    {
      id: "move-entry",
      requiredRole: "Owner",
      entry: {
        method: "PUT",
        path: "/api/v1/resources/DesktopEntry/{name}?apiVersion=desktop.kos.tsic.top/v1&namespace={namespace}",
      },
    },
    {
      id: "remove-entry",
      requiredRole: "Owner",
      entry: {
        method: "DELETE",
        path: "/api/v1/resources/DesktopEntry/{name}?apiVersion=desktop.kos.tsic.top/v1&namespace={namespace}",
      },
    },
    {
      id: "mark-notifications-read",
      requiredRole: "Member",
      entry: markReadEntry,
    },
  ],
  observedAt: "2026-03-01T11:59:00Z",
  stale: false,
};

// registry lists the pages the control plane answered for one session. The
// answer is already trimmed to the role, so the shell never filters it.
export const registry = {
  items: [
    {
      id: "desktop",
      title: "桌面",
      location: "desktop",
      sources: ["object", "local"],
      items: [],
      actions: desktopPage.actions,
    },
    {
      id: "appstore",
      title: "应用中心",
      location: "panel",
      sources: ["object"],
      items: [],
      actions: [],
    },
  ],
};

// A window application as the control plane reports one loaded `App`
// contribution: the required manifest fields plus the declaring extension
// (KOSD-C-73) and the two surfaces it appears on (DASH-C-30).
export const filesApp = {
  id: "files",
  name: "文件",
  version: "1.0.0",
  icon: "https://files.apps.example.test/assets/icon.svg",
  entry: "https://files.apps.example.test/index.html",
  window: {
    width: 900,
    height: 640,
    minWidth: 320,
    minHeight: 240,
    resizable: true,
    mode: "single",
    defaultState: "normal",
  },
  permissions: ["notifications"],
  extension: "files-ext",
  component: "files",
  digest: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
  surfaces: ["launcher", "dock"],
};

export const notesApp = {
  id: "notes",
  name: "笔记",
  version: "1.0.0",
  icon: "assets/icon.svg",
  iconAddress:
    "https://notes.apps.example.test/app-assets/notes-ext/notes/1.0.0/sha256:2222222222222222222222222222222222222222222222222222222222222222/assets/icon.svg?kos-exp=4102444800&kos-sig=signature",
  entry: "https://notes.apps.example.test/index.html",
  window: {
    width: 800,
    height: 600,
    minWidth: 320,
    minHeight: 240,
    resizable: true,
    mode: "multi",
    defaultState: "normal",
  },
  permissions: [],
  extension: "notes-ext",
  component: "notes",
  digest: "sha256:2222222222222222222222222222222222222222222222222222222222222222",
  surfaces: ["launcher", "dock"],
};

export const appsAnswer = { items: [filesApp, notesApp], notReady: [] };

export const dockView = {
  schemaVersion: 1,
  position: "bottom",
  autoHide: false,
  pinned: ["files"],
  isStored: true,
  applications: ["files", "notes"],
};

export const launcherView = {
  schemaVersion: 1,
  sort: "name",
  categories: [],
  isStored: true,
  applications: ["files", "notes"],
};

// openAnswerFor renders one window registration answer for an application.
// `hasToken` marks the instance as one that already delivered its token, which
// is what the front answers a reopened single instance with (KOSD-C-75).
export function openAnswerFor(app, { id = "win-1", isNew = true, hasToken = false } = {}) {
  const origin = new URL(app.entry).origin;
  return {
    window: {
      id,
      appId: app.id,
      account: "owner",
      origin,
      state: "opening",
      isFocused: true,
      defaultWidth: app.window.width,
      defaultHeight: app.window.height,
      defaultState: app.window.defaultState,
      mode: app.window.mode,
      openedAt: "2026-03-01T12:00:00Z",
      expiresAt: "2026-03-01T12:10:00Z",
      handshakeNonce: `nonce-${id}`,
      hasToken,
    },
    isNew,
    sandbox: "allow-scripts allow-same-origin",
    // The signed address names the extension, the application, the version and
    // the digest, so two applications of one package each have their own
    // (KOSD-C-73).
    frame: `${origin}/app-assets/${app.extension}/${app.id}/${app.version}/${app.digest}/index.html?kos-exp=1&kos-sig=signature`,
  };
}

// windowOf renders one desktop window of a browser session (DASH-C-74): the
// manifest's default rectangle, its instance key and the state it settled to.
export function windowOf(app, { id = "window-1", instance = 1, state = "normal", workspace = "main", address = "", focused = true, bounds = null } = {}) {
  const rectangle = bounds || { x: 0, y: 0, width: app.window.width, height: app.window.height };
  return {
    id,
    application: app.id,
    instance,
    state,
    bounds: { ...rectangle },
    restore: { ...rectangle },
    workspace,
    z: instance,
    isFocused: focused,
    ...(address ? { address } : {}),
  };
}

// sessionOf renders one window-session answer. The taskbar is the front's
// answer for the current workspace, so it never carries another workspace's
// window or one in its error state (DASH-C-74).
export function sessionOf(windows, { workspaces = ["main"], currentWorkspace = "main", address = "", instances = null, taskbar = null } = {}) {
  const live = windows.filter(
    (window) => window.workspace === currentWorkspace && window.state !== "error" && window.state !== "closing",
  );
  return {
    windows,
    workspaces,
    currentWorkspace,
    taskbar: taskbar || live,
    address,
    appInstances: instances || Object.fromEntries(windows.map((window) => [window.id, `instance-${window.instance}`])),
  };
}

// openSessionFor renders one window-session open answer: the desktop window,
// the application instance that mounts it and the signed frame address
// (DASH-C-74, KOSD-C-75).
export function openSessionFor(app, options = {}) {
  const window = options.window || windowOf(app, options);
  const instanceID = options.instanceId || `instance-${window.instance}`;
  const answer = openAnswerFor(app, { id: instanceID, isNew: options.isNew ?? true, hasToken: options.hasToken ?? false });
  return {
    ...sessionOf(options.windows || [window], { address: window.address || "" }),
    window,
    instance: answer.window,
    sandbox: answer.sandbox,
    frame: answer.frame,
    isNew: answer.isNew,
  };
}

// installedActions are the four page actions the app-center read admits to
// Owner and Member; Guest receives none (KOSD-C-53, APPSTORE-C-84).
export const installedActions = [
  { id: "install", entry: { method: "POST", path: "/api/v1/resources/Application" } },
  { id: "upgrade", entry: { method: "PUT", path: "/api/v1/resources/Application" } },
  { id: "rollback", entry: { method: "POST", path: "/api/v1/action-requests" } },
  { id: "uninstall", entry: { method: "DELETE", path: "/api/v1/resources/Application" } },
];

// instanceRow is one installed application as the app-center page serves it:
// the record fields the program-management row shows, the per-instance link
// group only a writable row carries, and the row's own write judgement
// (KOSD-C-53, APPSTORE-C-84). entry replaces the row's write entry so a case
// can name a target-specific route.
export function instanceRow({
  name = "notes",
  namespace = "apps",
  writable = true,
  reason = "",
  links = true,
  entry = null,
} = {}) {
  const value = {
    namespace,
    name,
    definition: "notes",
    phase: "Ready",
    health: "Healthy",
    currentDigest: "sha256:notes-one",
    currentVersion: "1.0.0",
    previousDigest: "sha256:notes-zero",
    previousVersion: "0.9.0",
    update: { available: true, version: "2.0.0", digest: "sha256:notes-two" },
  };
  if (links) {
    value.links = {
      rollbackPreflight: `/api/v1/instances/${namespace}/${name}/rollback-preflight`,
      uninstallPreflight: `/api/v1/instances/${namespace}/${name}/uninstall-preflight`,
      changes: `/api/v1/instances/${namespace}/${name}/changes`,
    };
  }
  const row = { value, writable };
  if (writable) row.entry = entry || { method: "PUT", path: "/api/v1/resources/Application" };
  else if (reason) row.reason = reason;
  return row;
}

// catalogueEntry is one app-center catalogue entry as the page projection
// serves it: identity, version, package digest, dependencies, permissions and
// the config structure the shell lays out as the install form (APPSTORE-C-24,
// APPSTORE-C-31, APPSTORE-C-77, APPSTORE-C-83).
export function catalogueEntry({
  source = "kos-appstore",
  id = "whoami",
  name = "Whoami",
  description = "请求回显服务",
  icon = "whoami",
  version = "1.10.0",
  digest = "sha256:ff2fde9f7d1fef5c5768a79da8c62a3beffb1b6ee077675b530c5718e4139b67",
  definition = "whoami",
  installable = true,
  reason = "",
  config = [
    {
      name: "replicas",
      description: "Number of echo server replicas.",
      type: "integer",
      control: "number",
      default: "1",
      minimum: "1",
      maximum: "3",
    },
    {
      name: "image",
      description: "Container image to run.",
      type: "string",
      control: "text",
      default: "traefik/whoami:v1.10",
    },
    {
      name: "verbose",
      description: "Echo the full request.",
      type: "boolean",
      control: "switch",
      default: "false",
    },
  ],
  permissions = [],
  dependencies = [],
  missing = [],
} = {}) {
  const entry = {
    source,
    id,
    name,
    description,
    icon,
    version,
    digest,
    definition,
    installable,
    config,
    permissions,
  };
  if (reason) entry.reason = reason;
  if (Array.isArray(dependencies) && dependencies.length > 0) entry.dependencies = dependencies;
  if (Array.isArray(missing) && missing.length > 0) entry.missing = missing;
  return entry;
}

// installedPage is the app-center page projection: the actions the read admits
// and the installed item judged row by row. rows=null omits the row collection,
// which is how a zero-row read keeps the row semantics; itemReason states why
// the item offers no writable row.
export function installedPage({ actions = installedActions, rows = [instanceRow()], itemReason = "" } = {}) {
  const item = {
    id: "installed",
    label: "已安装应用",
    source: "computed",
    rowWise: true,
    observedAt: "2026-12-16T19:20:00Z",
    stale: false,
  };
  if (rows !== null) item.rows = rows;
  if (itemReason) item.reason = itemReason;
  return {
    id: "app-center",
    title: "应用中心",
    location: "panel",
    readOnly: false,
    sources: ["computed"],
    items: [item],
    actions,
  };
}

// objectRef is one object reference the control-plane plans carry.
export function objectRef(kind, namespace, name, group = "kos.tsic.top", version = "v1beta1") {
  return { group, version, kind, namespace, name };
}

// rollbackPreview is the answer of POST …/rollback-preflight (KOSD-C-120).
export function rollbackPreview({
  target = {
    definitionDigest: "sha256:notes-zero",
    renderDigest: "sha256:render-zero",
    specDigest: "sha256:spec-zero",
    manifests: 3,
    volumes: ["data"],
    configFields: ["tier", "replicas"],
  },
  baseline = "sha256:notes-one",
  configChanges = [],
  renderChanges = [],
  irreversible = [],
  warnings = [{ code: "data-kept", message: "版本回滚只恢复对象与配置，不恢复卷、文件或数据库内容" }],
  refusal = null,
} = {}) {
  return {
    application: objectRef("Application", "apps", "notes"),
    observedAt: "2026-12-16T19:21:00Z",
    plan: { target, baseline, configChanges, renderChanges, irreversible, warnings },
    refusal,
  };
}

// uninstallPreview is the answer of POST …/uninstall-preflight (KOSD-C-122).
export function uninstallPreview({
  resourceVersion = "17",
  workloads = [objectRef("Deployment", "apps", "notes")],
  adopted = [objectRef("Endpoint", "apps", "notes-web")],
  volumes = [objectRef("Volume", "apps", "notes-data")],
  untouched = [{ object: objectRef("Endpoint", "apps", "notes-legacy"), reason: "入口未被 KOS 接管，卸载不会修改它" }],
  blocked = [],
  warnings = [{ code: "volumes-kept", message: "卸载不改变卷及其声明的归属与内容；删除卷需要单独确认" }],
} = {}) {
  return {
    application: objectRef("Application", "apps", "notes"),
    observedAt: "2026-12-16T19:21:00Z",
    plan: {
      application: objectRef("Application", "apps", "notes"),
      resourceVersion,
      workloads,
      adopted,
      volumes,
      untouched,
      blocked,
      warnings,
    },
  };
}

// uninstallChanges is the instance history read after an uninstall. The
// uninstall record carries the accepted state and the confirmable terminal
// state the shell must not infer from an empty page (KOSD-C-123).
export function uninstallChanges({
  state = "ready",
  reason = "",
  name = "notes",
  namespace = "apps",
  id = "change-uninstall-1",
  instanceUID = "uid-notes",
  fromVersion = "sha256:notes-one",
  occurredAt = "2026-12-16T19:25:00Z",
} = {}) {
  const record = {
    id,
    kind: "uninstall",
    state,
    instance: objectRef("Application", namespace, name),
    instanceUID,
    fromVersion,
    occurredAt,
  };
  if (reason) record.reason = reason;
  return {
    application: null,
    observedAt: "2026-12-16T19:26:00Z",
    items: [record],
  };
}

// appCenterPage is the full app-center projection: discovery entries,
// installed instances and upgrade paths. Zero-length lists keep their row
// semantics so the shell shows the product empty states (APPSTORE-C-84).
export function appCenterPage({
  entries = [catalogueEntry()],
  installedRows = [instanceRow()],
  upgradesRows = [],
  actions = installedActions,
} = {}) {
  const observedAt = "2026-12-16T19:20:00Z";
  return {
    id: "app-center",
    title: "应用中心",
    location: "panel",
    readOnly: false,
    sources: ["computed"],
    items: [
      {
        id: "entries",
        label: "可安装应用",
        source: "computed",
        action: "install",
        observedAt,
        stale: false,
        value: entries,
      },
      {
        id: "installed",
        label: "已安装应用",
        source: "computed",
        rowWise: true,
        observedAt,
        stale: false,
        rows: installedRows,
      },
      {
        id: "upgrades",
        label: "可升级应用",
        source: "computed",
        rowWise: true,
        observedAt,
        stale: false,
        rows: upgradesRows,
      },
    ],
    actions,
  };
}
