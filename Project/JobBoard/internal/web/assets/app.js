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
  const PASSKEYS_UNSUPPORTED_MESSAGE = "This browser cannot use passkeys here. Use a current version of your browser, and open JobBoard at its http://localhost address.";
  const PASSKEY_PROBLEMS = {
    NotAllowedError: "No passkey was used: the request was cancelled or timed out. Try again.",
    InvalidStateError: "This device already has a passkey for your account.",
    NotSupportedError: "This device cannot make a passkey that JobBoard accepts.",
    SecurityError: PASSKEYS_UNSUPPORTED_MESSAGE,
  };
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

  function csrfToken() {
    const meta = document.querySelector('meta[name="csrf-token"]');
    return meta ? meta.content : "";
  }

  function setUpCSRF() {
    const token = csrfToken();
    if (token) {
      document.body.setAttribute("hx-headers", JSON.stringify({ "X-CSRF-Token": token }));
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

  function goToSignIn(redirect) {
    const here = window.location.pathname + window.location.search;
    window.location.href = redirect || `/signin?next=${encodeURIComponent(here)}`;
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

  class SignedOut extends Error {}

  class Refused extends Error {
    constructor(code, details, message) {
      super(message);
      this.code = code;
      this.details = details;
    }
  }

  function refusalText(status, error) {
    const { reason, retry_after_seconds: seconds } = error.details || {};
    const text = reason || error.message || `The request failed (${status})`;
    const retry = seconds ? `; try again in ${seconds} s` : "";
    return `${text.charAt(0).toUpperCase()}${text.slice(1)}${retry}.`;
  }

  async function send(path, body, needsSession = csrfToken() !== "") {
    const headers = { "Content-Type": "application/json", "Idempotency-Key": newRequestKey() };
    const csrf = csrfToken();
    if (csrf) {
      headers["X-CSRF-Token"] = csrf;
    }
    let response;
    try {
      response = await fetch(path, { method: "POST", cache: "no-store", headers, body: JSON.stringify(body) });
    } catch {
      throw new Error(WRITE_UNREACHABLE_MESSAGE);
    }
    const answer = await response.json().catch(() => ({}));
    if (response.status === 401 && needsSession) {
      throw new SignedOut();
    }
    if (!response.ok) {
      const error = answer.error || {};
      throw new Refused(error.code, error.details || {}, refusalText(response.status, error));
    }
    return answer.data;
  }

  function usePasskey(kind, options) {
    if (kind === "create") {
      return navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(options.publicKey) });
    }
    return navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(options.publicKey) });
  }

  async function runCeremony(form) {
    if (!window.PublicKeyCredential || !PublicKeyCredential.parseCreationOptionsFromJSON) {
      throw new Error(PASSKEYS_UNSUPPORTED_MESSAGE);
    }
    const { passkey, begin, finish } = form.dataset;
    const fields = {};
    for (const { name, type, value, checked } of form.elements) {
      if (name) {
        fields[name] = type === "checkbox" ? checked : value.trim();
      }
    }
    const { passkey_name: passkeyName, ...asked } = fields;
    const ceremony = await send(begin, asked);
    let credential;
    try {
      credential = await usePasskey(passkey, ceremony.options);
    } catch (error) {
      console.info("passkey not used", error);
      throw new Error(PASSKEY_PROBLEMS[error.name] || `The passkey could not be used (${error.name}).`);
    }
    await send(finish, { ceremony_id: ceremony.ceremony_id, name: passkeyName, credential: credential.toJSON() }, false);
  }

  function needsPasskey(error) {
    return error instanceof Refused && error.code === "forbidden" && error.details.field === "web_session";
  }

  async function submitCeremony(form) {
    const { then, whenNeeded } = form.dataset;
    if (whenNeeded === undefined) {
      await runCeremony(form);
    } else {
      try {
        await send(then, {});
        return;
      } catch (error) {
        if (!needsPasskey(error)) {
          throw error;
        }
      }
      await runCeremony(form);
    }
    if (then) {
      await send(then, {});
    }
  }

  function hideCode() {
    const field = document.querySelector("form[data-passkey] input[name=code]");
    if (!field) {
      return;
    }
    const address = new URL(window.location.href);
    if (address.searchParams.has("code")) {
      address.searchParams.delete("code");
      window.history.replaceState({ code: field.value }, "", address);
    } else if (!field.value && window.history.state?.code) {
      field.value = window.history.state.code;
    }
  }

  function setUpPasskeys() {
    hideCode();
    document.addEventListener("submit", async (event) => {
      const form = event.target;
      if (!form.dataset.passkey) {
        return;
      }
      event.preventDefault();
      if (form.hasAttribute("aria-busy")) {
        return;
      }
      form.setAttribute("aria-busy", "true");
      notice.textContent = "";
      try {
        await submitCeremony(form);
        window.location.assign(form.dataset.next);
      } catch (error) {
        if (error instanceof SignedOut) {
          goToSignIn();
          return;
        }
        notice.textContent = error.message;
        form.removeAttribute("aria-busy");
      }
    });
  }

  function setUpTimeLeft() {
    const shown = document.querySelector("[data-seconds-left]");
    if (!shown) {
      return;
    }
    const end = Date.now() + Number(shown.dataset.secondsLeft) * 1000;
    const timer = setInterval(() => {
      const seconds = Math.ceil((end - Date.now()) / 1000);
      if (seconds <= 0) {
        clearInterval(timer);
        window.location.reload();
        return;
      }
      shown.textContent = `${Math.floor(seconds / 60)} min ${seconds % 60} s`;
    }, 1000);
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
          goToSignIn(response.headers.get("HX-Redirect"));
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
        goToSignIn(response.headers.get("HX-Redirect"));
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
  setUpPasskeys();
  setUpTimeLeft();
  const { liveStream, liveSeq } = document.body.dataset;
  if (liveStream) {
    new LiveUpdates(liveStream, liveSeq).run();
  }
})();
