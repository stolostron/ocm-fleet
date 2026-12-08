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
  const { root, server, config } = await temporaryEnrollment(t);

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

  const Issues = await lintEnrollment(root, server, config, "client", [
    "./enrollment",
  ]);
  const actual = Issues.map((issue) => {
    const finding = domainFinding(issue);
    assert.ok(finding, issue.Text);
    assert.equal(basename(issue.Pos.Filename), "flows.go");
    assert.ok(finding.Type.startsWith(domainPackage + "."), finding.Type);
    return `${issue.Pos.Line} ${finding.Rule} ${finding.Certainty} ${finding.Type.slice(domainPackage.length + 1)}`;
  });
  assert.deepEqual(actual.sort(), expected.sort());
});

test("enrolled server functions detect shared labels and an unchecked alias result", async (t) => {
  const { root, server, config } = await temporaryEnrollment(t);

  const placement = {
    path: "internal/domain/target.go",
    name: "ToPlacementTarget",
    edits: [
      [
        "\tlabels := make(map[string]string, len(t.labels))\n\tmaps.Copy(labels, t.labels)\n",
        "",
      ],
      ["Labels: labels", "Labels: t.labels"],
    ],
    finding: {
      Rule: "domainconstruct.mutable-exposure",
      Certainty: "known",
      Operation: "return",
      Type: domainPackage + ".TargetInfo",
      Value: "t.labels",
      Path: "",
    },
  };
  const resolver = {
    path: "internal/application/inventory_report_service.go",
    name: "resolveByAliases",
    edits: [
      [
        '\tif !found {\n\t\treturn "", fmt.Errorf("%w: no alias resolved to an existing platform resource", domain.ErrNotFound)\n\t}\n',
        "",
      ],
    ],
    finding: {
      Rule: "domainzero.invalid-zero",
      Certainty: "possible",
      Operation: "return",
      Type: domainPackage + ".ResourceName",
      Value: "target",
      Path: "",
    },
  };

  const packages = ["./internal/domain", "./internal/application"];
  const clean = await lintEnrollment(root, server, config, "clean", packages);
  for (const mutation of [placement, resolver]) {
    assert.deepEqual(await functionFindings(server, mutation, clean), []);
    const path = join(server, mutation.path);
    const source = await readFile(path, "utf8");
    const { start, end } = functionSource(source, mutation.name);
    let body = source.slice(start, end);
    for (const [original, replacement] of mutation.edits) {
      assert.ok(body.includes(original), `missing edit for ${mutation.name}`);
      body = body.replace(original, replacement);
    }
    await writeFile(path, source.slice(0, start) + body + source.slice(end));
  }
  const mutated = await lintEnrollment(
    root,
    server,
    config,
    "mutated",
    packages,
  );
  for (const mutation of [placement, resolver]) {
    assert.deepEqual(await functionFindings(server, mutation, mutated), [
      mutation.finding,
    ]);
  }
});

