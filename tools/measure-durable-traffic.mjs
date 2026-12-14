import { execFileSync, spawnSync } from "node:child_process";
import {
  cpSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const scratch = mkdtempSync(join(tmpdir(), "fleet-durable-traffic-"));
const replacements = {};

function instrument(path, hooks, declarations) {
  let source = readFileSync(path, "utf8");
  for (const [anchor, hook] of hooks) {
    if (source.split(anchor).length !== 2) {
      throw new Error(
        `The SQL traffic probe needs a new anchor in ${path}: ${anchor}`,
      );
    }
    source = source.replace(anchor, () => anchor + "\n\t" + hook);
  }
  const replacement = join(scratch, path.split("/").at(-1));
  writeFileSync(replacement, source + "\n" + declarations);
  replacements[path] = replacement;
}

function go(args) {
  return execFileSync("go", args, { encoding: "utf8" }).trim();
}

try {
  const root = go(["env", "GOROOT"]);
  instrument(
    join(root, "src", "database", "sql", "sql.go"),
    [
      [
        "query string, args []any) (res Result, err error) {",
        'fleetProbe("statement", query)',
      ],
      [
        "query string, args []any) (*Rows, error) {",
        'fleetProbe("statement", query)',
      ],
      ["opts *TxOptions) (tx *Tx, err error) {", 'fleetProbe("begin", "")'],
      ["err = tx.txi.Commit()", 'fleetProbe("commit", "")'],
      ["err = tx.txi.Rollback()", 'fleetProbe("rollback", "")'],
    ],
    `
var FleetSQLProbe func(kind, statement string)

func fleetProbe(kind, statement string) {
	if FleetSQLProbe != nil {
		FleetSQLProbe(kind, statement)
	}
}
`,
  );
  // Go only permits overlays outside GOMODCACHE. Use a temporary copy of
  // the exact pinned pgx module and an alternate server modfile.
  const pgx = go(["list", "-m", "-f", "{{.Dir}}", "github.com/jackc/pgx/v5"]);
  const copy = join(scratch, "pgx");
  cpSync(pgx, copy, { recursive: true });
  // The module cache makes directories read-only. The temporary copy must
  // be writable so the probe can clean it up on exit.
  execFileSync("chmod", ["-R", "u+w", copy]);
  const modfile = join(scratch, "traffic.mod");
  cpSync("go.mod", modfile);
  cpSync("go.sum", join(scratch, "traffic.sum"));
  go([
    "mod",
    "edit",
    "-modfile",
    modfile,
    "-replace",
    "github.com/jackc/pgx/v5=" + copy,
  ]);
  instrument(
    join(copy, "pgproto3", "frontend.go"),
    [
      [
        "n, err := f.w.Write(f.wbuf)",
        "if FleetFlushProbe != nil { FleetFlushProbe() }",
      ],
    ],
    "var FleetFlushProbe func()",
  );
  const overlay = join(scratch, "overlay.json");
  writeFileSync(overlay, JSON.stringify({ Replace: replacements }));
  const run = spawnSync(
    "go",
    [
      "test",
      "-modfile",
      modfile,
      "-overlay",
      overlay,
      "-tags",
      "durableworktrace",
      "-count=1",
      "-run",
      "^TestMeasureDurableFulfillment$",
      "-v",
      "-timeout",
      "5m",
      "./internal/bootstrap",
    ],
    {
      stdio: "inherit",
      env: { ...process.env, GOWORK: "off", OCM_RM_DURABLE_BENCH: "traffic" },
    },
  );
  if (run.error) throw run.error;
  process.exitCode = run.status ?? 1;
} finally {
  rmSync(scratch, { recursive: true, force: true });
}
