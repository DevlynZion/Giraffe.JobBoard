import { type ChildProcess, execFile, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";
import { promisify } from "node:util";

export const ROOT_VARIABLE = "JOBBOARD_E2E_ROOT";
const START_LIMIT_MS = 20_000;
const STOP_LIMIT_MS = 15_000;
const POLL_MS = 100;

export type SessionCookie = { cookie: string; value: string };

export function programIn(root: string) {
  return path.join(root, process.platform === "win32" ? "jobboard.exe" : "jobboard");
}

function environment(home: string): NodeJS.ProcessEnv {
  const inherited = Object.entries(process.env).filter(([name]) => !name.toUpperCase().startsWith("JOBBOARD_"));
  return { ...Object.fromEntries(inherited), JOBBOARD_HOME: home };
}

function dataIn(folder: string) {
  return path.join(folder, "data");
}

async function askToStop(folder: string) {
  await writeFile(path.join(dataIn(folder), "instance.stop"), "");
}

async function readProcess(folder: string): Promise<{ pid: number; port: number } | undefined> {
  try {
    return JSON.parse(await readFile(path.join(dataIn(folder), "instance.pid"), "utf8"));
  } catch {
    return undefined;
  }
}

async function answers(port: number) {
  try {
    const response = await fetch(`http://localhost:${port}/healthz`, { signal: AbortSignal.timeout(1_000) });
    return response.ok;
  } catch {
    return false;
  }
}

export async function stopAbandoned(folder: string) {
  const abandoned = await readProcess(folder);
  if (!abandoned || !(await answers(abandoned.port))) {
    return;
  }
  await askToStop(folder);
  const deadline = Date.now() + STOP_LIMIT_MS;
  while (await readProcess(folder)) {
    if (Date.now() > deadline) {
      if (await answers(abandoned.port)) {
        process.kill(abandoned.pid, "SIGKILL");
      }
      return;
    }
    await delay(POLL_MS);
  }
}

export class Server {
  readonly url: string;
  readonly joinURL: string;
  readonly bootstrapCode: string;
  readonly #folder: string;
  readonly #program: string;
  readonly #process: ChildProcess;
  readonly #log: string[];

  private constructor(folder: string, program: string, process: ChildProcess, log: string[], joinURL: string, bootstrapCode: string) {
    this.#folder = folder;
    this.#program = program;
    this.#process = process;
    this.#log = log;
    this.url = new URL(joinURL).origin;
    this.joinURL = joinURL;
    this.bootstrapCode = bootstrapCode;
  }

  static async start(): Promise<Server> {
    const root = process.env[ROOT_VARIABLE];
    if (!root) {
      throw new Error(`${ROOT_VARIABLE} is not set: the global setup did not run`);
    }
    const folder = await mkdtemp(path.join(root, "server-"));
    const program = programIn(root);
    const child = spawn(program, ["server", "run", "--data-dir", dataIn(folder), "--port", "0"], {
      env: environment(folder),
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: true,
    });
    const log: string[] = [];
    child.stderr.setEncoding("utf8").on("data", (text: string) => log.push(text));
    try {
      const { joinURL, bootstrapCode } = await announced(child);
      return new Server(folder, program, child, log, joinURL, bootstrapCode);
    } catch (error) {
      await end(child);
      throw new Error(`the server did not start\n${log.join("")}`, { cause: error });
    }
  }

  get log() {
    return this.#log.join("");
  }

  async seedSession(account: string): Promise<SessionCookie> {
    const args = ["server", "seed-session", account, "--data-dir", dataIn(this.#folder), "--json"];
    const { stdout } = await promisify(execFile)(this.#program, args, { env: environment(this.#folder), windowsHide: true });
    return JSON.parse(stdout).data;
  }

  async stop() {
    const running = this.#process.exitCode === null && this.#process.signalCode === null;
    if (running) {
      const ended = once(this.#process, "exit", { signal: AbortSignal.timeout(STOP_LIMIT_MS) }).then(
        () => true,
        () => false,
      );
      await askToStop(this.#folder);
      if (!(await ended)) {
        await end(this.#process);
      }
    }
    await rm(this.#folder, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
    if (!running) {
      throw new Error(`the server ended during the test\n${this.log}`);
    }
  }
}

async function announced(child: ChildProcess) {
  const lines = createInterface({ input: child.stdout!, signal: AbortSignal.timeout(START_LIMIT_MS) });
  let bootstrapCode = "";
  let joinURL = "";
  for await (const line of lines) {
    bootstrapCode ||= /^Bootstrap code .*: (\S+)$/.exec(line)?.[1] ?? "";
    joinURL ||= /^First administrator: open (\S+)$/.exec(line)?.[1] ?? "";
    if (bootstrapCode && joinURL) {
      return { joinURL, bootstrapCode };
    }
  }
  throw new Error("its output ended without the bootstrap code and the join link");
}

async function end(child: ChildProcess) {
  if (child.pid === undefined || child.exitCode !== null || child.signalCode !== null) {
    return;
  }
  const ended = once(child, "exit");
  child.kill("SIGKILL");
  await ended;
}
