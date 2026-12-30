// App-center catalogue entries and the install form they project. The control
// plane carries the configuration structure and the catalogue state; the shell
// only lays out fields and turns the chosen values into one Application
// manifest (APPSTORE-C-32, APPSTORE-C-82, APPSTORE-C-83).

// APP_CENTER_PAGE_ID is the product page whose empty catalogue has its own
// wording. The renderer uses it only when an item carries no entry values.
export const APP_CENTER_PAGE_ID = "app-center";

// DEFAULT_TARGET_NAMESPACE pre-fills the namespace field. The page projection
// carries no namespace list, so the user can edit it before preflight.
export const DEFAULT_TARGET_NAMESPACE = "apps";

export const REASON_CONFIG_MISSING = "缺少可验证的配置结构，不能安装";
export const REASON_PERMISSION_UNVERIFIED = "无法验证声明的权限，不能安装";
export const REASON_NO_INSTALL_ENTRY = "当前会话没有安装入口";

const TYPE_LABELS = {
  string: "文本",
  integer: "整数",
  number: "数值",
  boolean: "布尔",
  enum: "枚举",
};
const CONTROLS = new Set(["text", "number", "switch", "select"]);
const DESKTOP_KEYS = ["application", "isAvailable", "displayName", "visibility", "order", "address", "endpoint"];
const CATALOGUE_KEYS = ["installable", "definition", "config", "dependencies", "digest", "permissions"];

// catalogueEntryKey names one catalogue entry in the rendered item. A source
// and an id identify the entry across a page refresh without relying on its
// position in the list.
export function catalogueEntryKey(entry, index = 0) {
  const source = entry && typeof entry.source === "string" ? entry.source : "";
  const id = entry && typeof entry.id === "string" ? entry.id : "";
  return `${source}::${id || `#${index}`}`;
}

// isDesktopRecord reports whether a record is a desktop shortcut rather than
// an app-center catalogue entry. Both use the same `entries` item label, so
// the renderer dispatches on the fields the projection actually carries.
export function isDesktopRecord(record) {
  if (!record || typeof record !== "object" || Array.isArray(record)) return false;
  return DESKTOP_KEYS.some((key) => Object.prototype.hasOwnProperty.call(record, key));
}

// isCatalogueRecord reports whether a record carries the catalogue fields
// APPSTORE-C-24 / C-31 define.
export function isCatalogueRecord(record) {
  if (!record || typeof record !== "object" || Array.isArray(record)) return false;
  if (CATALOGUE_KEYS.some((key) => Object.prototype.hasOwnProperty.call(record, key))) return true;
  return typeof record.id === "string" && typeof record.version === "string";
}

export function fieldLabel(field) {
  if (!field || typeof field !== "object") return "";
  const description = typeof field.description === "string" ? field.description.trim() : "";
  return description || (typeof field.name === "string" ? field.name : "");
}

export function fieldTypeLabel(field) {
  if (!field || typeof field !== "object") return "";
  return TYPE_LABELS[field.type] || field.type || "未知";
}

export function truthyValue(value) {
  return value === true || value === "true" || value === 1 || value === "1";
}

// configStructure checks whether the projected configuration can be laid out
// and submitted. A missing structure is never treated as an empty one
// (KOSD-C-121).
export function configStructure(entry) {
  if (!entry || !Array.isArray(entry.config)) {
    return { usable: false, fields: [], reason: REASON_CONFIG_MISSING };
  }
  const fields = [];
  for (const field of entry.config) {
    if (!field || typeof field !== "object" || Array.isArray(field)) {
      return { usable: false, fields: [], reason: "配置结构包含无法识别的字段，不能安装" };
    }
    if (typeof field.name !== "string" || field.name.trim() === "") {
      return { usable: false, fields: [], reason: "配置字段缺少名称，不能安装" };
    }
    if (!Object.prototype.hasOwnProperty.call(TYPE_LABELS, field.type)) {
      return { usable: false, fields: [], reason: `配置字段 ${fieldLabel(field)} 使用了不支持的类型，不能安装` };
    }
    const control = field.control || controlOf(field.type);
    if (!CONTROLS.has(control)) {
      return { usable: false, fields: [], reason: `配置字段 ${fieldLabel(field)} 使用了不支持的控件，不能安装` };
    }
    if (field.type === "enum" && (!Array.isArray(field.enum) || field.enum.length === 0)) {
      return { usable: false, fields: [], reason: `配置字段 ${fieldLabel(field)} 缺少可选值，不能安装` };
    }
    fields.push(field);
  }
  return { usable: true, fields, reason: "" };
}

