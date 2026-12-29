import { execFile } from "node:child_process";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { promisify } from "node:util";
import { ROOT_VARIABLE, programIn, stopAbandoned } from "./server.ts";

const moduleDir = path.resolve(import.meta.dirname, "../..");

async function removeRoot(root: string) {
  const entries = await readdir(root, { withFileTypes: true });
  await Promise.all(entries.filter((entry) => entry.isDirectory()).map((entry) => stopAbandoned(path.join(root, entry.name))));
  await rm(root, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
}

export default async function buildServer() {
  const root = await mkdtemp(path.join(tmpdir(), "jobboard-e2e-"));
  try {
    await promisify(execFile)("go", ["build", "-tags", "e2e", "-o", programIn(root), "./cmd/jobboard"], {
      cwd: moduleDir,
      env: { ...process.env, CGO_ENABLED: "0" },
    });
  } catch (error) {
    await removeRoot(root);
    throw error;
  }
  process.env[ROOT_VARIABLE] = root;
  return () => removeRoot(root);
}
