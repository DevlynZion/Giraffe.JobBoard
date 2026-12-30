import type { Page } from "@playwright/test";
import { addTicket, cardIn, columnAt, createEpic, drag, openNewBoard } from "../support/board.ts";
import { expect, test } from "../support/fixtures.ts";

const NO_EPIC = "none";
const GROUPED_BOARD = "/boards/GJ?group=epic";

async function openGroupedBoard(page: Page) {
  await openNewBoard(page, "GJ");
  const garden = await createEpic(page, "GJ", "Garden");
  const house = await createEpic(page, "GJ", "House");
  await page.goto(GROUPED_BOARD);
  await expect(page.locator("details.lane h3")).toHaveText([`${garden} Garden`, `${house} House`, "No epic"]);
  return { garden, house };
}

function countAt(page: Page, lane: string, column: "backlog" | "ready") {
  return columnAt(page, { lane, column }).locator(".column-count");
}

function moveButton(page: Page, id: string) {
  return page.getByRole("button", { name: `Move ${id}`, exact: true });
}

async function openMoveMenu(page: Page, id: string) {
  await moveButton(page, id).focus();
  await page.keyboard.press("Enter");
  const menu = page.getByRole("dialog", { name: `Move ${id}`, exact: true });
  await expect(menu).toBeVisible();
  return menu;
}

async function moveToColumn(page: Page, id: string, heading: string) {
  const menu = await openMoveMenu(page, id);
  await menu.getByRole("button", { name: heading, exact: true }).focus();
  await page.keyboard.press("Enter");
}

async function moveToEpic(page: Page, id: string, epic: string) {
  const menu = await openMoveMenu(page, id);
  await menu.getByLabel("Epic").selectOption(epic);
  await menu.getByRole("button", { name: "Move to this epic" }).focus();
  await page.keyboard.press("Enter");
}

test("a ticket added above the lanes appears in Backlog under No epic", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await openGroupedBoard(page);

  await addTicket(page, "Paint the fence", { lane: NO_EPIC, column: "backlog" });
  await expect(page.locator(".card")).toHaveCount(1);
  await expect(countAt(page, NO_EPIC, "backlog")).toHaveText("11 ticket");
  const title = page.getByLabel("New ticket");
  await expect(title).toBeFocused();
  await expect(title).toHaveValue("");
});

test("the move menu moves a ticket to an epic and to another column with the keyboard", async ({ signedIn }) => {
  const page = await signedIn("alice");
  const { garden, house } = await openGroupedBoard(page);
  await addTicket(page, "Paint the fence", { lane: NO_EPIC, column: "backlog" });
  await addTicket(page, "Mow the lawn", { lane: NO_EPIC, column: "backlog" });
  await expect(countAt(page, NO_EPIC, "backlog")).toHaveText("22 tickets");

  await moveToEpic(page, "GJ-1", house);
  await expect(page.getByText(`GJ-1 is in Backlog under ${house} House, 1 of 1 shown.`)).toBeVisible();
  await expect(cardIn(page, { lane: house, column: "backlog" }, "Paint the fence")).toBeVisible();
  await expect(countAt(page, NO_EPIC, "backlog")).toHaveText("11 ticket");
  await expect(countAt(page, house, "backlog")).toHaveText("11 ticket");
  await expect(countAt(page, garden, "backlog")).toHaveText("0No tickets");
  await expect(moveButton(page, "GJ-1")).toBeFocused();

  await moveToColumn(page, "GJ-1", "Ready");
  await expect(page.getByText(`GJ-1 is in Ready under ${house} House, 1 of 1 shown.`)).toBeVisible();
  await expect(cardIn(page, { lane: house, column: "ready" }, "Paint the fence")).toBeVisible();
  await expect(countAt(page, house, "backlog")).toHaveText("0No tickets");
  await expect(countAt(page, house, "ready")).toHaveText("11 ticket");
  await expect(countAt(page, NO_EPIC, "ready")).toHaveText("0No tickets");
  await expect(countAt(page, NO_EPIC, "backlog")).toHaveText("11 ticket");
  await expect(moveButton(page, "GJ-1")).toBeFocused();
});

test("a dragged ticket changes its column within a lane and its epic between lanes", async ({ signedIn }) => {
  const page = await signedIn("alice");
  const { garden } = await openGroupedBoard(page);
  const backlog = { lane: NO_EPIC, column: "backlog" } as const;
  const ready = { lane: NO_EPIC, column: "ready" } as const;
  const gardenReady = { lane: garden, column: "ready" } as const;
  await addTicket(page, "Paint the fence", backlog);

  await drag(page, "Paint the fence", backlog, ready);
  await expect(page.getByText("GJ-1 is in Ready under No epic, 1 of 1 shown.")).toBeVisible();
  await page.reload();
  await expect(cardIn(page, ready, "Paint the fence")).toBeVisible();
  await expect(page.locator(".card")).toHaveCount(1);

  await drag(page, "Paint the fence", ready, gardenReady);
  await expect(page.getByText(`GJ-1 is in Ready under ${garden} Garden, 1 of 1 shown.`)).toBeVisible();
  await page.reload();
  await expect(cardIn(page, gardenReady, "Paint the fence")).toBeVisible();
  await expect(page.locator(".card")).toHaveCount(1);
});

test("Show Done shows and hides the Done tickets in their lanes", async ({ signedIn }) => {
  const page = await signedIn("alice");
  const { garden } = await openGroupedBoard(page);
  await addTicket(page, "Paint the fence", { lane: NO_EPIC, column: "backlog" });
  await addTicket(page, "Mow the lawn", { lane: NO_EPIC, column: "backlog" });
  await moveToEpic(page, "GJ-1", garden);
  await expect(cardIn(page, { lane: garden, column: "backlog" }, "Paint the fence")).toBeVisible();
  for (const id of ["GJ-1", "GJ-2"]) {
    await moveToColumn(page, id, "Done");
    await expect(page.getByText(`${id} was moved. It is not among the tickets shown.`)).toBeVisible();
  }
  await expect(page.locator(".card")).toHaveCount(0);

  await page.getByRole("button", { name: "Show Done" }).click();
  await expect(cardIn(page, { lane: garden, column: "done" }, "Paint the fence")).toBeVisible();
  await expect(cardIn(page, { lane: NO_EPIC, column: "done" }, "Mow the lawn")).toBeVisible();
  await expect(page.locator(".card")).toHaveCount(2);

  await page.getByRole("button", { name: "Hide Done" }).click();
  await expect(page.getByRole("button", { name: "Show Done" })).toBeVisible();
  await expect(page.locator(".card")).toHaveCount(0);
});

test("a move between lanes appears in another browser without a reload", async ({ signedIn }) => {
  const alice = await signedIn("alice");
  const bob = await signedIn("bob");
  const { house } = await openGroupedBoard(alice);
  await addTicket(alice, "Paint the fence", { lane: NO_EPIC, column: "backlog" });
  await bob.goto(GROUPED_BOARD);
  await expect(cardIn(bob, { lane: NO_EPIC, column: "backlog" }, "Paint the fence")).toBeVisible();

  await drag(alice, "Paint the fence", { lane: NO_EPIC, column: "backlog" }, { lane: house, column: "ready" });
  await expect(cardIn(bob, { lane: house, column: "ready" }, "Paint the fence")).toBeVisible();
  await expect(bob.locator(".card")).toHaveCount(1);
});
