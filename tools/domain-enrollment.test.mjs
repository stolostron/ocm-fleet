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

test("enrolled manifest methods retain ownership through shallow copies", async (t) => {
  const { root, server, config } = await temporaryEnrollment(t);
  const delivery = {
    path: "internal/domain/delivery.go",
    name: "(d *Delivery) Manifests",
  };
  const strategy = {
    path: "internal/domain/inline_manifest.go",
    name: "(s *InlineManifestStrategy) Generate",
  };
  const deliveryPath = join(server, delivery.path);
  const strategyPath = join(server, strategy.path);
  const deliverySource = await readFile(deliveryPath, "utf8");
  const strategySource = await readFile(strategyPath, "utf8");
  const accessor =
    "func (d *Delivery) Manifests() []Manifest { return d.manifests }";
  const generateCopy = "\tcopy(result, s.Manifests)";
  assert.ok(deliverySource.includes(accessor));
  assert.ok(strategySource.includes(generateCopy));

  const runtimeTest = join(
    server,
    "internal/domain/enrolled_manifest_copy_test.go",
  );
  for (const shared of [false, true]) {
    const copy = (destination, source) =>
      shared
        ? `\tcopy(${destination}, ${source})`
        : `\tfor index, manifest := range ${source} {
		manifest.Raw = append([]byte(nil), manifest.Raw...)
		${destination}[index] = manifest
	}`;
    await writeFile(
      deliveryPath,
      deliverySource.replace(
        accessor,
        `func (d *Delivery) Manifests() []Manifest {
	out := make([]Manifest, len(d.manifests))
${copy("out", "d.manifests")}
	return out
}`,
      ),
    );
    await writeFile(
      strategyPath,
      strategySource
        .replace(
          "type InlineManifestStrategy struct",
          "//\n//domain:constructors NewInlineManifestStrategy\ntype InlineManifestStrategy struct",
        )
        .replace(generateCopy, copy("result", "s.Manifests")) +
        `
func NewInlineManifestStrategy(manifests []Manifest) *InlineManifestStrategy {
	return &InlineManifestStrategy{Manifests: manifests}
}
`,
    );
    await writeFile(
      runtimeTest,
      `package domain

import (
	"context"
	"testing"
	"time"
)

func TestEnrolledManifestCopy(t *testing.T) {
	makeManifests := func() []Manifest {
		return []Manifest{{ManifestType: "test.manifest", Raw: []byte("\\\"abc\\\"")}}
	}
	t.Run("Delivery", func(t *testing.T) {
		delivery := NewDelivery("delivery", "fulfillment", "target", makeManifests(), 1, time.Unix(0, 0))
		delivery.Manifests()[0].Raw[1] = 'x'
		if got := delivery.manifests[0].Raw[1] == 'x'; got != ${shared} {
			t.Errorf("returned bytes share delivery storage = %t", got)
		}
	})
	t.Run("InlineManifestStrategy", func(t *testing.T) {
		strategy := NewInlineManifestStrategy(makeManifests())
		result, err := strategy.Generate(context.Background(), GenerateContext{})
		if err != nil {
			t.Fatal(err)
		}
		result[0].Raw[1] = 'x'
		if got := strategy.Manifests[0].Raw[1] == 'x'; got != ${shared} {
			t.Errorf("returned bytes share strategy storage = %t", got)
		}
	})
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
      shared ? "shallow-manifests" : "detached-manifests",
      packages,
    );
    for (const [method, type, value] of [
      [delivery, "Delivery", "out"],
      [strategy, "InlineManifestStrategy", "result"],
    ]) {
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
        method.name,
      );
    }
  }
});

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
  await assert.rejects(
    promisify(execFile)(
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
    ),
    { code: 1 },
  );
  const { Issues } = JSON.parse(await readFile(report, "utf8"));
  assert.ok(Issues.every(domainFinding), "expected a complete domain report");
  return Issues;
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
