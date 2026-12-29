import { addTicket, openNewBoard } from "../support/board.ts";
import { expect, test } from "../support/fixtures.ts";

test("a comment on a ticket is shown and stays", async ({ signedIn }) => {
  const page = await signedIn("alice");
  await openNewBoard(page, "GJ");
  const card = await addTicket(page, "Paint the fence");
  await card.getByRole("link", { name: "Paint the fence" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Paint the fence" })).toBeVisible();

  await page.getByLabel("New comment").fill("Use **green** paint.");
  await page.getByRole("button", { name: "Add comment" }).click();
  const comments = page.getByRole("region", { name: "Comments" });
  await expect(comments.getByRole("listitem")).toContainText("alice");
  await expect(comments.getByRole("strong").filter({ hasText: "green" })).toBeVisible();
  await expect(page.getByLabel("New comment")).toHaveValue("");

  await page.reload();
  await expect(comments.getByRole("listitem")).toContainText("Use green paint.");
});