test("enrolled manifest methods preserve only shared Raw ownership", async (t) => {
  const { root, server, config } = await temporaryEnrollment(t);
  const deliveryPath = "internal/domain/delivery.go";
  const strategyPath = "internal/domain/inline_manifest.go";
  const methods = [
    { name: "Manifests", fill: "copy", shared: true },
    { name: "ManifestsDeepCopy", fill: "copy", shared: false },
    { name: "ManifestsLoop", fill: "loop", shared: true },
    { name: "ManifestsDeepLoop", fill: "loop", shared: false },
    { name: "ManifestsClone", fill: "clone", shared: true },
    { name: "ManifestsDeepClone", fill: "clone", shared: false },
  ];
  const strategies = [
    { name: "Generate", shared: true },
    { name: "GenerateDeepCopy", shared: false },
  ];

  const accessor =
    "func (d *Delivery) Manifests() []Manifest { return d.manifests }";
  let deliverySource = await readFile(join(server, deliveryPath), "utf8");
  if (!deliverySource.includes('\t"slices"')) {
    deliverySource = deliverySource.replace(
      "import (\n",
      'import (\n\t"slices"\n',
    );
  }
  assert.ok(deliverySource.includes(accessor));
  await writeFile(
    join(server, deliveryPath),
    deliverySource.replace(
      accessor,
      methods
        .map(
          ({ name, fill, shared }) => `func (d *Delivery) ${name}() []Manifest {
	out := ${fill === "clone" ? "slices.Clone(d.manifests)" : "make([]Manifest, len(d.manifests))"}
${manifestFill("out", "d.manifests", fill, shared)}
	return out
}`,
        )
        .join("\n\n"),
    ),
  );

  const strategySource = await readFile(join(server, strategyPath), "utf8");
  const generate = functionSource(
    strategySource,
    "(s *InlineManifestStrategy) Generate",
  );
  const generateBody = strategySource.slice(generate.start, generate.end);
  const generateCopy = "\tcopy(result, s.Manifests)";
  assert.ok(generateBody.includes(generateCopy));
  await writeFile(
    join(server, strategyPath),
    strategySource.replace(
      "type InlineManifestStrategy struct",
      "//\n//domain:constructors NewInlineManifestStrategy\ntype InlineManifestStrategy struct",
    ) +
      generateBody
        .replace(") Generate(", ") GenerateDeepCopy(")
        .replace(
          generateCopy,
          manifestFill("result", "s.Manifests", "copy", false),
        ) +
      `
}

func NewInlineManifestStrategy(manifests []Manifest) *InlineManifestStrategy {
	return &InlineManifestStrategy{Manifests: manifests}
}
`,
  );

  await writeFile(
    join(server, "internal/domain/enrolled_manifest_copy_test.go"),
    `package domain

import (
	"context"
	"testing"
	"time"
)

func TestEnrolledManifestCopy(t *testing.T) {
	makeManifests := func() []Manifest {
		return []Manifest{
			{ManifestType: "test.manifest", Raw: []byte{'"', 'a', '"'}},
			{ManifestType: "test.manifest", Raw: []byte{'"', 'b', '"'}},
		}
	}
	check := func(t *testing.T, original, result []Manifest, shared bool) {
		t.Helper()
		if len(result) != len(original) {
			t.Fatalf("copied %d of %d manifests", len(result), len(original))
		}
		for i := range result {
			result[i].Raw[1] = 'x'
		}
		for i := range original {
			if got := original[i].Raw[1] == 'x'; got != shared {
				t.Errorf("manifest %d shares Raw = %t, want %t", i, got, shared)
			}
		}
	}
	for _, tc := range []struct {
		name string
		method func(*Delivery) []Manifest
		shared bool
	}{
${methods.map(({ name, shared }) => `		{"${name}", (*Delivery).${name}, ${shared}},`).join("\n")}
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDelivery("delivery", "fulfillment", "target", makeManifests(), 1, time.Unix(0, 0))
			check(t, d.manifests, tc.method(&d), tc.shared)
		})
	}
	for _, tc := range []struct {
		name string
		method func(*InlineManifestStrategy, context.Context, GenerateContext) ([]Manifest, error)
		shared bool
	}{
${strategies.map(({ name, shared }) => `		{"${name}", (*InlineManifestStrategy).${name}, ${shared}},`).join("\n")}
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewInlineManifestStrategy(makeManifests())
			result, err := tc.method(s, context.Background(), GenerateContext{})
			if err != nil {
				t.Fatal(err)
			}
			check(t, s.Manifests, result, tc.shared)
		})
	}
}
`,
  );

  const packages = ["./internal/domain"];
  await promisify(execFile)(
    "go",
    ["test", "-count=1", "-run=^TestEnrolledManifestCopy$", ...packages],
    { cwd: server, env: { ...process.env, GOWORK: "off" } },
  );
  const issues = await lintEnrollment(
    root,
    server,
    config,
    "manifest-copies",
    packages,
  );
  for (const [path, receiver, type, value, cases] of [
    [deliveryPath, "d *Delivery", "Delivery", "out", methods],
    [
      strategyPath,
      "s *InlineManifestStrategy",
      "InlineManifestStrategy",
      "result",
      strategies,
    ],
  ]) {
    for (const { name, shared } of cases) {
      const method = { path, name: `(${receiver}) ${name}` };
      await t.test(method.name, async () => {
        assert.deepEqual(
          await functionFindings(server, method, issues),
          shared
            ? [
                {
                  Rule: "domainconstruct.mutable-exposure",
                  Certainty: "possible",
                  Operation: "return",
                  Type: domainPackage + "." + type,
                  Value: value,
                  Path: "",
                },
              ]
            : [],
        );
      });
    }
  }
});

test("enrolled handoffs match caller-observable Go mutations", async (t) => {
  const { root, server, config } = await temporaryEnrollment(t);
  const fixtures = join(
    repo,
    "tools/golangci-lint/testdata/enrollment/handoffs",
  );
  const dir = join(server, "internal/domain");
  for (const file of ["handoffs.go", "handoffs_test.go"]) {
    await cp(join(fixtures, file), join(dir, file));
  }
  await promisify(execFile)(
    "go",
    ["test", "-count=1", "-run=^TestEnrolledHandoffs$", "./internal/domain"],
    { cwd: server, env: { ...process.env, GOWORK: "off" } },
  );
  const issues = await lintEnrollment(root, server, config, "handoffs", [
    "./internal/domain",
  ]);
  const source = await readFile(join(dir, "handoffs.go"), "utf8");
  const expected = source.split("\n").flatMap((line, i) => {
    const want = line.match(/\/\/ want (.+)$/);
    return want ? [`${i + 1} ${want[1]}`] : [];
  });
  const actual = issues
    .filter(({ Pos }) => Pos.Filename.endsWith("/internal/domain/handoffs.go"))
    .map((issue) => {
      const { Rule, Certainty, Operation, Type } = domainFinding(issue);
      assert.equal(Type, domainPackage + ".Delivery");
      return `${issue.Pos.Line} ${Rule} ${Certainty} ${Operation}`;
    });
  assert.deepEqual(actual.sort(), expected.sort());
});

