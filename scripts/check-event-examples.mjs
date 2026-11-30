import assert from "node:assert/strict";
import { exampleSerialization } from "./typespec/example-serialization.mjs";
import { realpathSync } from "node:fs";
import { createRequire } from "node:module";
import { fileURLToPath, pathToFileURL } from "node:url";

// Load the compiler that owns the supplied tsp executable (including an npm exec install).
const require = createRequire(realpathSync(process.argv[2]));
const { compile, formatDiagnostic, getExamples, getProperty, NodeHost, serializeValueAsJson } =
  await import(pathToFileURL(require.resolve("@typespec/compiler")));

const entry = fileURLToPath(new URL("../harness/typespec/main.tsp", import.meta.url));
const program = await compile(NodeHost, entry, { noEmit: true, warningAsError: true });
if (program.diagnostics.length) {
  for (const diagnostic of program.diagnostics) console.error(formatDiagnostic(diagnostic));
  process.exit(1);
}

const sdk = program.getGlobalNamespaceType().namespaces.get("AgentSDK");
const model = sdk.namespaces.get("Examples").models.get("EventExamples");
const examples = getExamples(program, model);
assert.equal(examples.length, 1, "Expected one SDK event example catalog");
const catalog = serializeValueAsJson(program, examples[0].value, model, undefined, exampleSerialization);

for (const field of ["events", "contentBlocks"]) {
  const union = model.properties.get(field).type.indexer.value;
  const expected = new Set();
  for (const branch of union.variants.values()) {
    expected.add(getProperty(branch.type, "type").type.value);
  }
  const observed = new Set(catalog[field].map((value) => value.type));
  assert.deepEqual(observed, expected, `Examples must cover all ${field} branches`);
  if (field === "events") {
    const names = Array.from(sdk.unions.get("EventType").variants.values(), (branch) => branch.type.value);
    assert.deepEqual(observed, new Set(names), "EventType and Event must cover the same wire discriminators");
    assert.equal(observed.size, catalog.events.length, "Duplicate event example");
  }
}