function controlOf(type) {
  switch (type) {
    case "integer":
    case "number":
      return "number";
    case "boolean":
      return "switch";
    case "enum":
      return "select";
    default:
      return "text";
  }
}

function scalarText(value) {
  if (value === undefined || value === null) return "";
  return String(value);
}

function formatDefault(field) {
  if (field.type === "boolean") return truthyValue(field.default) ? "是" : "否";
  return scalarText(field.default);
}

export function fieldHelp(field) {
  if (!field || typeof field !== "object") return "";
  const parts = [fieldTypeLabel(field)];
  if (field.required) parts.push("必填");
  if (field.type === "integer" || field.type === "number") {
    const min = scalarText(field.minimum);
    const max = scalarText(field.maximum);
    if (min !== "" && max !== "") parts.push(`${min}–${max}`);
    else if (min !== "") parts.push(`不小于 ${min}`);
    else if (max !== "") parts.push(`不大于 ${max}`);
  }
  if (field.type === "enum" && Array.isArray(field.enum) && field.enum.length > 0) {
    parts.push(`可选值 ${field.enum.join(" / ")}`);
  }
  if (field.sensitive) parts.push("只写");
  else if (field.default !== undefined && field.default !== null) parts.push(`默认 ${formatDefault(field)}`);
  return parts.join(" · ");
}

// catalogueStatus decides whether the shell may offer the install form. The
// control plane's installable flag and the projection's permission tri-state
// both have to allow it (APPSTORE-C-77, KOSD-C-121).
export function catalogueStatus(entry) {
  if (!entry || typeof entry !== "object" || Array.isArray(entry)) {
    return { installable: false, reason: "条目缺少可核对的信息" };
  }
  if (entry.permissions === null) {
    return { installable: false, reason: unavailableReason(entry, REASON_PERMISSION_UNVERIFIED) };
  }
  if (entry.installable !== true) {
    return { installable: false, reason: unavailableReason(entry, "当前条目不可安装") };
  }
  const config = configStructure(entry);
  if (!config.usable) return { installable: false, reason: config.reason };
  return { installable: true, reason: "" };
}

function unavailableReason(entry, fallback) {
  if (entry && typeof entry.reason === "string" && entry.reason.trim() !== "") return entry.reason.trim();
  if (entry && Array.isArray(entry.missing) && entry.missing.length > 0) return `缺少依赖：${entry.missing.join("、")}`;
  if (entry && entry.permissions === null) return REASON_PERMISSION_UNVERIFIED;
  return fallback;
}

export function defaultInstallDraft(entry) {
  return {
    name: entry && typeof entry.id === "string" ? entry.id : "",
    namespace: DEFAULT_TARGET_NAMESPACE,
    fields: {},
  };
}

export function normalizeInstallDraft(entry, draft) {
  const base = defaultInstallDraft(entry);
  const source = draft && typeof draft === "object" ? draft : {};
  const fields = {};
  const rawFields = source.fields && typeof source.fields === "object" && !Array.isArray(source.fields)
    ? source.fields
    : {};
  for (const field of configStructure(entry).fields) {
    if (Object.prototype.hasOwnProperty.call(rawFields, field.name)) fields[field.name] = rawFields[field.name];
  }
  return {
    name: typeof source.name === "string" ? source.name : base.name,
    namespace: typeof source.namespace === "string" ? source.namespace : base.namespace,
    fields,
  };
}

function rangeProblem(field, value) {
  const min = Number(field.minimum);
  const max = Number(field.maximum);
  const hasMin = scalarText(field.minimum).trim() !== "" && Number.isFinite(min);
  const hasMax = scalarText(field.maximum).trim() !== "" && Number.isFinite(max);
  if (hasMin && value < min) {
    return hasMax ? `取值超出允许范围（${field.minimum}–${field.maximum}）` : `取值不能小于 ${field.minimum}`;
  }
  if (hasMax && value > max) {
    return hasMin ? `取值超出允许范围（${field.minimum}–${field.maximum}）` : `取值不能大于 ${field.maximum}`;
  }
  return "";
}

