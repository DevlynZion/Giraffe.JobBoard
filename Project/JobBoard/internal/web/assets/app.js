(() => {
  "use strict";

  const STALE_MESSAGE = "Connection lost — data may be stale. Changes are disabled until JobBoard is reachable again.";
  const WRITE_UNREACHABLE_MESSAGE = "JobBoard could not be reached. Your change may not have been saved.";
  const READ_UNREACHABLE_MESSAGE = "JobBoard could not be reached. Try again.";
  const STREAM_GONE_MESSAGE = "What this page shows is no longer available to you. Changes are disabled. Reload the page, or go to your boards.";
  const SIGNED_OUT_MESSAGE = "You are signed out. Changes are disabled. Sign in again to go on.";
  const FRAGMENT_GONE_MESSAGE = "No longer available.";
  const SILENCE_LIMIT_MS = 60000;
  const HIDDEN_LIMIT_MS = 10000;
  const REFRESH_DELAY_MS = 100;
  const REFRESH_INTERVAL_MS = 1000;
  const CARDS_PER_REQUEST = 100;
  const TOUCH_DRAG_DELAY_MS = 150;
  const NOT_DRAGGABLE = ".card[aria-busy], button, .pull a";
  const PRIORITY_FIRST_MESSAGE = "Tickets are ordered by priority first, so a drag changes the order only among tickets of the same priority.";
  const RETRY_SHORTEST_MS = 1000;
  const RETRY_LONGEST_MS = 60000;
  const PASSKEYS_UNSUPPORTED_MESSAGE = "This browser cannot use passkeys here. Use a current version of your browser, and open JobBoard at its http://localhost address.";
  const PASSKEY_PROBLEMS = {
    NotAllowedError: "No passkey was used: the request was cancelled or timed out. Try again.",
    InvalidStateError: "This device already has a passkey for your account.",
    NotSupportedError: "This device cannot make a passkey that JobBoard accepts.",
    SecurityError: PASSKEYS_UNSUPPORTED_MESSAGE,
  };
  const NO_EPIC_LANE = "none";
  const CELL_STEP = 50;
  const WRITE_CONTROLS = "[data-write], [hx-post], [hx-put], [hx-patch], [hx-delete], form[method=post]";
  const DISABLED_BY_US = "data-disabled-offline";

  const connection = document.getElementById("connection");
  const notice = document.getElementById("notice");
  const board = document.getElementById("board");
  const moveMenu = document.getElementById("move-menu");
  const requestKeys = new WeakMap();
  const moving = new Set();
  const closedLanes = new Set();
  let writable = true;
  let live = null;
  let press = null;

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
    if (board) {
      board.querySelectorAll(".cards").forEach((list) => Sortable.get(list)?.option("disabled", !writable));
    }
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

  function signInAgain(response) {
    goToSignIn(response.headers.get("HX-Redirect"));
    throw new SignedOut();
  }

  function isLasting(status) {
    return status >= 400 && status < 500 && ![401, 408, 429].includes(status);
  }

  function noticeArea() {
    return Array.from(document.querySelectorAll("dialog[open] [data-notice]")).pop() || notice;
  }

  function openDialogs() {
    for (const dialog of document.querySelectorAll("dialog[data-modal]:not([open])")) {
      dialog.addEventListener("close", () => dialog.remove());
      dialog.showModal();
    }
  }

  function closeDialogs() {
    for (const dialog of Array.from(document.querySelectorAll("dialog[data-modal][open]")).reverse()) {
      dialog.close();
      dialog.remove();
    }
  }

  function setUpDialogs() {
    document.addEventListener("htmx:load", openDialogs);
    document.addEventListener("htmx:beforeSwap", (event) => {
      if (event.detail.shouldSwap && !event.detail.target.closest("[data-dialogs]")) {
        closeDialogs();
      }
    });
  }

  function setUpRequests() {
    document.addEventListener("htmx:configRequest", (event) => {
      if (event.detail.verb !== "get") {
        event.detail.headers["Idempotency-Key"] = requestKeyFor(event.detail.elt, event.detail);
      }
    });
    document.addEventListener("htmx:configRequest", (event) => {
      if (event.detail.target?.id === "lanes") {
        event.detail.parameters.cell = expandedCells();
      }
    });
    document.addEventListener("htmx:beforeRequest", (event) => {
      if (event.detail.requestConfig.verb !== "get" && !writable) {
        event.preventDefault();
        return;
      }
      notice.textContent = "";
      noticeArea().textContent = "";
    });
    document.addEventListener("htmx:beforeOnLoad", (event) => requestKeys.delete(event.detail.elt));
    document.addEventListener("htmx:responseError", (event) => {
      const { xhr } = event.detail;
      const type = xhr.getResponseHeader("Content-Type") || "";
      noticeArea().textContent = type.startsWith("text/plain") && xhr.responseText ? xhr.responseText : `The request failed (${xhr.status}).`;
    });
    document.addEventListener("htmx:sendError", (event) => {
      noticeArea().textContent = event.detail.requestConfig.verb === "get" ? READ_UNREACHABLE_MESSAGE : WRITE_UNREACHABLE_MESSAGE;
    });
    document.addEventListener("htmx:afterSwap", applyWritable);
    document.addEventListener("submit", (event) => {
      if (!writable && event.target.method === "post") {
        event.preventDefault();
        event.stopImmediatePropagation();
      }
    }, true);
  }

  function setUpFilters() {
    document.addEventListener("formdata", ({ target, formData }) => {
      if (target.matches("form.filter")) {
        const empty = Array.from(formData).filter(([, value]) => !String(value).trim());
        empty.forEach(([name]) => formData.delete(name));
      }
    });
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
      if (name && type !== "hidden") {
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
    const { then, whenNeeded, approved } = form.dataset;
    if (approved !== undefined) {
      return;
    }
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
      noticeArea().textContent = "";
      try {
        await submitCeremony(form);
        if (form.dataset.next) {
          window.location.assign(form.dataset.next);
          return;
        }
        form.dataset.approved = "";
        form.removeAttribute("aria-busy");
        htmx.trigger(form, "jobboard:confirmed");
      } catch (error) {
        if (error instanceof SignedOut) {
          goToSignIn();
          return;
        }
        noticeArea().textContent = error.message;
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
    const { liveOn, liveTicket, liveEpic, liveAlso, liveFields } = element.dataset;
    const change = message.change || {};
    if (liveOn && !liveOn.split(/\s+/).includes(message.entity)) {
      return false;
    }
    if (liveFields && !liveFields.split(/\s+/).some((field) => field in change)) {
      return false;
    }
    if (liveAlso && ["ticket", "epic"].includes(message.entity)) {
      const also = liveAlso.split(/\s+/).filter(Boolean);
      if ([change.id, ...(change.blocked_by || [])].some((id) => also.includes(id))) {
        return true;
      }
    }
    const names = (entity, id) => {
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

  function cardOf(id) {
    return document.getElementById(`card-${id}`);
  }

  function cardsIn(list) {
    return Array.from(list.querySelectorAll(".card"));
  }

  function laneAround(element) {
    return element.closest("[data-lane]")?.dataset.lane;
  }

  function laneOf({ dataset: { epic } }) {
    if (!document.getElementById("lanes")) {
      return undefined;
    }
    return epic && board.querySelector(`[data-lane="${CSS.escape(epic)}"]`) ? epic : NO_EPIC_LANE;
  }

  function expandedCells() {
    return Array.from(board.querySelectorAll("[data-lane] .cards"), (list) => [list.closest(".column-body").id, Number(list.dataset.limit)])
      .filter(([, limit]) => limit > CELL_STEP)
      .map(([id, limit]) => `${id.replace(/^column-/, "")}:${limit}`);
  }

  function sourceOf(element) {
    const { liveSrc } = element.dataset;
    const cells = element.id === "lanes" ? expandedCells() : [];
    if (cells.length === 0) {
      return liveSrc;
    }
    const query = new URLSearchParams(cells.map((cell) => ["cell", cell]));
    return `${liveSrc}${liveSrc.includes("?") ? "&" : "?"}${query}`;
  }

  function listOf(card) {
    const lane = laneOf(card);
    const { column } = card.dataset;
    return document.querySelector(`#column-${lane ? `${lane}-${column}` : column} .cards`);
  }

  function headingOf(column) {
    return document.getElementById(`heading-${column}`).textContent;
  }

  function compareCards({ dataset: a }, { dataset: b }) {
    const byRank = a.rank === b.rank ? 0 : a.rank < b.rank ? -1 : 1;
    return a.priority - b.priority || byRank || a.created - b.created || a.ticket - b.ticket;
  }

  function placeCard(card) {
    const list = listOf(card);
    if (!list || "collapsed" in list.dataset) {
      return false;
    }
    const settled = cardsIn(list).filter((other) => other !== card && !moving.has(other.dataset.card));
    const next = settled.find((other) => compareCards(card, other) < 0) || null;
    if (!next && "more" in list.dataset) {
      return false;
    }
    if (card.parentElement !== list || card.nextElementSibling !== next) {
      list.insertBefore(card, next);
    }
    return true;
  }

  function putCard(card) {
    if (!placeCard(card)) {
      card.remove();
    }
    trimLists();
  }

  function countOf(shown, more) {
    if (shown === 0) {
      return more ? "More tickets" : "No tickets";
    }
    return more ? `${shown}+ tickets` : `${shown} ${shown === 1 ? "ticket" : "tickets"}`;
  }

  function trimLists() {
    for (const list of board.querySelectorAll(".cards:not([data-collapsed])")) {
      const cards = cardsIn(list);
      const limit = Number(list.dataset.limit);
      const more = "more" in list.dataset;
      if (more ? cards.length < limit : cards.length > limit) {
        live?.markElement(list.closest("[data-live-src]"));
      }
      const shown = more ? cards.filter((card, i) => i < limit || moving.has(card.dataset.card)) : cards;
      cards.filter((card) => !shown.includes(card)).forEach((card) => card.remove());
      const label = list.parentElement.querySelector(".column-count");
      if (label) {
        const [number, text] = label.children;
        number.textContent = `${shown.length}${more ? "+" : ""}`;
        text.textContent = countOf(shown.length, more);
      }
    }
  }

  function refreshAllCards() {
    if ("filterBlocked" in board.dataset) {
      live?.mark((element) => board.contains(element));
      live?.refreshSoon();
    } else {
      cardsIn(board).forEach((card) => live?.refreshCard(card.dataset.card));
    }
  }

  function showCards(html, ids) {
    const answer = document.createElement("template");
    answer.innerHTML = html;
    const fresh = new Map(cardsIn(answer.content).map((card) => [card.dataset.card, card]));
    let leftDone = false;
    for (const id of ids) {
      const [old, ...copies] = board.querySelectorAll(`[data-card="${CSS.escape(id)}"]`);
      copies.forEach((copy) => copy.remove());
      let card = fresh.get(id);
      leftDone ||= Boolean(card) && old?.dataset.column === "done" && card.dataset.column !== "done";
      const focused = old?.contains(document.activeElement);
      if (card && old && card.outerHTML === old.outerHTML) {
        card = old;
      } else {
        old?.remove();
      }
      if (card && placeCard(card)) {
        if (focused) {
          card.querySelector("[data-move-open]").focus();
        }
      } else {
        card?.remove();
      }
    }
    trimLists();
    applyWritable();
    if (leftDone) {
      refreshAllCards();
    }
  }

  function refreshCards({ entity, entity_id: entityID, change }) {
    if (!board || !change) {
      return;
    }
    const cards = cardsIn(board);
    if (entity === "epic") {
      cards.filter((card) => card.dataset.epic === change.id).forEach((card) => live.refreshCard(card.dataset.card));
      return;
    }
    if (entity === "comment" && "filterText" in board.dataset) {
      live.refreshCard(change.ticket);
      return;
    }
    if (entity === "pull_request") {
      const tickets = (change.ticket_ids || []).map(String);
      cards.filter((card) => tickets.includes(card.dataset.ticket)).forEach((card) => live.refreshCard(card.dataset.card));
      return;
    }
    if (!["ticket", "claim"].includes(entity)) {
      return;
    }
    const number = String(entityID);
    const card = cards.find((shown) => shown.dataset.ticket === number);
    const id = card ? card.dataset.card : change.id;
    const moved = change.column && "revision" in change;
    const mayBlockOthers = "closed" in change || "epic" in change || change.column === "done" || (moved && (!card || card.dataset.column === "done"));
    if (id) {
      live.refreshCard(id);
    }
    if (mayBlockOthers) {
      refreshAllCards();
    }
  }

  function neighbours(card, list = card.parentElement) {
    const peers = cardsIn(list).filter((other) => other === card || (other.dataset.priority === card.dataset.priority && !moving.has(other.dataset.card)));
    const at = peers.indexOf(card);
    return { previous: peers[at - 1], next: peers[at + 1] };
  }

  function droppedPosition(card) {
    const { previous, next } = neighbours(card);
    if (previous) {
      return { after: previous.dataset.card };
    }
    return next ? { before: next.dataset.card } : {};
  }

  function tell(text) {
    document.getElementById("board-status").textContent = text;
  }

  function sendMove(card, values) {
    const id = card.dataset.card;
    moving.add(id);
    card.setAttribute("aria-busy", "true");
    tell("");
    htmx.ajax("POST", `/tickets/${id}/move`, { source: card, swap: "none", values: { ...values, from: card.dataset.column } }).catch(() => {});
  }

  function finishMove(id, succeeded, html) {
    if (!moving.delete(id)) {
      return;
    }
    const card = cardOf(id);
    if (succeeded) {
      card?.removeAttribute("aria-busy");
      showCards(html, [id]);
      const shown = cardOf(id);
      if (shown) {
        const cards = cardsIn(shown.parentElement);
        const lane = laneOf(shown);
        const under = lane ? ` under ${document.getElementById(`lane-title-${lane}`).textContent}` : "";
        tell(`${id} is in ${headingOf(shown.dataset.column)}${under}, ${cards.indexOf(shown) + 1} of ${cards.length} shown.`);
      } else {
        tell(`${id} was moved. It is not among the tickets shown.`);
      }
    } else if (card) {
      card.removeAttribute("aria-busy");
      putCard(card);
    }
    live?.refreshCard(id);
  }

  function dropped({ item: card, to, originalEvent }) {
    const column = to.closest("[data-column]").dataset.column;
    const cancelled = originalEvent?.type === "dragend" || !writable;
    if (cancelled) {
      putCard(card);
      return;
    }
    const lane = laneAround(to);
    const joined = lane === laneOf(card) ? {} : { epic: lane };
    if (column === card.dataset.column) {
      const { previous, next } = neighbours(card);
      const inOrder = (!previous || compareCards(previous, card) < 0) && (!next || compareCards(card, next) < 0);
      if (inOrder && joined.epic) {
        sendMove(card, joined);
        return;
      }
      if (inOrder) {
        const siblings = cardsIn(to);
        const at = siblings.indexOf(card);
        putCard(card);
        if (cardsIn(to).indexOf(card) !== at) {
          tell(PRIORITY_FIRST_MESSAGE);
        }
        return;
      }
    }
    sendMove(card, { ...joined, to: column, ...droppedPosition(card) });
  }

  function dropEmptyStyles() {
    board.querySelectorAll('[style=""]').forEach((element) => element.removeAttribute("style"));
  }

  function holdUpdates() {
    press?.end();
    const watch = new AbortController();
    const { signal } = watch;
    const held = {
      dragged: false,
      ended: new Promise((resolve) => signal.addEventListener("abort", resolve)),
      end: () => {
        watch.abort();
        if (press === held) {
          press = null;
        }
      },
      release: () => {
        setTimeout(() => {
          dropEmptyStyles();
          held.end();
        });
      },
    };
    const endUnlessDragged = () => {
      if (!held.dragged) {
        held.end();
      }
    };
    document.addEventListener("dragstart", () => {
      held.dragged = true;
    }, { signal });
    document.addEventListener("pointercancel", ({ isPrimary }) => {
      if (isPrimary) {
        endUnlessDragged();
      }
    }, { signal });
    document.addEventListener("pointermove", ({ isPrimary, buttons }) => {
      if (isPrimary && buttons === 0) {
        endUnlessDragged();
      }
    }, { signal });
    document.addEventListener("pointerup", ({ isPrimary }) => {
      if (isPrimary && !held.dragged) {
        held.release();
      }
    }, { signal });
    window.addEventListener("blur", endUnlessDragged, { signal });
    press = held;
  }

  function holdUpdatesWhilePressed({ target, button, isPrimary }) {
    const startsDrag = writable && isPrimary && button === 0 && target.closest(".card") && !target.closest(NOT_DRAGGABLE);
    if (startsDrag && !press?.dragged) {
      holdUpdates();
    }
  }

  async function updatesAllowed() {
    while (press) {
      await press.ended;
    }
  }

  function setUpLists(root) {
    for (const list of root.querySelectorAll(".cards")) {
      if (Sortable.get(list)) {
        continue;
      }
      Sortable.create(list, {
        group: "board",
        draggable: ".card",
        filter: NOT_DRAGGABLE,
        preventOnFilter: false,
        delay: TOUCH_DRAG_DELAY_MS,
        delayOnTouchOnly: true,
        disabled: !writable,
        onStart: () => {
          board.style.minHeight = `${board.offsetHeight}px`;
          if (!press) {
            holdUpdates();
          }
          press.dragged = true;
        },
        onUnchoose: () => {
          press?.release();
        },
        onEnd: (event) => {
          dropped(event);
          board.style.minHeight = "";
        },
      });
    }
  }

  function fillLaneChoice(current) {
    const choice = document.getElementById("move-menu-lane");
    if (!choice) {
      return;
    }
    const others = Array.from(board.querySelectorAll("[data-lane]"), ({ dataset }) => dataset.lane).filter((lane) => lane !== current);
    choice.replaceChildren(...others.map((lane) => new Option(document.getElementById(`lane-title-${lane}`).textContent, lane)));
    choice.disabled = others.length === 0;
    moveMenu.querySelector("[data-move-lane]").disabled = others.length === 0;
  }

  function openMoveMenu(card) {
    const { card: id, column } = card.dataset;
    const { previous, next } = neighbours(card);
    const more = "more" in card.parentElement.dataset;
    const possible = { top: previous, up: previous, down: next, bottom: next || more };
    moveMenu.dataset.for = id;
    document.getElementById("move-menu-title").textContent = `Move ${id}`;
    document.getElementById("move-menu-ticket").textContent = card.querySelector("h3").textContent;
    for (const button of moveMenu.querySelectorAll("[data-write]")) {
      const { moveTo, movePlace } = button.dataset;
      if (movePlace || moveTo) {
        button.disabled = moveTo ? moveTo === column : !possible[movePlace];
      }
    }
    fillLaneChoice(laneOf(card));
    moveMenu.showModal();
  }

  function chooseMove({ moveTo, movePlace, moveLane }) {
    const card = cardOf(moveMenu.dataset.for);
    moveMenu.close();
    if (!card || card.hasAttribute("aria-busy")) {
      return;
    }
    if (moveTo) {
      sendMove(card, { to: moveTo });
      return;
    }
    if (moveLane !== undefined) {
      sendMove(card, { epic: document.getElementById("move-menu-lane").value });
      return;
    }
    const { previous, next } = neighbours(card);
    const positions = {
      top: { place: "top" },
      up: previous && { before: previous.dataset.card },
      down: next && { after: next.dataset.card },
      bottom: { place: "bottom" },
    };
    if (positions[movePlace]) {
      sendMove(card, { to: card.dataset.column, ...positions[movePlace] });
    }
  }

  function setUpBoard() {
    if (!board) {
      return;
    }
    document.addEventListener("htmx:load", (event) => {
      setUpLists(event.detail.elt);
      board.querySelectorAll("details[data-lane]").forEach((lane) => {
        lane.open = !closedLanes.has(lane.dataset.lane);
      });
    });
    board.addEventListener("pointerdown", holdUpdatesWhilePressed);
    board.addEventListener("click", ({ target }) => {
      const lane = target.closest("summary")?.closest("[data-lane]");
      if (lane) {
        closedLanes[lane.open ? "add" : "delete"](lane.dataset.lane);
      }
    });
    document.addEventListener("click", (event) => {
      const button = event.target.closest("[data-move-open], [data-move-to], [data-move-place], [data-move-lane]");
      if (!button || !writable) {
        return;
      }
      if ("moveOpen" in button.dataset) {
        openMoveMenu(button.closest(".card"));
      } else {
        chooseMove(button.dataset);
      }
    });
    moveMenu.addEventListener("close", () => cardOf(moveMenu.dataset.for)?.querySelector("[data-move-open]").focus());
    document.addEventListener("htmx:afterRequest", (event) => {
      const { requestConfig, successful, xhr } = event.detail;
      const [, id] = /^\/tickets\/([^/]+)\/move$/.exec(requestConfig.path) || [];
      if (id) {
        finishMove(id, successful, xhr.responseText);
      }
    });
    document.addEventListener("jobboard:created", (event) => {
      const { id } = event.detail;
      tell(`${id} was added to ${headingOf("backlog")}.`);
      live.refreshCard(id);
    });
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
      this.cards = new Set();
      this.refreshedAt = -REFRESH_INTERVAL_MS;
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
          if (error instanceof StreamGone || error instanceof SignedOut) {
            setWritable(false);
            connection.textContent = error instanceof SignedOut ? SIGNED_OUT_MESSAGE : STREAM_GONE_MESSAGE;
            return;
          }
        }
        this.reconnecting = true;
        this.changed.clear();
        this.cards.clear();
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
          signInAgain(response);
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
        refreshCards(message);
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

    markElement(element) {
      this.changed.add(element.id);
      this.refreshSoon();
    }

    markAll() {
      this.mark(() => true);
    }

    refreshCard(id) {
      this.cards.add(id);
      this.refreshSoon();
    }

    refreshSoon() {
      if ((this.changed.size === 0 && this.cards.size === 0) || this.refreshing) {
        return;
      }
      const { controller } = this;
      const pause = REFRESH_INTERVAL_MS - (performance.now() - this.refreshedAt);
      this.refreshing = wait(Math.max(REFRESH_DELAY_MS, pause))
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
      await updatesAllowed();
      this.refreshedAt = performance.now();
      const ids = Array.from(this.changed).filter((id) => !this.replacedAround(id));
      this.changed.clear();
      for (const id of ids) {
        await this.replace(id);
      }
      const cards = Array.from(this.cards).filter((id) => !moving.has(id));
      this.cards.clear();
      for (let i = 0; i < cards.length; i += CARDS_PER_REQUEST) {
        await this.replaceCards(cards.slice(i, i + CARDS_PER_REQUEST));
      }
    }

    replacedAround(id) {
      const around = document.getElementById(id)?.parentElement.closest("[data-live-src][id]");
      return Boolean(around) && this.changed.has(around.id);
    }

    fetchFragment(path) {
      return fetch(path, {
        cache: "no-store",
        headers: { "HX-Request": "true", "HX-Current-URL": window.location.href },
        signal: this.controller.signal,
      });
    }

    async replaceCards(ids) {
      const query = new URLSearchParams(ids.map((id) => ["id", id]));
      const response = await this.fetchFragment(`${board.dataset.cards}${board.dataset.cards.includes("?") ? "&" : "?"}${query}`);
      if (response.status === 401) {
        signInAgain(response);
      }
      if (!response.ok) {
        throw new Error(`the cards answered ${response.status}`);
      }
      const html = await response.text();
      await updatesAllowed();
      showCards(html, ids.filter((id) => !moving.has(id)));
    }

    async replace(id) {
      const element = document.getElementById(id);
      if (!element || !element.dataset.liveSrc) {
        return;
      }
      const response = await this.fetchFragment(sourceOf(element));
      if (response.status === 401) {
        signInAgain(response);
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
      await updatesAllowed();
      if (moving.size > 0) {
        this.changed.add(id);
        return;
      }
      if (element.isConnected) {
        const focused = element.contains(document.activeElement) && document.activeElement.closest(".card");
        htmx.swap(element, html, { swapStyle: "outerHTML", swapDelay: 0, settleDelay: 0 });
        applyWritable();
        if (focused) {
          cardOf(focused.dataset.card)?.querySelector("[data-move-open]").focus();
        }
      }
    }
  }

  setUpCSRF();
  setUpRequests();
  setUpDialogs();
  setUpFilters();
  setUpPasskeys();
  setUpTimeLeft();
  setUpBoard();
  const { liveStream, liveSeq } = document.body.dataset;
  if (liveStream) {
    live = new LiveUpdates(liveStream, liveSeq);
    live.run();
  }
})();
