import { randomUUID } from "node:crypto";
import { type Locator, type Page, expect } from "@playwright/test";

type Column = "backlog" | "ready" | "in_progress" | "review" | "done";

type Answer = {
  status: number;
  body: { error?: { code: string; details?: { step_up_id?: string; url?: string } } };
};

export type Confirmation = { id: string; url: string };

async function post(page: Page, path: string, body: object, stepUp = ""): Promise<Answer> {
  return page.evaluate(
    async ([address, payload, key, confirmation]) => {
      const token = document.querySelector<HTMLMetaElement>('meta[name="csrf-token"]')!.content;
      const headers = {
        "Content-Type": "application/json",
        "Idempotency-Key": key,
        "X-CSRF-Token": token,
        ...(confirmation && { "Jobboard-Step-Up": confirmation }),
      };
      const response = await fetch(address, { method: "POST", headers, body: payload });
      return { status: response.status, body: await response.json() };
    },
    [`/api/v1${path}`, JSON.stringify(body), randomUUID(), stepUp] as const,
  );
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

export async function openNewTicketForm(page: Page) {
  const title = page.getByLabel("New ticket");
  if (!(await title.isVisible())) {
    await page.getByText("Add item").click();
  }
  await expect(title).toBeVisible();
}

export async function addTicket(page: Page, title: string): Promise<Locator> {
  await openNewTicketForm(page);
  await page.getByLabel("New ticket").fill(title);
  await page.getByRole("button", { name: "Add", exact: true }).click();
  const card = cardIn(page, "backlog", title);
  await expect(card).toBeVisible();
  return card;
}

export function cardIn(page: Page, column: Column, title: string) {
  return page.locator(`#column-${column} .card`).filter({ has: page.getByRole("heading", { name: title, exact: true }) });
}

export async function startDrag(page: Page, title: string, from: Column, to: Column) {
  await cardIn(page, from, title).locator(".card-id").hover();
  await page.mouse.down();
  const box = await page.locator(`#column-${to} .cards`).boundingBox();
  if (!box) {
    throw new Error(`the ${to} column is not shown`);
  }
  await page.mouse.move(box.x + box.width / 2, box.y + Math.min(box.height / 2, 40), { steps: 12 });
  await expect(cardIn(page, to, title)).toBeVisible();
}

export async function drag(page: Page, title: string, from: Column, to: Column) {
  await startDrag(page, title, from, to);
  await page.mouse.up();
}
