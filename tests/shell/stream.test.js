// The event stream the BFF repeats (KOSD-C-13, KOSD-C-64): a broken stream
// marks the last observation stale instead of claiming there are no events.

import assert from "node:assert/strict";
import test from "node:test";

import { subscribeStream } from "../../pkg/bff/assets/shell/stream.js";

// fakeEventSource records one subscription so a case can push a frame.
function fakeEventSource() {
  const sources = [];
  class FakeEventSource {
    constructor(url) {
      this.url = url;
      this.handlers = new Map();
      this.closed = false;
      sources.push(this);
    }

    addEventListener(name, handler) {
      this.handlers.set(name, handler);
    }

    close() {
      this.closed = true;
    }

    emit(name, data) {
      const handler = this.handlers.get(name);
      if (handler) handler({ data });
    }
  }
  return { EventSource: FakeEventSource, sources };
}

test("没有 EventSource 时不订阅，返回空的关闭函数", () => {
  const close = subscribeStream("/api/v1/events", { EventSource: undefined });
  assert.equal(typeof close, "function");
  assert.doesNotThrow(() => close());
});

test("事件帧解析后交给消费方，坏帧被忽略", () => {
  const { EventSource, sources } = fakeEventSource();
  const events = [];
  subscribeStream("/api/v1/events", { EventSource, onEvents: (read) => events.push(read), onStale: () => {} });

  assert.equal(sources.length, 1);
  assert.equal(sources[0].url, "/api/v1/events");
  sources[0].emit("events", JSON.stringify({ items: [{ id: "event-1" }] }));
  sources[0].emit("events", "{not json");

  assert.deepEqual(events, [{ items: [{ id: "event-1" }] }]);
});

test("stale 事件带上原因，坏帧给默认原因", () => {
  const { EventSource, sources } = fakeEventSource();
  const stale = [];
  subscribeStream("/api/v1/events", { EventSource, onEvents: () => {}, onStale: (read) => stale.push(read) });

  sources[0].emit("stale", JSON.stringify({ reason: "事件流已断开" }));
  sources[0].emit("stale", "{not json");

  assert.deepEqual(stale, [{ reason: "事件流已断开" }, { reason: "事件流已断开" }]);
});

test("连接错误把上次观测标为陈旧，关闭函数确实关闭订阅", () => {
  const { EventSource, sources } = fakeEventSource();
  const stale = [];
  const close = subscribeStream("/api/v1/events", {
    EventSource,
    onEvents: () => {},
    onStale: (read) => stale.push(read),
  });

  sources[0].emit("error", "");
  assert.deepEqual(stale, [{ reason: "事件流已断开" }]);

  close();
  assert.equal(sources[0].closed, true);
});
