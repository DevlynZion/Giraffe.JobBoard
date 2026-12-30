import { addTicket, cardIn, drag, openNewBoard, startDrag } from "../support/board.ts";
import { expect, test } from "../support/fixtures.ts";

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
  await expect(other.getByRole("button", { name: "Add", exact: true })).toBeEnabled();

  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { name: "Sign in" })).toBeVisible();
  await other.clock.runFor(61_000);
  await expect(other.getByText("Connection lost")).toBeVisible();
  await other.clock.runFor(5_000);

  await expect(other.getByText("You are signed out.")).toContainText("Sign in again");
  await expect(other.getByRole("button", { name: "Add", exact: true })).toBeDisabled();
  await other.clock.runFor(120_000);
  expect(streams).toBe(2);
  expect(signIns).toBe(1);
});