test("enrolled snapshots can copy timestamps by value", async (t) => {
  const { root, server, config } = await temporaryEnrollment(t);
  const issues = await lintEnrollment(root, server, config, "snapshots", [
    "./internal/domain",
  ]);
  for (const [path, name, value] of [
    ["internal/domain/snapshot.go", "(ir InventoryResource) Snapshot", "conds"],
    [
      "internal/domain/resource_identity.go",
      "(r *PlatformResource) Snapshot",
      "relSnaps",
    ],
  ]) {
    const findings = await functionFindings(server, { path, name }, issues);
    assert.deepEqual(
      findings.filter((finding) => finding.Value === value),
      [],
      name,
    );
  }
});

test("an enrolled client can have no lint findings", async (t) => {
  const { root, server, config } = await temporaryEnrollment(t);
  const client = join(server, "enrollment");
  await mkdir(client);
  await writeFile(
    join(client, "flows.go"),
    `package enrollment

import "${domainPackage}"

func forward(v domain.ResourceName) domain.ResourceName { return v }
`,
  );
  assert.deepEqual(
    await lintEnrollment(root, server, config, "clean-client", [
      "./enrollment",
    ]),
    [],
  );
});

function manifestFill(destination, source, fill, shared) {
  if (fill === "loop") {
    const clone = shared
      ? ""
      : "\t\tmanifest.Raw = append([]byte(nil), manifest.Raw...)\n";
    return `	for index, manifest := range ${source} {
${clone}		${destination}[index] = manifest
	}`;
  }
  if (fill === "clone") {
    if (shared) return "";
    return `	for index := range ${destination} {
		${destination}[index].Raw = slices.Clone(${destination}[index].Raw)
	}`;
  }
  const copy = `	copy(${destination}, ${source})`;
  if (shared) return copy;
  return `${copy}
	for index := range ${destination} {
		${destination}[index].Raw = append([]byte(nil), ${destination}[index].Raw...)
	}`;
}

async function temporaryEnrollment(t) {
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
  return { root, server, config };
}

async function lintEnrollment(root, server, config, phase, packages) {
  const report = join(root, phase + ".json");
  let exitCode = 0;
  try {
    await promisify(execFile)(
      join(repo, "bin/tools/golangci-lint"),
      [
        "run",
        "--config",
        config,
        "--enable-only=domainconstruct,domainzero,domainserialization",
        "--tests=false",
        `--output.json.path=${report}`,
        ...packages,
      ],
      {
        cwd: server,
        env: { ...process.env, GOWORK: "off" },
        maxBuffer: 8 << 20,
      },
    );
  } catch (error) {
    if (error.code !== 1) throw error;
    exitCode = error.code;
  }
  const { Issues } = JSON.parse(await readFile(report, "utf8"));
  assert.ok(Issues === null || Array.isArray(Issues), "missing findings list");
  const issues = Issues ?? [];
  assert.equal(
    exitCode,
    Number(issues.length > 0),
    "lint status and report disagree",
  );
  assert.ok(issues.every(domainFinding), "expected a complete domain report");
  return issues;
}

function functionSource(source, name) {
  const start = source.indexOf(`\nfunc ${name}(`);
  assert.ok(start >= 0, `missing ${name}`);
  const end = source.indexOf("\n}", start);
  assert.ok(end > start, `missing end of ${name}`);
  return { start, end };
}

async function functionFindings(server, mutation, issues) {
  const source = await readFile(join(server, mutation.path), "utf8");
  const { start, end } = functionSource(source, mutation.name);
  const first = source.slice(0, start).split("\n").length + 1;
  const last = source.slice(0, end).split("\n").length;
  return issues
    .filter(
      ({ Pos }) =>
        Pos.Filename.endsWith("/" + mutation.path) &&
        Pos.Line >= first &&
        Pos.Line <= last,
    )
    .map((issue) => {
      const { Rule, Certainty, Operation, Type, Value, Path } =
        domainFinding(issue);
      return { Rule, Certainty, Operation, Type, Value, Path };
    });
}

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
