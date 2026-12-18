// The stylesheet contract that keeps a long unbreakable value (a condition
// JSON list, a digest, an object reference) from widening the page column
// (APPSTORE-C-84, DASH-C-80). A real browser still measures the rendered
// layout; these checks keep the shrink and wrap rules from being removed.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(new URL("../../pkg/bff/assets/app.css", import.meta.url), "utf8");

// rulesOf reads every declaration block in the stylesheet, including the ones
// nested inside a media query, keyed by the selector that carries them.
function rulesOf(css) {
  const rules = [];
  const clean = css.replace(/\/\*[\s\S]*?\*\//g, "");
  for (const block of clean.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const declarations = {};
    for (const part of block[2].split(";")) {
      const colon = part.indexOf(":");
      if (colon < 0) continue;
      declarations[part.slice(0, colon).trim()] = part.slice(colon + 1).trim();
    }
    for (const selector of block[1].split(",").map((entry) => entry.trim()).filter(Boolean)) {
      rules.push({ selector, declarations });
    }
  }
  return rules;
}

function declarationsFor(rules, selector) {
  return rules
    .filter((rule) => rule.selector === selector)
    .reduce((merged, rule) => Object.assign(merged, rule.declarations), {});
}

// gridTracks splits a grid-template-columns value into its top-level tracks.
function gridTracks(value) {
  const tracks = [];
  let depth = 0;
  let current = "";
  for (const character of value) {
    if (character === "(") depth += 1;
    if (character === ")") depth -= 1;
    if (/\s/.test(character) && depth === 0) {
      if (current) tracks.push(current);
      current = "";
    } else {
      current += character;
    }
  }
  if (current) tracks.push(current);
  return tracks;
}

const rules = rulesOf(source);

test("窄视口网格__长内容所在列可收缩不撑宽页面列", () => {
  for (const selector of [".items", ".rows", ".row", ".preflight-plan", ".preflight-section"]) {
    assert.deepEqual(
      gridTracks(declarationsFor(rules, selector)["grid-template-columns"] || ""),
      ["minmax(0, 1fr)"],
      `${selector} 的列轨道没有可收缩下界`,
    );
  }
  const record = gridTracks(declarationsFor(rules, ".record")["grid-template-columns"] || "");
  assert.equal(record.length, 2, ".record 应分为键与值两列");
  assert.equal(record[0], "fit-content(40%)", ".record 的键列必须锁定为 fit-content(40%)，长键不能独占轨道把值列压成零宽");
  assert.equal(record[1], "minmax(0, 1fr)", ".record 的值列没有可收缩下界");
  for (const selector of [".item", ".row", ".record", ".preflight", ".outcome", ".changes"]) {
    assert.equal(declarationsFor(rules, selector)["min-width"], "0", `${selector} 缺少 min-width: 0`);
  }
});

test("窄视口长内容__条件与预检计划在块内换行可完整核对", () => {
  for (const selector of [".record", ".preflight", ".outcome", ".changes"]) {
    assert.match(
      declarationsFor(rules, selector)["overflow-wrap"] || "",
      /^(anywhere|break-word)$/,
      `${selector} 的长值没有在块内换行的约束`,
    );
  }
  for (const selector of [".record dt", ".record dd"]) {
    assert.equal(declarationsFor(rules, selector)["min-width"], "0", `${selector} 缺少 min-width: 0`);
  }
  const dd = declarationsFor(rules, ".record dd");
  assert.equal(dd["text-overflow"], undefined, "记录值不能以截断代替换行");
  assert.equal(dd["overflow"], undefined, "记录值不能隐藏后再滚动");
});
