// The host supplies this bridge from the page's own ephemeral origin.
// No document IDs, file paths or other providers' state are visible here.
(() => {
  "use strict";
  let latest = null;
  let posting = false;
  let draft = false;
  let edit = 0;
  let paused;
  let queuedState;
  let sending = false;
  async function remember() {
    if (sending || !latest || (latest.busy && !latest.reloading)) return;
    sending = true;
    const state = queuedState;
    queuedState = undefined;
    const {seq} = latest;
    const sentDraft = draft || posting;
    let retryState = false, draftOnly = false;
    try {
      let body;
      try {
        body = JSON.stringify({seq, draft:sentDraft, state});
      } catch {
        // A non-serializable viewport must never suppress draft protection.
        body = JSON.stringify({seq, draft:sentDraft});
      }
      const response = await fetch("/_gode/view", {
        method: "POST", headers: {"Content-Type":"application/json"},
        body
      });
      retryState = response.status === 409;
      draftOnly = response.status === 400 && state !== undefined;
    } catch {
      retryState = true;
    } finally {
      sending = false;
      // The host can reject seq before its change notification reaches
      // this page. Keep the last unconfirmed viewport but do not start
      // an immediate retry loop on a stale sequence.
      const changed = seq !== latest.seq || (draft || posting) !== sentDraft || queuedState !== undefined;
      if (retryState && queuedState === undefined) queuedState = state;
      if (changed || draftOnly) remember();
    }
  }
  const listeners = new Set();
  async function read() {
    const response = await fetch("/_gode/state", {cache: "no-store"});
    if (!response.ok) throw new Error("Page unavailable");
    const value = await response.json();
    if (latest && latest.seq >= value.seq) return;
    latest = value;
    if (value.reloading) {
      // Never blur a draft to force a commit. A negative reply keeps this
      // page mounted. Otherwise stop new input before the final handshake.
      if (!draft && !posting && paused === undefined) {
        paused = {inert:document.documentElement.inert, focus:document.activeElement};
        document.documentElement.inert = true;
      }
      remember();
      return;
    }
    if (paused) {
      document.documentElement.inert = paused.inert;
      paused.focus?.focus({preventScroll:true});
      paused = undefined;
    }
    if (!value.busy) remember();
    for (const update of listeners) update(value);
  }
  const bridge = {
    setViewState(state) { queuedState = state; remember(); },
    setDraft(value) { edit++; draft = !!value; remember(); },
    subscribe(update) {
      if (typeof update !== "function") throw new TypeError("Expected a listener");
      listeners.add(update);
      if (latest) update(latest);
      return () => listeners.delete(update);
    },
    async postMessage(payload) {
      if (!latest || posting || latest.busy || latest.readOnly) return false;
      posting = true;
      const submitted = edit;
      const {seq, revision, viewVersion} = latest;
      try {
        const response = await fetch("/_gode/event", {
          method: "POST",
          headers: {"Content-Type": "application/json"},
          body: JSON.stringify({type: "message", seq, revision, viewVersion, payload})
        });
        if (!response.ok) await read();
        else if (submitted === edit) draft = false;
        return response.ok;
      } finally {
        posting = false;
        remember();
      }
    }
  };
  Object.defineProperty(window, "gode", {value: Object.freeze(bridge)});
  document.addEventListener("input", () => bridge.setDraft(true), true);
  document.addEventListener("compositionstart", () => bridge.setDraft(true), true);
  // Only the page knows when a local edit was actually cancelled. Escape
  // can close an IME or popup while the underlying text is still dirty.
  window.mygo.on("gode.surface.changed", () => { read().catch(() => {}); });
  read().catch(() => {});
})();
