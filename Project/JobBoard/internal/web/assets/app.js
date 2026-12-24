(() => {
  "use strict";

  const STALE_MESSAGE = "Connection lost — data may be stale. Changes are disabled until JobBoard is reachable again.";
  const WRITE_UNREACHABLE_MESSAGE = "JobBoard could not be reached. Your change may not have been saved.";
  const READ_UNREACHABLE_MESSAGE = "JobBoard could not be reached. Try again.";
  const STREAM_GONE_MESSAGE = "What this page shows is no longer available to you. Changes are disabled. Reload the page, or go to your boards.";
  const FRAGMENT_GONE_MESSAGE = "No longer available.";
  const SILENCE_LIMIT_MS = 60000;
  const HIDDEN_LIMIT_MS = 10000;
  const REFRESH_DELAY_MS = 100;
  const RETRY_SHORTEST_MS = 1000;
  const RETRY_LONGEST_MS = 60000;
  const WRITE_CONTROLS = "[data-write], [hx-post], [hx-put], [hx-patch], [hx-delete], form[method=post]";
  const DISABLED_BY_US = "data-disabled-offline";

  const connection = document.getElementById("connection");
  const notice = document.getElementById("notice");
  const requestKeys = new WeakMap();
  let writable = true;

  const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

  function newRequestKey() {
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  }

  function setUpCSRF() {
    const meta = document.querySelector('meta[name="csrf-token"]');
    if (meta) {
      document.body.setAttribute("hx-headers", JSON.stringify({ "X-CSRF-Token": meta.content }));
    }
  }

  function requestKeyFor(element, request) {
    const signature = JSON.stringify([request.verb, request.path, Array.from(request.formData.entries(), ([name, value]) => [name, String(value)])]);
    const kept = requestKeys.get(element);
    if (kept && kept.signature === signature) {
      return kept.key;
    }
    const key = newRequestKey();
    requestKeys.set(element, { signature, key });
    return key;
  }

  function buttonsOf(control) {
    if (control instanceof HTMLFormElement) {
      return Array.from(control.elements).filter((e) => e.type === "submit" || e.type === "image");
    }
    return "disabled" in control ? [control] : [];
  }

  function applyWritable() {
    if (writable) {
      for (const element of document.querySelectorAll(`[${DISABLED_BY_US}]`)) {
        element.removeAttribute(DISABLED_BY_US);
        element.disabled = false;
      }
      return;
    }
    for (const control of document.querySelectorAll(WRITE_CONTROLS)) {
      for (const element of buttonsOf(control)) {
        if (!element.disabled) {
          element.disabled = true;
          element.setAttribute(DISABLED_BY_US, "");
        }
      }
    }
  }

  function setWritable(value) {
    writable = value;
    applyWritable();
  }

  function goToSignIn(response) {
    const here = window.location.pathname + window.location.search;
    window.location.href = response.headers.get("HX-Redirect") || `/sign-in?next=${encodeURIComponent(here)}`;
  }

  function isLasting(status) {
    return status >= 400 && status < 500 && ![401, 408, 429].includes(status);
  }

  function setUpRequests() {
    document.addEventListener("htmx:configRequest", (event) => {
      if (event.detail.verb !== "get") {
        event.detail.headers["Idempotency-Key"] = requestKeyFor(event.detail.elt, event.detail);
      }
    });
    document.addEventListener("htmx:beforeRequest", (event) => {
      if (event.detail.requestConfig.verb !== "get" && !writable) {
        event.preventDefault();
        return;
      }
      notice.textContent = "";
    });
    document.addEventListener("htmx:beforeOnLoad", (event) => requestKeys.delete(event.detail.elt));
    document.addEventListener("htmx:responseError", (event) => {
      const { xhr } = event.detail;
      const type = xhr.getResponseHeader("Content-Type") || "";
      notice.textContent = type.startsWith("text/plain") && xhr.responseText ? xhr.responseText : `The request failed (${xhr.status}).`;
    });
    document.addEventListener("htmx:sendError", (event) => {
      notice.textContent = event.detail.requestConfig.verb === "get" ? READ_UNREACHABLE_MESSAGE : WRITE_UNREACHABLE_MESSAGE;
    });
    document.addEventListener("htmx:afterSwap", applyWritable);
    document.addEventListener("submit", (event) => {
      if (!writable && event.target.method === "post") {
        event.preventDefault();
        event.stopImmediatePropagation();
      }
    }, true);
  }

  function concerns(element, message) {
    const { liveOn, liveTicket, liveEpic } = element.dataset;
    if (liveOn && !liveOn.split(/\s+/).includes(message.entity)) {
      return false;
    }
    const names = (entity, id) => {
      const change = message.change || {};
      return (message.entity === entity && String(message.entity_id) === id) || String(change[`${entity}_id`]) === id;
    };
    return (!liveTicket || names("ticket", liveTicket)) && (!liveEpic || names("epic", liveEpic));
  }

  function parseFrame(text) {
    const frame = { event: "message", id: null, data: "" };
    for (const line of text.split("\n")) {
      const colon = line.indexOf(":");
      if (colon <= 0) {
        continue;
      }
      const value = line.slice(colon + 1).replace(/^ /, "");
      switch (line.slice(0, colon)) {
        case "event":
          frame.event = value;
          break;
        case "id":
          frame.id = value;
          break;
        case "data":
          frame.data += value;
          break;
      }
    }
    return frame;
  }

  class StreamGone extends Error {}

  class LiveUpdates {
    constructor(stream, seq) {
      this.stream = stream;
      this.lastID = seq;
      this.failures = 0;
      this.reconnecting = false;
      this.paused = false;
      this.controller = null;
      this.changed = new Set();
      this.refreshing = null;
      this.hiddenTimer = 0;
    }

    async run() {
      document.addEventListener("visibilitychange", () => this.watchVisibility());
      this.watchVisibility();
      for (;;) {
        await this.untilVisible();
        try {
          await this.follow();
        } catch (error) {
          console.info("live updates interrupted", error);
          if (error instanceof StreamGone) {
            setWritable(false);
            connection.textContent = STREAM_GONE_MESSAGE;
            return;
          }
        }
        this.reconnecting = true;
        this.changed.clear();
        setWritable(false);
        if (!this.paused) {
          connection.textContent = STALE_MESSAGE;
          await wait(this.retryDelay());
        }
      }
    }

    retryDelay() {
      const ceiling = Math.min(RETRY_LONGEST_MS, RETRY_SHORTEST_MS * 4 * 2 ** this.failures);
      this.failures += 1;
      return RETRY_SHORTEST_MS + Math.random() * (ceiling - RETRY_SHORTEST_MS);
    }

    watchVisibility() {
      clearTimeout(this.hiddenTimer);
      if (document.hidden) {
        this.hiddenTimer = setTimeout(() => {
          this.paused = true;
          this.stop();
        }, HIDDEN_LIMIT_MS);
      }
    }

    async untilVisible() {
      while (document.hidden && this.paused) {
        await new Promise((resolve) => document.addEventListener("visibilitychange", resolve, { once: true }));
      }
      this.paused = false;
    }

    stop() {
      if (this.controller) {
        this.controller.abort();
      }
    }

    async follow() {
      const controller = new AbortController();
      this.controller = controller;
      let silence = 0;
      const heard = () => {
        clearTimeout(silence);
        silence = setTimeout(() => controller.abort(), SILENCE_LIMIT_MS);
      };
      heard();
      try {
        const response = await fetch(this.stream, {
          cache: "no-store",
          headers: { Accept: "text/event-stream", "Last-Event-ID": this.lastID },
          signal: controller.signal,
        });
        if (response.status === 401) {
          goToSignIn(response);
        }
        if (isLasting(response.status)) {
          throw new StreamGone(`event stream answered ${response.status}`);
        }
        if (!response.ok) {
          throw new Error(`event stream answered ${response.status}`);
        }
        if (this.reconnecting) {
          this.markAll();
          await this.refresh();
        }
        this.failures = 0;
        connection.textContent = "";
        setWritable(true);
        await this.read(response.body.getReader(), heard);
      } finally {
        clearTimeout(silence);
        controller.abort();
      }
    }

    async read(reader, heard) {
      const decoder = new TextDecoder();
      let buffer = "";
      for (;;) {
        const { done, value } = await reader.read();
        if (done) {
          throw new Error("event stream ended");
        }
        heard();
        buffer += decoder.decode(value, { stream: true });
        const frames = buffer.split("\n\n");
        buffer = frames.pop();
        frames.map(parseFrame).forEach((frame) => this.receive(frame));
      }
    }

    receive(frame) {
      if (frame.event === "refresh") {
        this.markAll();
      } else if (frame.event === "change") {
        const message = JSON.parse(frame.data);
        this.mark((element) => concerns(element, message));
      }
      if (frame.id !== null) {
        this.lastID = frame.id;
      }
      this.refreshSoon();
    }

    mark(matches) {
      for (const element of document.querySelectorAll("[data-live-src][id]")) {
        if (matches(element)) {
          this.changed.add(element.id);
        }
      }
    }

    markAll() {
      this.mark(() => true);
    }

    refreshSoon() {
      if (this.changed.size === 0 || this.refreshing) {
        return;
      }
      const { controller } = this;
      this.refreshing = wait(REFRESH_DELAY_MS)
        .then(() => (controller.signal.aborted ? undefined : this.refresh()))
        .catch(() => controller.abort())
        .finally(() => {
          this.refreshing = null;
          if (!controller.signal.aborted) {
            this.refreshSoon();
          }
        });
    }

    async refresh() {
      const ids = Array.from(this.changed);
      this.changed.clear();
      for (const id of ids) {
        await this.replace(id);
      }
    }

    async replace(id) {
      const element = document.getElementById(id);
      if (!element || !element.dataset.liveSrc) {
        return;
      }
      const response = await fetch(element.dataset.liveSrc, {
        cache: "no-store",
        headers: { "HX-Request": "true", "HX-Current-URL": window.location.href },
        signal: this.controller.signal,
      });
      if (response.status === 401) {
        goToSignIn(response);
      }
      if (isLasting(response.status)) {
        element.removeAttribute("data-live-src");
        element.textContent = FRAGMENT_GONE_MESSAGE;
        return;
      }
      if (!response.ok) {
        throw new Error(`${element.dataset.liveSrc} answered ${response.status}`);
      }
      const html = await response.text();
      if (element.isConnected) {
        htmx.swap(element, html, { swapStyle: "outerHTML", swapDelay: 0, settleDelay: 0 });
        applyWritable();
      }
    }
  }

  setUpCSRF();
  setUpRequests();
  const { liveStream, liveSeq } = document.body.dataset;
  if (liveStream) {
    new LiveUpdates(liveStream, liveSeq).run();
  }
})();