// validateInstallDraft turns what the user typed into the typed config JSON
// the Application spec expects and reports every failing field next to it.
export function validateInstallDraft(entry, draft) {
  const config = configStructure(entry);
  const errors = {};
  const values = {};
  if (!config.usable) {
    errors.config = config.reason;
    return { ok: false, errors, values };
  }
  const normalized = normalizeInstallDraft(entry, draft);
  if (normalized.name.trim() === "") errors.$name = "请填写实例名称";
  if (normalized.namespace.trim() === "") errors.$namespace = "请填写目标命名空间";

  for (const field of config.fields) {
    const has = Object.prototype.hasOwnProperty.call(normalized.fields, field.name);
    const raw = has ? normalized.fields[field.name] : undefined;
    if (field.sensitive) {
      const text = raw === undefined || raw === null ? "" : String(raw);
      if (text === "") {
        if (field.required) errors[field.name] = "请填写该项";
        continue;
      }
      values[field.name] = text;
      continue;
    }
    if (field.type === "boolean") {
      values[field.name] = has ? truthyValue(raw) : truthyValue(field.default);
      continue;
    }
    if (field.type === "enum") {
      const text = has ? scalarText(raw) : scalarText(field.default);
      if (text === "") {
        if (field.required) errors[field.name] = "请选择该项";
        continue;
      }
      if (!Array.isArray(field.enum) || !field.enum.includes(text)) {
        errors[field.name] = `请选择允许的值：${(field.enum || []).join(" / ")}`;
        continue;
      }
      values[field.name] = text;
      continue;
    }
    if (field.type === "integer" || field.type === "number") {
      const text = has ? scalarText(raw).trim() : scalarText(field.default).trim();
      if (text === "") {
        if (field.required) errors[field.name] = field.type === "integer" ? "请填写整数" : "请填写数值";
        continue;
      }
      if (field.type === "integer" && !/^-?\d+$/.test(text)) {
        errors[field.name] = "请输入整数";
        continue;
      }
      const number = Number(text);
      if (!Number.isFinite(number) || (field.type === "integer" && !Number.isSafeInteger(number))) {
        errors[field.name] = field.type === "integer" ? "请输入整数" : "请输入数值";
        continue;
      }
      const problem = rangeProblem(field, number);
      if (problem) {
        errors[field.name] = problem;
        continue;
      }
      values[field.name] = number;
      continue;
    }
    const text = has ? scalarText(raw) : scalarText(field.default);
    if (text === "") {
      if (field.required) errors[field.name] = "请填写该项";
      continue;
    }
    values[field.name] = text;
  }
  return { ok: Object.keys(errors).length === 0, errors, values };
}

export function buildInstallManifest(entry, draft, values) {
  const name = draft && typeof draft.name === "string" ? draft.name.trim() : "";
  const namespace = draft && typeof draft.namespace === "string" ? draft.namespace.trim() : "";
  return {
    apiVersion: "kos.tsic.top/v1beta1",
    kind: "Application",
    metadata: {
      name,
      namespace,
      labels: { "managed-by": "kosd" },
    },
    spec: {
      definitionRef: entry && (entry.definition || entry.id) ? (entry.definition || entry.id) : "",
      namespace,
      config: values || {},
    },
  };
}

export function formatInstallValue(field, value) {
  if (field.sensitive) return value === undefined || value === null || value === "" ? "未设置" : "已设置（不回显）";
  if (value === undefined || value === null) return "未填写";
  if (field.type === "boolean") return truthyValue(value) ? "是" : "否";
  if (typeof value === "object") return JSON.stringify(value);
  if (value === "") return "（空）";
  return String(value);
}

export function findCatalogueEntry(page, key) {
  const items = page && Array.isArray(page.items) ? page.items : [];
  for (const item of items) {
    if (!item || !Array.isArray(item.value)) continue;
    for (let index = 0; index < item.value.length; index += 1) {
      const entry = item.value[index];
      if (catalogueEntryKey(entry, index) === key) return { item, entry, index };
    }
  }
  return null;
}
