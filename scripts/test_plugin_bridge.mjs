// Exercise the embedded bridge with controlled WebView delivery order.
// Node is only a test dependency. No browser, URLs or plugin are needed.
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {test} from "node:test";
import {setImmediate as settle} from "node:timers/promises";
import {runInNewContext} from "node:vm";

const script = readFileSync(new URL("../internal/pluginweb/bridge.js", import.meta.url), "utf8");

async function mount() {
  const sent = [];
  let current = {seq: 1, revision: 0, viewVersion: 1};
  let refresh;
  const window = {mygo: {on(_event, handler) { refresh = handler; }}};
  const document = {documentElement: {inert: false}, addEventListener() {}};
  const fetch = async (path, init) => {
    if (path === "/_gode/state") return {ok: true, json: async () => current};
    assert.equal(path, "/_gode/view");
    return new Promise((resolve, reject) => {
      sent.push({
        data: JSON.parse(init.body), reject,
        reply(status) { resolve({ok: status === 204, status}); }
      });
    });
  };
  runInNewContext(script, {window, document, fetch});
  await settle();
  assert.equal(sent.length, 1);
  sent[0].reply(204);
  await settle();
  return {
    bridge: window.gode, sent,
    async update(state) {
      current = {...current, ...state, seq: current.seq + 1};
      refresh();
      await settle();
    }
  };
}

for (const order of ["conflict first", "notification first", "transient failure"]) {
  test("keep viewport until the new sequence can accept it, " + order, async () => {
    const {bridge, sent, update} = await mount();
    const state = {pane: "left", scale: 2};
    bridge.setViewState(state);
    assert.deepEqual(sent[1].data, {seq: 1, draft: false, state});
    const reload = {busy: true, reloading: true};
    if (order === "notification first") await update(reload);
    if (order === "transient failure") sent[1].reject(new Error("cancelled fetch"));
    else sent[1].reply(409);
    await settle();
    if (order !== "notification first") {
      assert.equal(sent.length, 2, "do not spin on a stale sequence");
      await update(reload);
    }
    assert.equal(sent.length, 3);
    assert.deepEqual(sent[2].data, {seq: 2, draft: false, state});
    sent[2].reply(204);
    await settle();
    assert.equal(sent.length, 3, "only one final reload acknowledgement");
  });
}

test("a newer viewport and IME draft survive a stale write and busy interval", async () => {
  const {bridge, sent, update} = await mount();
  bridge.setViewState({scale: 1});
  bridge.setViewState({scale: 3});
  bridge.setDraft(true);
  await update({busy: true});
  sent[1].reply(409);
  await settle();
  assert.equal(sent.length, 2);
  await update({reloading: true});
  assert.deepEqual(sent[2].data, {seq: 3, draft: true, state: {scale: 3}});
  sent[2].reply(204);
});

test("a rejected viewport does not suppress a new draft flag", async () => {
  const {bridge, sent} = await mount();
  bridge.setDraft(true);
  bridge.setViewState({text: "x".repeat(9000)});
  bridge.setDraft(false);
  sent[1].reply(204);
  await settle();
  sent[2].reply(400);
  await settle();
  assert.equal(sent.length, 4);
  assert.deepEqual(sent[3].data, {seq: 1, draft: false});
  sent[3].reply(204);
  await settle();
  assert.equal(sent.length, 4);
});

test("circular view state never prevents protection of an input", async () => {
  const {bridge, sent} = await mount();
  const invalid = {};
  invalid.self = invalid;
  bridge.setViewState({scale: 1});
  bridge.setDraft(true);
  bridge.setViewState(invalid);
  sent[1].reply(204);
  await settle();
  assert.deepEqual(sent[2].data, {seq: 1, draft: true});
  sent[2].reply(204);
  await settle();
  assert.equal(sent.length, 3);
});
