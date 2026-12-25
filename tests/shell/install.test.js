// App-center catalogue semantics and the install draft/validation that every
// form and preflight relies on (APPSTORE-C-24, APPSTORE-C-31, APPSTORE-C-77,
// APPSTORE-C-83, KOSD-C-121).

import assert from "node:assert/strict";
import test from "node:test";

import {
  buildInstallManifest,
  catalogueEntryKey,
  catalogueStatus,
  configStructure,
  defaultInstallDraft,
  fieldHelp,
  fieldLabel,
  findCatalogueEntry,
  formatInstallValue,
  isCatalogueRecord,
  isDesktopRecord,
  normalizeInstallDraft,
  validateInstallDraft,
} from "../../pkg/bff/assets/shell/install.js";
import { appCenterPage, catalogueEntry } from "./fixtures.js";

const secretField = {
  name: "apiToken",
  description: "API token.",
  type: "string",
  control: "text",
  required: true,
  sensitive: true,
  default: "must-not-be-used",
};

test("目录条目与桌面快捷方式按字段语义区分", () => {
  assert.equal(isDesktopRecord({ application: "media", isAvailable: true }), true);
  assert.equal(isDesktopRecord({ displayName: "媒体" }), true);
  assert.equal(isDesktopRecord({ id: "whoami", installable: true }), false);
  assert.equal(isCatalogueRecord(catalogueEntry()), true);
  assert.equal(isCatalogueRecord({ id: "whoami", version: "1.0.0" }), true);
  assert.equal(isCatalogueRecord({ application: "media" }), false);
  assert.equal(isDesktopRecord(null), false);
  assert.equal(isCatalogueRecord([]), false);
  assert.equal(catalogueEntryKey({ source: "s", id: "whoami" }), "s::whoami");
  assert.equal(catalogueEntryKey({ source: "s" }, 2), "s::#2");
});

test("目录状态合并可安装标志、缺失依赖与权限三态", () => {
  assert.deepEqual(catalogueStatus(catalogueEntry()), { installable: true, reason: "" });
  assert.deepEqual(
    catalogueStatus(catalogueEntry({ installable: false, reason: "摘要不匹配" })),
    { installable: false, reason: "摘要不匹配" },
  );
  assert.deepEqual(
    catalogueStatus(catalogueEntry({ installable: false, missing: ["gpu"] })),
    { installable: false, reason: "缺少依赖：gpu" },
  );
  assert.deepEqual(
    catalogueStatus(catalogueEntry({ permissions: null })),
    { installable: false, reason: "无法验证声明的权限，不能安装" },
  );
  assert.equal(catalogueStatus(null).installable, false);
  assert.equal(catalogueStatus(catalogueEntry({ installable: false, permissions: null, reason: "" })).installable, false);
});

test("配置结构缺失或不支持的字段不能被当作空配置", () => {
  const missing = configStructure({ ...catalogueEntry(), config: undefined });
  assert.equal(missing.usable, false);
  assert.match(missing.reason, /缺少可验证的配置结构/);

  const broken = [
    { config: [null], pattern: /无法识别的字段/ },
    { config: [{ name: "", type: "string" }], pattern: /缺少名称/ },
    { config: [{ name: "objects", type: "object" }], pattern: /不支持的类型/ },
    { config: [{ name: "mode", type: "string", control: "textarea" }], pattern: /不支持的控件/ },
    { config: [{ name: "mode", type: "enum", control: "select" }], pattern: /缺少可选值/ },
  ];
  for (const scenario of broken) {
    const info = configStructure({ ...catalogueEntry(), ...scenario });
    assert.equal(info.usable, false, JSON.stringify(scenario));
    assert.match(info.reason, scenario.pattern);
  }

  const explicitEmpty = configStructure({ ...catalogueEntry(), config: [] });
  assert.deepEqual(explicitEmpty, { usable: true, fields: [], reason: "" });
  assert.equal(configStructure({ ...catalogueEntry(), config: [{ name: "enabled", type: "boolean" }] }).fields[0].control, undefined);
  assert.equal(configStructure({ ...catalogueEntry(), config: [{ name: "enabled", type: "boolean" }] }).usable, true);
});

