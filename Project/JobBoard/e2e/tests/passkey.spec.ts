import type { Page } from "@playwright/test";
import { askForBoard, createConfirmedBoard } from "../support/board.ts";
import { expect, test } from "../support/fixtures.ts";

async function addAuthenticator(page: Page) {
  const devtools = await page.context().newCDPSession(page);
  await devtools.send("WebAuthn.enable");
  await devtools.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });
}

test("the first administrator joins with a passkey and approves a new board with it", async ({ page, server }) => {
  await addAuthenticator(page);
  await page.goto(server.joinURL);
  await page.getByLabel("Bootstrap code").fill(server.bootstrapCode);
  await page.getByLabel("Account name").fill("alice");
  await page.getByRole("button", { name: "Create account and passkey" }).click();
  await expect(page.getByText("Signed in as alice")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Boards" })).toBeVisible();

  const confirmation = await askForBoard(page, "GJ");
  await page.goto(confirmation.url);
  await expect(page.getByText('Create board GJ "Board GJ" with default branch main')).toBeVisible();
  await page.getByRole("button", { name: "Approve with my passkey" }).click();
  await expect(page.getByText("You approved this action.")).toBeVisible();

  await createConfirmedBoard(page, "GJ", confirmation);
  await page.goto("/");
  await page.getByRole("link", { name: "GJ", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Board GJ" })).toBeVisible();
});
