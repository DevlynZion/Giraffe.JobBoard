import path from "node:path";
import { defineConfig, devices } from "@playwright/test";

const repoRoot = path.resolve(import.meta.dirname, "../../..");
const needsPasskeys = /passkey\.spec\.ts$/;

export default defineConfig({
  testDir: "tests",
  outputDir: path.join(repoRoot, "Build/JobBoard/e2e"),
  globalSetup: "./support/build.ts",
  fullyParallel: true,
  forbidOnly: true,
  retries: 0,
  timeout: 60_000,
  expect: { timeout: 15_000 },
  reporter: "list",
  use: {
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    { name: "chromium", use: devices["Desktop Chrome"] },
    { name: "firefox", use: devices["Desktop Firefox"], testIgnore: needsPasskeys },
    { name: "webkit", use: devices["Desktop Safari"], testIgnore: needsPasskeys },
  ],
});
