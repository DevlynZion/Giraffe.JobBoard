import { expect, test } from "../support/fixtures.ts";

for (const { path, label, address } of [
  { path: "/join?bootstrap=1&code=SECRETCODE", label: "Bootstrap code", address: "/join?bootstrap=1" },
  { path: "/join?code=SECRETCODE", label: "Invitation code", address: "/join" },
  { path: "/recover?code=SECRETCODE", label: "Recovery code", address: "/recover" },
]) {
  test(`${path} fills the code and takes it out of the address, also after a reload`, async ({ page, server }) => {
    await page.goto(path);
    await expect(page).toHaveURL(server.url + address);
    await expect(page.getByLabel(label)).toHaveValue("SECRETCODE");

    await page.getByLabel(label).fill("");
    await page.reload();
    await expect(page.getByLabel(label)).toHaveValue("SECRETCODE");
    await expect(page).toHaveURL(server.url + address);
  });
}
