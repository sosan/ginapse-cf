// ─────────────────────────────────────────────
// Parity runner — the phase-0 contract harness.
//
//   tsx tests/parity/run-parity.ts export
//     Boots the TS fixture server (real MCP stdio), runs the case list,
//     normalizes outputs and writes tests/parity/fixtures/expected.json.
//     Runs the pipeline TWICE and refuses to write if the export is not
//     deterministic (comfortable guard against accidental Date.now-like
//     leaks).
//
//   tsx tests/parity/run-parity.ts check --target ts
//     Re-runs the case list against a live TS fixture server and diffs
//     against expected.json → PASS/FAIL (exit 0/1).
//
//   tsx tests/parity/run-parity.ts check --target go --bin <path>
//     Same contract against the Go binary. Before Fase 1 ships MCP, the
//     binary cannot answer initialize → every case is PENDING (exit 2).
//
// Normalization rules (see README): uuids → ordered tokens, epoch-ms
// values → "@T", floats → rounded to 1e-9, object keys → sorted.
// ─────────────────────────────────────────────

import { spawnSync } from "child_process";
import * as fs from "fs";
import * as path from "path";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";
import { CASES } from "./cases";
import { SEED_META } from "./seed";

const ROOT = path.resolve(import.meta.dirname, "../..");
const EXPECTED_PATH = path.join(ROOT, "tests/parity/fixtures/expected.json");
const DEBUG_DIR = path.join(ROOT, "tests/parity/.debug");
const TSX = path.join(ROOT, "node_modules/.bin/tsx");
const QUIET_DEFAULT_MS = 30;

interface ExpectedFile {
  meta: Record<string, unknown>;
  cases: Array<{
    name: string; tool: string; args: Record<string, unknown>;
    expected: { isError?: boolean; content: unknown };
  }>;
}

// ── Normalization ───────────────────────────
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const UUID_EMBEDDED_RE = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/gi;
const EPOCH_MIN = 1_500_000_000_000;
const EPOCH_MAX = 3_000_000_000_000;
const LATENCY_KEY_RE = /duration|elapsed|took|latency/i;

function normalize(value: unknown, ids: Map<string, string>, key = ""): unknown {
  if (typeof value === "string") {
    if (UUID_RE.test(value)) {
      const seen = ids.get(value);
      if (seen) return seen;
      const token = `@id${String(ids.size + 1).padStart(2, "0")}`;
      ids.set(value, token);
      return token;
    }
    // v0.7: ginapse://obs/<uuid> URIs embed the uuid inside a larger string
    if (UUID_EMBEDDED_RE.test(value)) {
      UUID_EMBEDDED_RE.lastIndex = 0;
      return value.replace(UUID_EMBEDDED_RE, (m) => {
        const seen = ids.get(m);
        if (seen) return seen;
        const token = `@id${String(ids.size + 1).padStart(2, "0")}`;
        ids.set(m, token);
        return token;
      });
    }
    return value;
  }
  if (typeof value === "number") {
    if (LATENCY_KEY_RE.test(key)) return "@ms";
    if (Number.isInteger(value) && value >= EPOCH_MIN && value <= EPOCH_MAX) return "@T";
    if (!Number.isInteger(value)) return Math.round(value * 1e9) / 1e9;
    return value;
  }
  if (Array.isArray(value)) return value.map(v => normalize(v, ids));
  if (value !== null && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const objKey of Object.keys(value as Record<string, unknown>).sort()) {
      out[objKey] = normalize((value as Record<string, unknown>)[objKey], ids, objKey);
    }
    return out;
  }
  return value;
}

interface RawResult {
  isError?: boolean;
  text: string | null;
}

async function runPipeline(
  args: string[], env: Record<string, string> = {},
): Promise<{ client: Client; transport: StdioClientTransport; results: RawResult[] }> {
  const transport = new StdioClientTransport({ command: args[0]!, args: args.slice(1), env });
  const client = new Client({ name: "ginapse-parity", version: "0.0.1" }, { capabilities: {} });
  await client.connect(transport);

  const tools = await client.listTools();
  const toolNames = new Set(tools.tools.map(t => t.name));

  const results: RawResult[] = [];
  for (const c of CASES) {
    if (!toolNames.has(c.tool)) {
      results.push({ isError: true, text: `Error: tool not registered: ${c.tool}` });
      continue;
    }
    const res = await client.callTool({ name: c.tool, arguments: c.args ?? {} });
    const first = Array.isArray(res.content) ? res.content[0] : undefined;
    const text = first && "text" in first && typeof first.text === "string" ? first.text : null;
    results.push({ isError: res.isError === true, text });
    await new Promise(r => setTimeout(r, (c.quietMs ?? QUIET_DEFAULT_MS)));
  }

  await client.close();
  return { client, transport, results };
}

// ── Subcommands ─────────────────────────────

async function exportCommand(): Promise<void> {
  const runs: string[] = [];
  for (let attempt = 0; attempt < 2; attempt++) {
    const { results } = await runPipeline([TSX, "tests/parity/fixture-server.ts"]);
    const cases = CASES.map((c, i) => {
      const ids = new Map<string, string>();
      const r = results[i]!;
      let content: unknown = r.text;
      if (!r.isError && r.text !== null) {
        try { content = normalize(JSON.parse(r.text), ids); }
        catch { content = r.text; }
      } else {
        content = r.text;
      }
      return { name: c.name, tool: c.tool, args: c.args,
        expected: { isError: r.isError, content } };
    });
    runs.push(JSON.stringify({ version: 2, seed: SEED_META, cases }, null, 2));
  }

  if (runs[0] !== runs[1]) {
    console.error("✗ export is NOT deterministic across two runs — refusing to write expected.json");
    fs.mkdirSync(DEBUG_DIR, { recursive: true });
    fs.writeFileSync(path.join(DEBUG_DIR, "export-run-1.json"), runs[0]!);
    fs.writeFileSync(path.join(DEBUG_DIR, "export-run-2.json"), runs[1]!);
    process.exit(1);
  }

  fs.mkdirSync(path.dirname(EXPECTED_PATH), { recursive: true });
  fs.writeFileSync(EXPECTED_PATH, runs[0]!);
  console.log(`✓ export stable across 2 runs → ${path.relative(process.cwd(), EXPECTED_PATH)}`);
}