test("字段标签与帮助文字显示类型、约束和非敏感默认值", () => {
  const integer = {
    name: "replicas",
    description: "Number of replicas.",
    type: "integer",
    required: true,
    default: "2",
    minimum: "1",
    maximum: "5",
  };
  assert.equal(fieldLabel(integer), "Number of replicas.");
  assert.equal(fieldLabel({ name: "image", type: "string" }), "image");
  assert.equal(fieldHelp(integer), "整数 · 必填 · 1–5 · 默认 2");
  assert.equal(fieldHelp({ name: "ratio", type: "number", minimum: "0.5" }), "数值 · 不小于 0.5");
  assert.equal(fieldHelp({ name: "ratio", type: "number", maximum: "1" }), "数值 · 不大于 1");
  assert.equal(fieldHelp({ name: "mode", type: "enum", enum: ["a", "b"] }), "枚举 · 可选值 a / b");
  assert.equal(fieldHelp({ name: "verbose", type: "boolean", default: "true" }), "布尔 · 默认 是");
  assert.equal(fieldHelp(secretField), "文本 · 必填 · 只写");
  assert.ok(!fieldHelp(secretField).includes("must-not-be-used"));
});

test("校验草稿把默认值和用户输入转换为类型化配置", () => {
  const entry = catalogueEntry();
  const defaults = validateInstallDraft(entry, defaultInstallDraft(entry));
  assert.equal(defaults.ok, true);
  assert.deepEqual(defaults.values, {
    replicas: 1,
    image: "traefik/whoami:v1.10",
    verbose: false,
  });
  const typed = validateInstallDraft(entry, {
    name: "whoami-demo",
    namespace: "apps",
    fields: { replicas: "2", image: "custom/image", verbose: true },
  });
  assert.equal(typed.ok, true);
  assert.deepEqual(typed.values, { replicas: 2, image: "custom/image", verbose: true });
});

test("校验指向越界、非整数、非法枚举与缺失的字段", () => {
  const entry = catalogueEntry({
    config: [
      { name: "replicas", type: "integer", control: "number", minimum: "1", maximum: "3" },
      { name: "ratio", type: "number", control: "number" },
      { name: "mode", type: "enum", control: "select", enum: ["a", "b"], required: true },
      { name: "image", type: "string", control: "text", required: true },
    ],
  });
  const outOfRange = validateInstallDraft(entry, {
    name: "demo",
    namespace: "apps",
    fields: { replicas: "4", ratio: "0.5", mode: "a", image: "img" },
  });
  assert.equal(outOfRange.ok, false);
  assert.match(outOfRange.errors.replicas, /超出允许范围（1–3）/);

  const notInteger = validateInstallDraft(entry, {
    name: "demo",
    namespace: "apps",
    fields: { replicas: "1.5", ratio: "nope", mode: "c", image: "" },
  });
  assert.equal(notInteger.ok, false);
  assert.equal(notInteger.errors.replicas, "请输入整数");
  assert.equal(notInteger.errors.ratio, "请输入数值");
  assert.match(notInteger.errors.mode, /请选择允许的值/);
  assert.equal(notInteger.errors.image, "请填写该项");

  const blank = validateInstallDraft(entry, { name: " ", namespace: "", fields: {} });
  assert.equal(blank.ok, false);
  assert.equal(blank.errors.$name, "请填写实例名称");
  assert.equal(blank.errors.$namespace, "请填写目标命名空间");
  assert.equal(blank.errors.mode, "请选择该项");
  assert.equal(blank.errors.image, "请填写该项");

  const oddBounds = validateInstallDraft(
    catalogueEntry({ config: [{ name: "ratio", type: "number", control: "number", minimum: "0.5" }] }),
    { name: "demo", namespace: "apps", fields: { ratio: "0.2" } },
  );
  assert.equal(oddBounds.errors.ratio, "取值不能小于 0.5");
  const oddMax = validateInstallDraft(
    catalogueEntry({ config: [{ name: "ratio", type: "number", control: "number", maximum: "1" }] }),
    { name: "demo", namespace: "apps", fields: { ratio: "2" } },
  );
  assert.equal(oddMax.errors.ratio, "取值不能大于 1");
});

