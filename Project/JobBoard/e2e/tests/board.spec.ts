import type { Page } from "@playwright/test";
import {
  addTicket,
  cardIn,
  drag,
  holdBackCards,
  movePressedCard,
  openNewBoard,
  openNewTicketForm,
  pressCard,
  renameTicket,
  startDrag,
} from "../support/board.ts";
import { expect, test } from "../support/fixtures.ts";

async function holdBackRename(page: Page) {
  await openNewBoard(page, "GJ");
  await addTicket(page, "Paint the fence");
  const update = await holdBackCards(page, "GJ", "Paint the gate");
  await renameTicket(page, "GJ-1", "Paint the gate");
  await update.held;
  return update;
}

async function pressWhileRenamed(page: Page) {
  const update = await holdBackRename(page);
  await pressCard(page, "Paint the fence", "backlog");
  await update.letThrough();
}

async function expectUpdatesToWait(page: Page) {
  expect(await cardIn(page, "backlog", "Paint the fence").count()).toBe(1);
}

async function expectUpdatesToAppear(page: Page) {
  await expect(cardIn(page, "backlog", "Paint the gate")).toBeVisible();
  await renameTicket(page, "GJ-1", "Paint the shed");
  await expect(cardIn(page, "backlog", "Paint the shed")).toBeVisible();
}

test("a dragged ticket goes to Ready, and to In Progress with a claim", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await openNewBoard(page, "GJ");
  await addTicket(page, "Paint the fence");

  await drag(page, "Paint the fence", "backlog", "ready");
  await expect(page.getByText("GJ-1 is in Ready, 1 of 1 shown.")).toBeVisible();
  await page.reload();
  const ready = cardIn(page, "ready", "Paint the fence");
  await expect(ready).toBeVisible();
  await expect(ready).not.toContainText("Held by");

  await drag(page, "Paint the fence", "ready", "in_progress");
  await expect(cardIn(page, "in_progress", "Paint the fence")).toContainText("Held by alice (human)");
  await page.reload();
  await expect(cardIn(page, "in_progress", "Paint the fence")).toContainText("Held by alice (human)");
});

test("a ticket that someone else claims during the drag is refused with their name", async ({ signedIn }) => {
  const alice = await signedIn("alice");
  const bob = await signedIn("bob");
  await openNewBoard(alice, "GJ");
  await addTicket(alice, "Paint the fence");
  await drag(alice, "Paint the fence", "backlog", "ready");
  await expect(alice.getByText("GJ-1 is in Ready, 1 of 1 shown.")).toBeVisible();

  await startDrag(alice, "Paint the fence", "ready", "in_progress");
  await bob.goto("/tickets/GJ-1");
  await bob.getByRole("button", { name: "Claim", exact: true }).click();
  await expect(bob.getByText("Claimed by bob")).toBeVisible();
  await alice.mouse.up();

  await expect(alice.getByRole("alert")).toContainText("Claimed by bob");
  await expect(cardIn(alice, "in_progress", "Paint the fence")).toContainText("Held by bob (human)");
});

test("a live update between the press and the first movement does not stop the drag", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await pressWhileRenamed(page);

  await movePressedCard(page, "Paint the fence", "ready");
  await page.mouse.up();
  await expect(page.getByText("GJ-1 is in Ready, 1 of 1 shown.")).toBeVisible();
  await expect(cardIn(page, "ready", "Paint the gate")).toBeVisible();
  await expect(cardIn(page, "backlog", "Paint the gate")).toHaveCount(0);
});

test("a live update waits while a card is pressed and appears after the release", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await pressWhileRenamed(page);
  await expectUpdatesToWait(page);

  await page.mouse.up();
  await expectUpdatesToAppear(page);
});

const lostPresses: [string, (page: Page) => Promise<unknown>][] = [
  ["is cancelled", (page) => page.locator(".card").dispatchEvent("pointercancel", { bubbles: true, isPrimary: true })],
  ["ends without a release", (page) => page.locator(".card").dispatchEvent("pointermove", { bubbles: true, isPrimary: true, buttons: 0 })],
  ["loses the window", (page) => page.evaluate(() => window.dispatchEvent(new Event("blur")))],
];

for (const [what, lose] of lostPresses) {
  test(`a press that ${what} does not hold back live updates`, async ({ signedIn }) => {
    const page = await signedIn("alice");
    await pressWhileRenamed(page);
    await expectUpdatesToWait(page);

    await lose(page);
    await expectUpdatesToAppear(page);
  });
}

