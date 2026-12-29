import { askForBoard } from "../support/board.ts";
import { expect, test } from "../support/fixtures.ts";

test("the confirmation page shows the action, and rejecting it stops the action", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await page.goto("/");
  const { url } = await askForBoard(page, "GJ");

  await page.goto(url);
  await expect(page.getByRole("heading", { name: "Confirm an action" })).toBeVisible();
  await expect(page.getByText('Create board GJ "Board GJ" with default branch main')).toBeVisible();
  await expect(page.getByRole("button", { name: "Approve with my passkey" })).toBeVisible();
  await page.getByRole("button", { name: "Reject" }).click();
  await expect(page.getByText("You rejected this action, so it does not happen.")).toBeVisible();

  await page.goto("/");
  await expect(page.getByText("You are not a member of any board yet.")).toBeVisible();
});