test("敏感字段只写入配置且不从默认值补全", () => {
  const entry = catalogueEntry({ config: [secretField] });
  const missing = validateInstallDraft(entry, { name: "demo", namespace: "apps", fields: {} });
  assert.equal(missing.ok, false);
  assert.equal(missing.errors.apiToken, "请填写该项");
  assert.equal(Object.prototype.hasOwnProperty.call(missing.values, "apiToken"), false);

  const filled = validateInstallDraft(entry, {
    name: "demo",
    namespace: "apps",
    fields: { apiToken: "s3cret" },
  });
  assert.equal(filled.ok, true);
  assert.deepEqual(filled.values, { apiToken: "s3cret" });
});

test("配置结构缺失时校验直接报告配置字段错误", () => {
  const result = validateInstallDraft({ ...catalogueEntry(), config: undefined }, defaultInstallDraft(catalogueEntry()));
  assert.equal(result.ok, false);
  assert.match(result.errors.config, /缺少可验证的配置结构/);
});

test("安装清单携带归属标记、定义引用、目标命名空间与类型化配置", () => {
  const entry = catalogueEntry({ definition: "whoami" });
  const draft = { name: " whoami-demo ", namespace: " apps ", fields: {} };
  assert.deepEqual(buildInstallManifest(entry, draft, { replicas: 2, verbose: false }), {
    apiVersion: "kos.tsic.top/v1beta1",
    kind: "Application",
    metadata: {
      name: "whoami-demo",
      namespace: "apps",
      labels: { "managed-by": "kosd" },
    },
    spec: {
      definitionRef: "whoami",
      namespace: "apps",
      config: { replicas: 2, verbose: false },
    },
  });
  const fallback = buildInstallManifest({ ...entry, definition: "" }, draft, null);
  assert.equal(fallback.spec.definitionRef, "whoami");
  assert.deepEqual(fallback.spec.config, {});
});

test("归一化草稿忽略未知字段并按复合键定位目录条目", () => {
  const entry = catalogueEntry();
  const normalized = normalizeInstallDraft(entry, {
    name: "demo",
    namespace: "apps",
    fields: { replicas: "2", unknown: "ignored" },
  });
  assert.deepEqual(normalized, { name: "demo", namespace: "apps", fields: { replicas: "2" } });
  assert.deepEqual(normalizeInstallDraft(entry, null), defaultInstallDraft(entry));

  const page = appCenterPage({ entries: [entry] });
  const found = findCatalogueEntry(page, catalogueEntryKey(entry, 0));
  assert.equal(found.item.id, "entries");
  assert.equal(found.entry.id, "whoami");
  assert.equal(findCatalogueEntry(page, "missing"), null);
  assert.equal(findCatalogueEntry(null, "missing"), null);
});

test("安装值格式化区分已设置与未设置的敏感字段", () => {
  assert.equal(formatInstallValue({ ...secretField }, "hidden"), "已设置（不回显）");
  assert.equal(formatInstallValue({ ...secretField }, ""), "未设置");
  assert.equal(formatInstallValue({ type: "boolean" }, true), "是");
  assert.equal(formatInstallValue({ type: "boolean" }, false), "否");
  assert.equal(formatInstallValue({ type: "string" }, ""), "（空）");
  assert.equal(formatInstallValue({ type: "string" }, undefined), "未填写");
  assert.equal(formatInstallValue({ type: "string" }, { nested: true }), '{"nested":true}');
});