test.describe("with touch", () => {
  test.skip(({ browserName }) => browserName !== "chromium", "only Chromium can hold, move and cancel a touch from a test");

  async function touchCard(page: Page) {
    const box = await cardIn(page, "backlog", "Paint the fence").locator(".card-id").boundingBox();
    const devtools = await page.context().newCDPSession(page);
    const touch = (type: "touchStart" | "touchMove" | "touchEnd" | "touchCancel", ...touchPoints: { x: number; y: number }[]) =>
      devtools.send("Input.dispatchTouchEvent", { type, touchPoints });
    await touch("touchStart", { x: box!.x + 3, y: box!.y + 3 });
    return touch;
  }

  async function touchWhileRenamedBeforeTheDelayEnds(page: Page) {
    await page.clock.install();
    const update = await holdBackRename(page);
    await page.clock.pauseAt(Date.now() + 1_000);
    const touch = await touchCard(page);
    await update.letThrough();
    await expectUpdatesToWait(page);
    await expect(page.locator(".sortable-chosen")).toHaveCount(0);
    return touch;
  }

  test("a live update during the touch delay does not stop the drag", async ({ signedIn }) => {
    const page = await signedIn("alice");
    const touch = await touchWhileRenamedBeforeTheDelayEnds(page);
    await page.clock.resume();
    await expect(page.locator(".card.sortable-chosen")).toBeVisible();

    const from = (await cardIn(page, "backlog", "Paint the fence").boundingBox())!;
    const to = (await page.locator("#column-ready .cards").boundingBox())!;
    const target = { x: to.x + to.width / 2, y: to.y + Math.min(to.height / 2, 40) };
    for (let step = 1; step <= 12; step += 1) {
      await touch("touchMove", { x: from.x + ((target.x - from.x) * step) / 12, y: from.y + ((target.y - from.y) * step) / 12 });
    }
    await expect(cardIn(page, "ready", "Paint the fence")).toBeVisible();
    await touch("touchEnd");
    await expect(page.getByText("GJ-1 is in Ready, 1 of 1 shown.")).toBeVisible();
    await expect(cardIn(page, "ready", "Paint the gate")).toBeVisible();
  });

  test("a short tap lets live updates through again", async ({ signedIn }) => {
    const page = await signedIn("alice");
    const touch = await touchWhileRenamedBeforeTheDelayEnds(page);
    await touch("touchEnd");
    await page.clock.resume();
    await expectUpdatesToAppear(page);
  });

  test("a touch that the browser cancels does not hold back live updates", async ({ signedIn }) => {
    const page = await signedIn("alice");
    const update = await holdBackRename(page);
    const touch = await touchCard(page);
    await expect(page.locator(".card.sortable-chosen")).toBeVisible();
    await update.letThrough();
    await expectUpdatesToWait(page);

    await touch("touchCancel");
    await expectUpdatesToAppear(page);
  });
});

test("pressing the move button or a busy card does not hold back live updates", async ({ signedIn }) => {
  const page = await signedIn("alice");
  const update = await holdBackRename(page);
  await page.getByRole("button", { name: "Move GJ-1" }).hover();
  await page.mouse.down();
  await update.letThrough();
  await expectUpdatesToAppear(page);
  await page.mouse.up();
  await page.keyboard.press("Escape");

  await page.locator(".card").evaluate((card) => card.setAttribute("aria-busy", "true"));
  await pressCard(page, "Paint the shed", "backlog");
  await renameTicket(page, "GJ-1", "Paint the door");
  await expect(cardIn(page, "backlog", "Paint the door")).toBeVisible();
});

test("a board shows what happens in another browser without a reload", async ({ signedIn }) => {
  const alice = await signedIn("alice");
  const bob = await signedIn("bob");
  await openNewBoard(alice, "GJ");
  await bob.goto("/boards/GJ");
  await expect(bob.locator("#column-backlog")).toContainText("No tickets");

  await addTicket(alice, "Paint the fence");
  await expect(cardIn(bob, "backlog", "Paint the fence")).toBeVisible();

  await drag(alice, "Paint the fence", "backlog", "in_progress");
  await expect(cardIn(bob, "in_progress", "Paint the fence")).toContainText("Held by alice (human)");
  await expect(cardIn(bob, "backlog", "Paint the fence")).toHaveCount(0);
});

