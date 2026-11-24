// Generates src/api/schema.d.ts from the tower's own OpenAPI document.
//
// The spec is dumped straight from the Go binary (`mole-server tower openapi`)
// rather than fetched over HTTP, so codegen needs no running tower, no database and
// no credentials. That also means the types the UI compiles against are the ones
// the server actually serves: if a handler's shape changes, `npm run build` fails.
import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import openapiTS, { astToString } from "openapi-typescript";

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, "..", "..");
const specPath = join(here, "..", "openapi.json");
const outPath = join(here, "..", "src", "api", "schema.d.ts");

console.log("dumping OpenAPI document from the tower binary...");
// GOWORK=off keeps this on this module alone, whatever workspace it is checked out in.
const spec = execFileSync("go", ["run", "./cmd/mole-server", "tower", "openapi"], {
  cwd: repoRoot,
  env: { ...process.env, GOWORK: "off" },
  maxBuffer: 32 * 1024 * 1024,
  encoding: "utf8",
});

writeFileSync(specPath, spec);
console.log(`wrote ${specPath}`);

const ast = await openapiTS(new URL(`file://${specPath}`));
mkdirSync(dirname(outPath), { recursive: true });
writeFileSync(
  outPath,
  `// Code generated from the tower's OpenAPI document. DO NOT EDIT.\n` +
    `// Regenerate with: npm run gen:api\n\n` +
    astToString(ast),
);
console.log(`wrote ${outPath}`);
