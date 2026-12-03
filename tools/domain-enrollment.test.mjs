import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import {
  cp,
  mkdir,
  mkdtemp,
  readdir,
  readFile,
  rm,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { domainFinding } from "./domain-audit.mjs";

const repo = fileURLToPath(new URL("../", import.meta.url));
const domainPackage = "github.com/stolostron/ocm-fleet/server/internal/domain";
const types = [
  "APIVersion",
  "Alias",
  "AliasSet",
  "AuthMethod",
  "CollectionID",
  "CollectionName",
  "Condition",
  "ConditionStatus",
  "ConditionType",
  "Delivery",
  "Deployment",
  "DeploymentUID",
  "ExtensionResource",
  "ExtensionResourceUID",
  "FullResourceName",
  "InventoryItem",
  "ManifestType",
  "Observation",
  "ObservationID",
  "PlatformResource",
  "RelationshipType",
  "ResourceID",
  "ResourceName",
  "ResourceType",
  "ServiceName",
  "SignerEnrollment",
  "TargetID",
  "TargetInfo",
];

test("enrolled server values retain their contracts in a typed client", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "fleet-domain-enrollment-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const server = join(root, "server");
  await cp(join(repo, "server"), server, {
    recursive: true,
    filter: (path) => basename(path) !== "bin",
  });
  const config = join(root, ".golangci.yaml");
  await cp(join(repo, ".golangci.yaml"), config);
  await enrollTypes(join(server, "internal/domain"));

  const client = join(server, "enrollment");
  await mkdir(client);
  const fixture = join(
    repo,
    "tools/golangci-lint/testdata/enrollment/flows.go",
  );
  let source = await readFile(fixture, "utf8");
  for (const type of types) {
    const zero =
      type === "AliasSet"
        ? ""
        : ` // want domainzero.invalid-zero known ${type}`;
    source += `
func zero${type}() domain.${type} {
	var v domain.${type}
	return v${zero}
}

func forward${type}(v domain.${type}) domain.${type} { return v }
`;
  }
  await writeFile(join(client, "flows.go"), source);
  const expected = source.split("\n").flatMap((line, i) => {
    const want = line.match(/\/\/ want (.+)$/);
    return want ? [`${i + 1} ${want[1]}`] : [];
  });

  const report = join(root, "issues.json");
  await assert.rejects(
    promisify(execFile)(
      join(repo, "bin/tools/golangci-lint"),
      [
        "run",
        "--config",
        config,
        "--enable-only=domainconstruct,domainzero,domainserialization",
        `--output.json.path=${report}`,
        "./enrollment",
      ],
      { cwd: server, env: { ...process.env, GOWORK: "off" } },
    ),
    { code: 1 },
  );
  const { Issues } = JSON.parse(await readFile(report, "utf8"));
  const actual = Issues.map((issue) => {
    const finding = domainFinding(issue);
    assert.ok(finding, issue.Text);
    assert.equal(basename(issue.Pos.Filename), "flows.go");
    assert.ok(finding.Type.startsWith(domainPackage + "."), finding.Type);
    return `${issue.Pos.Line} ${finding.Rule} ${finding.Certainty} ${finding.Type.slice(domainPackage.length + 1)}`;
  });
  assert.deepEqual(actual.sort(), expected.sort());
});

// Exercise the current server sources as incremental enrollment proceeds.
// Keep real policies when present. Supply a trial policy only for a missing one.
async function enrollTypes(directory) {
  const pending = new Set(types);
  const constructors = {
    AuthMethod: "NewOIDCAuthMethod",
    ConditionStatus: "ParseConditionStatus",
  };
  for (const name of await readdir(directory)) {
    if (!name.endsWith(".go") || name.endsWith("_test.go")) continue;
    const path = join(directory, name);
    const source = await readFile(path, "utf8");
    const enrolled = source.replace(
      /^((?:\/\/[^\n]*\n)*)type (\w+) /gm,
      (declaration, doc, type) => {
        if (
          !pending.delete(type) ||
          /^\/\/[ \t]*domain:constructors\b/m.test(doc)
        )
          return declaration;
        const directives = [
          `//domain:constructors ${constructors[type] ?? "New" + type}`,
        ];
        if (type === "Alias") directives.push("//domain:serialization json");
        if (type === "AliasSet") directives.push("//domain:zero-valid");
        if (type === "DeploymentUID")
          directives.push("//domain:serialization sql");
        return `${doc}//\n${directives.join("\n")}\ntype ${type} `;
      },
    );
    if (enrolled !== source) await writeFile(path, enrolled);
  }
  assert.deepEqual([...pending], [], "missing domain declarations");
}