test("the new ticket form and the counts keep up while tickets are added and moved with the keyboard", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await openNewBoard(page, "GJ");
  const count = (column: string) => page.locator(`#column-${column} .column-count`);
  const title = page.getByLabel("New ticket");
  await expect(title).toBeHidden();
  await expect(count("backlog")).toHaveText("0No tickets");
  await expect(count("done")).toHaveCount(0);

  await page.getByText("Add item").focus();
  await page.keyboard.press("Enter");
  await title.fill("Paint the fence");
  await page.keyboard.press("Enter");
  await expect(cardIn(page, "backlog", "Paint the fence")).toBeVisible();
  await expect(title).toBeFocused();
  await expect(title).toHaveValue("");
  await page.keyboard.type("Mow the lawn");
  await page.getByRole("button", { name: "Add", exact: true }).focus();
  await page.keyboard.press("Enter");
  await expect(cardIn(page, "backlog", "Mow the lawn")).toBeVisible();
  await expect(title).toBeFocused();
  await expect(count("backlog")).toHaveText("22 tickets");

  await page.getByRole("button", { name: "Move GJ-1" }).focus();
  await page.keyboard.press("Enter");
  await page.getByRole("dialog").getByRole("button", { name: "Ready" }).focus();
  await page.keyboard.press("Enter");
  await expect(cardIn(page, "ready", "Paint the fence")).toBeVisible();
  await expect(count("backlog")).toHaveText("11 ticket");
  await expect(count("ready")).toHaveText("11 ticket");
  await expect(page.getByRole("button", { name: "Move GJ-1" })).toBeFocused();
});

test("pressing the move button and moving the mouse does not drag the card", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await openNewBoard(page, "GJ");
  await addTicket(page, "Paint the fence");
  await page.getByRole("button", { name: "Move GJ-1" }).locator("svg").hover();
  await page.mouse.down();
  await page.locator("#column-ready .cards").hover();
  await expect(cardIn(page, "backlog", "Paint the fence")).toBeVisible();
  await page.mouse.up();
  await expect(cardIn(page, "ready", "Paint the fence")).toHaveCount(0);
});

test("the form for a new ticket stays open when its text looks like a credential", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await openNewBoard(page, "GJ");
  await openNewTicketForm(page);
  const title = page.getByLabel("New ticket");
  await title.fill(`Use ghp_${"a1B2".repeat(9)}`);
  await page.getByRole("button", { name: "Add", exact: true }).click();
  await expect(page.getByText("Not saved: the title looks like it contains a credential")).toBeVisible();
  await expect(title).toBeFocused();
});

test("a board open in another tab asks to sign in again after a sign-out", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await openNewBoard(page, "GJ");
  const other = await page.context().newPage();
  await other.clock.install();
  let streams = 0;
  let signIns = 0;
  await other.route("**/api/v1/boards/GJ/events", (route) => {
    streams += 1;
    return route.continue();
  });
  await other.route("**/signin?next=%2Fboards%2FGJ", (route) => {
    signIns += 1;
    return route.fulfill({ status: 204 });
  });
  await other.goto("/boards/GJ");
  await expect.poll(() => streams).toBe(1);
  await openNewTicketForm(other);
  await expect(other.getByRole("button", { name: "Add", exact: true })).toBeEnabled();

  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
  await other.clock.runFor(61_000);
  await other.clock.runFor(5_000);

  await expect(other.getByText("You are signed out.")).toContainText("Sign in again");
  await expect(other.getByRole("button", { name: "Add", exact: true })).toBeDisabled();
  await other.clock.runFor(120_000);
  expect(streams).toBe(2);
  expect(signIns).toBe(1);
});

for (const { layout, address, lastColumn } of [
  { layout: "flat", address: "/boards/GJ", lastColumn: ".column:last-child" },
  { layout: "grouped by epic", address: "/boards/GJ?group=epic", lastColumn: ".lane-headings h2:last-child" },
]) {
  test(`only the board scrolls sideways in a narrow window, ${layout}`, async ({ signedIn }) => {
    const page = await signedIn("alice");
    await openNewBoard(page, "GJ");
    await addTicket(page, "Paint the fence");
    await page.setViewportSize({ width: 375, height: 800 });
    await page.goto(address);
    const board = page.locator("#board");
    const extraWidth = (element: Element) => element.scrollWidth - element.clientWidth;
    const expectOnlyTheBoardToScroll = async () => {
      expect(await page.locator("html").evaluate(extraWidth)).toBeLessThanOrEqual(0);
      expect(await board.evaluate(extraWidth)).toBeGreaterThan(0);
      await board.evaluate((element) => element.scrollTo({ left: element.scrollWidth, behavior: "instant" }));
      await expect(board.locator(lastColumn)).toBeInViewport();
      expect(await page.evaluate(() => window.scrollX)).toBe(0);
    };

    await expect(board.getByRole("button", { name: "Show Done" })).toBeVisible();
    await expectOnlyTheBoardToScroll();
    await board.getByRole("button", { name: "Show Done" }).click();
    await expect(board.getByRole("button", { name: "Hide Done" })).toBeVisible();
    await expectOnlyTheBoardToScroll();
  });
}
