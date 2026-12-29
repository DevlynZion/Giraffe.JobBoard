import { type BrowserContext, type Page, test as base } from "@playwright/test";
import { Server } from "./server.ts";

type Fixtures = {
  server: Server;
  signedIn: (account: string) => Promise<Page>;
};

export const test = base.extend<Fixtures>({
  server: async ({}, use, testInfo) => {
    const server = await Server.start();
    try {
      await use(server);
    } finally {
      if (testInfo.status !== testInfo.expectedStatus) {
        await testInfo.attach("server.log", { body: server.log, contentType: "text/plain" });
      }
      await server.stop();
    }
  },
  baseURL: async ({ server }, use) => use(server.url),
  signedIn: async ({ browser, baseURL, server }, use) => {
    const contexts: BrowserContext[] = [];
    await use(async (account) => {
      const { cookie, value } = await server.seedSession(account);
      const context = await browser.newContext({ baseURL });
      contexts.push(context);
      await context.addCookies([{ name: cookie, value, url: server.url, httpOnly: true, sameSite: "Strict" }]);
      return context.newPage();
    });
    await Promise.all(contexts.map((context) => context.close()));
  },
});

export { expect } from "@playwright/test";