async function checkCommand(target: "ts" | "go", bin?: string): Promise<number> {
  const raw = fs.readFileSync(EXPECTED_PATH, "utf8");
  const file = JSON.parse(raw) as ExpectedFile;
  const expectedByName = new Map(file.cases.map(c => [c.name, c.expected]));

  // Go target: probe first — before Fase 1, the binary cannot answer initialize
  if (target === "go") {
    if (!bin || !fs.existsSync(bin)) {
      console.log(`✗ go binary not found at ${bin ?? "(unset)"} — build with (cd go && make bin/ginapse)`);
      return 2;
    }
    // spawnSync(input) closes stdin immediately; the Go stdio server can exit
    // before flushing its response. Keep stdin open briefly via a shell.
    const initMsg = JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize",
      params: { protocolVersion: "2024-11-05", capabilities: {}, clientInfo: { name: "probe", version: "0" } } });
    const probe = spawnSync("/bin/sh", ["-c", `(echo '${initMsg}'; sleep 1) | "$0" mcp`, bin!], {
      timeout: 5000, encoding: "utf8", env: { ...process.env, GINAPSE_FIXTURE: "1" },
    });
    if (!probe.stdout || !probe.stdout.includes("serverInfo")) {
      console.log("◌ go target: binary does not answer MCP initialize yet.");
      console.log(`◌ all ${CASES.length} cases are PENDING (exit 2).`);
      return 2;
    }
  }

  const args = target === "ts"
    ? [TSX, "tests/parity/fixture-server.ts"]
    : [bin!, "mcp"];

  const { results } = await runPipeline(args, {
    ...(target === "go" ? { GINAPSE_FIXTURE: "1" } : {}),
  });

  let pass = 0, fail = 0, pending = 0;
  const failing: Array<{ name: string; diff: string }> = [];

  CASES.forEach((c, i) => {
    const r = results[i];
    if (!r || r.text === null && !r.isError) {
      pending++; return;
    }
    const ids = new Map<string, string>();
    let actual: unknown = r.text;
    if (!r.isError && r.text !== null) {
      try { actual = normalize(JSON.parse(r.text), ids); }
      catch { actual = r.text; }
    }
    const exp = expectedByName.get(c.name);
    if (!exp) { fail++; failing.push({ name: c.name, diff: "no expected entry" }); return; }

    const a = canonical(actual);
    const b = canonical(exp.content);
    if (a === b) { pass++; }
    else {
      fail++;
      failing.push({ name: c.name, diff: firstDiff(a, b) });
    }
  });

  console.log(`[${target}] ${pass} passed / ${fail} failed / ${pending} pending of ${CASES.length}`);
  for (const f of failing) {
    console.log(`  FAIL ${f.name}`);
    console.log(indent(f.diff, "    "));
  }
  if (fail > 0) {
    fs.mkdirSync(DEBUG_DIR, { recursive: true });
    fs.writeFileSync(path.join(DEBUG_DIR, `last-actual-${target}.json`),
      JSON.stringify(results, null, 2));
    console.log(`  (raw results dumped to ${path.relative(process.cwd(), DEBUG_DIR)})`);
  }
  return fail > 0 ? 1 : 0;
}

// ── Diff helpers ────────────────────────────

function canonical(value: unknown): string {
  return JSON.stringify(value, null, 2);
}

function firstDiff(a: string, b: string): string {
  const la = a.split("\n");
  const lb = b.split("\n");
  for (let i = 0; i < Math.max(la.length, lb.length); i++) {
    if (la[i] !== lb[i]) {
      const from = Math.max(0, i - 2);
      const to = Math.min(Math.max(la.length, lb.length), i + 5);
      const ctx: string[] = [];
      for (let j = from; j < to; j++) {
        if (la[j] === lb[j]) ctx.push(`  ${la[j] ?? ""}`);
        else {
          if (j < la.length) ctx.push(`- ${la[j] ?? "(eof)"}`);
          if (j < lb.length) ctx.push(`+ ${lb[j] ?? "(eof)"}`);
        }
      }
      return `line ${i + 1}:\n` + ctx.join("\n");
    }
  }
  return "identical lines but different lengths";
}

function indent(s: string, pad: string): string {
  return s.split("\n").map(l => pad + l).join("\n");
}

// ── CLI ─────────────────────────────────────

async function main(): Promise<void> {
  const [, , cmd, ...rest] = process.argv;
  switch (cmd) {
    case "export":
      await exportCommand();
      break;
    case "check": {
      let target: "ts" | "go" | undefined;
      let bin: string | undefined;
      for (let i = 0; i < rest.length; i++) {
        if (rest[i] === "--target") target = rest[i + 1] as "ts" | "go";
        if (rest[i] === "--bin") bin = rest[i + 1];
      }
      if (target !== "ts" && target !== "go") {
        console.error("usage: check --target ts|go [--bin <path>]");
        process.exit(2);
      }
      const code = await checkCommand(target, bin);
      process.exit(code);
      break;
    }
    default:
      console.error("usage: tsx tests/parity/run-parity.ts export|check --target ts|go");
      process.exit(2);
  }
}

main().catch(err => { console.error(err); process.exit(1); });
