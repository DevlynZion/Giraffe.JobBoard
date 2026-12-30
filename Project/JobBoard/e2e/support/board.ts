import { randomUUID } from "node:crypto";
import { type Locator, type Page, expect } from "@playwright/test";

type Column = "backlog" | "ready" | "in_progress" | "review" | "done";

type Place = Column | { lane: string; column: Column };

type Answer = {
  status: number;
  body: { data?: { id: string }; error?: { code: string; details?: { step_up_id?: string; url?: string } } };
};

export type Confirmation = { id: string; url: string };

async function send(page: Page, method: "POST" | "PATCH", path: string, body: object, stepUp = ""): Promise<Answer> {
  return page.evaluate(
    async ([verb, address, payload, key, confirmation]) => {
      const token = document.querySelector<HTMLMetaElement>('meta[name="csrf-token"]')!.content;
      const headers = {
        "Content-Type": "application/json",
        "Idempotency-Key": key,
        "X-CSRF-Token": token,
        ...(confirmation && { "Jobboard-Step-Up": confirmation }),
      };
      const response = await fetch(address, { method: verb, headers, body: payload });
      return { status: response.status, body: await response.json() };
    },
    [method, `/api/v1${path}`, JSON.stringify(body), randomUUID(), stepUp] as const,
  );
}

function post(page: Page, path: string, body: object, stepUp = "") {
  return send(page, "POST", path, body, stepUp);
}

function boardBody(key: string) {
  return { key, name: `Board ${key}` };
}

export async function askForBoard(page: Page, key: string): Promise<Confirmation> {
  const { body } = await post(page, "/boards", boardBody(key));
  expect(body.error?.code).toBe("step_up_required");
  const { step_up_id: id, url } = body.error!.details!;
  return { id: id!, url: url! };
}

export async function createConfirmedBoard(page: Page, key: string, { id }: Confirmation) {
  const answer = await post(page, "/boards", boardBody(key), id);
  expect(answer, JSON.stringify(answer.body)).toMatchObject({ status: 201 });
}

export async function openNewBoard(page: Page, key: string) {
  await page.goto("/");
  const confirmation = await askForBoard(page, key);
  const approved = await post(page, `/step-ups/${confirmation.id}/approve`, {});
  expect(approved.body.error).toBeUndefined();
  await createConfirmedBoard(page, key, confirmation);
  await page.goto(`/boards/${key}`);
}

export async function createEpic(page: Page, key: string, title: string): Promise<string> {
  const answer = await post(page, `/boards/${key}/epics`, { title });
  expect(answer, JSON.stringify(answer.body)).toMatchObject({ status: 201 });
  return answer.body.data!.id;
}

export async function openNewTicketForm(page: Page) {
  const title = page.getByLabel("New ticket");
  if (!(await title.isVisible())) {
    await page.getByText("Add item").click();
  }
  await expect(title).toBeVisible();
}

export async function addTicket(page: Page, title: string, place: Place = "backlog"): Promise<Locator> {
  await openNewTicketForm(page);
  await page.getByLabel("New ticket").fill(title);
  await page.getByRole("button", { name: "Add", exact: true }).click();
  const card = cardIn(page, place, title);
  await expect(card).toBeVisible();
  return card;
}

export function columnAt(page: Page, place: Place) {
  if (typeof place === "string") {
    return page.locator(`#column-${place}`);
  }
  return page.locator(`details.lane[data-lane="${place.lane}"] .column-body[data-column="${place.column}"]`);
}

export function cardIn(page: Page, place: Place, title: string) {
  return columnAt(page, place).locator(".card").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
}

export async function pressCard(page: Page, title: string, place: Place) {
  await cardIn(page, place, title).locator(".card-id").hover();
  await page.mouse.down();
}

export async function movePressedCard(page: Page, title: string, to: Place) {
  const box = await columnAt(page, to).locator(".cards").boundingBox();
  if (!box) {
    throw new Error(`the column ${JSON.stringify(to)} is not shown`);
  }
  await page.mouse.move(box.x + box.width / 2, box.y + Math.min(box.height / 2, 40), { steps: 12 });
  await expect(cardIn(page, to, title)).toBeVisible();
}

export async function startDrag(page: Page, title: string, from: Place, to: Place) {
  await pressCard(page, title, from);
  await movePressedCard(page, title, to);
}

export async function drag(page: Page, title: string, from: Place, to: Place) {
  await startDrag(page, title, from, to);
  await page.mouse.up();
}

export async function renameTicket(page: Page, id: string, title: string) {
  const shown = await page.request.get(`/api/v1/tickets/${id}`);
  const { revision } = (await shown.json()).data;
  const answer = await send(page, "PATCH", `/tickets/${id}`, { revision, title });
  expect(answer, JSON.stringify(answer.body)).toMatchObject({ status: 200 });
}

export async function holdBackCards(page: Page, key: string, text: string) {
  let isHeld = () => {};
  let openGate = () => {};
  const held = new Promise<void>((resolve) => {
    isHeld = resolve;
  });
  const gate = new Promise<void>((resolve) => {
    openGate = resolve;
  });
  await page.route(`**/boards/${key}/cards?*`, async (route) => {
    const response = await route.fetch();
    if ((await response.text()).includes(text)) {
      isHeld();
      await gate;
    }
    await route.fulfill({ response });
  });
  return {
    held,
    letThrough: async () => {
      const answered = page.waitForResponse((response) => new URL(response.url()).pathname === `/boards/${key}/cards`);
      openGate();
      await (await answered).finished();
      await page.unrouteAll({ behavior: "wait" });
      await page.evaluate(() => fetch("/healthz", { cache: "no-store" }).then((response) => response.text()));
    },
  };
}
