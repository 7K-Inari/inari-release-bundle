import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { createRequire } from "node:module";
import { pathToFileURL } from "node:url";

const [installRoot, ...configPaths] = process.argv.slice(2);
assert.ok(installRoot, "usage: fixture.mjs INSTALL_ROOT CONFIG...");
const require = createRequire(join(installRoot, "package.json"));
const Ajv = require("ajv");
const { Version } = await import(pathToFileURL(join(installRoot, "node_modules/release-please/build/src/version.js")));
const { PrereleaseVersioningStrategy } = await import(pathToFileURL(join(installRoot, "node_modules/release-please/build/src/versioning-strategies/prerelease.js")));

const rc = new PrereleaseVersioningStrategy({ prereleaseType: "rc.1", prerelease: true });
const fix = [{ type: "fix", breaking: false, notes: [] }];
assert.equal(rc.determineReleaseType(Version.parse("1.2.3"), fix).bump(Version.parse("1.2.3")).toString(), "1.2.4-rc.1");
assert.equal(rc.determineReleaseType(Version.parse("1.2.4-rc.1"), fix).bump(Version.parse("1.2.4-rc.1")).toString(), "1.2.4-rc.2");
assert.equal(rc.determineReleaseType(Version.parse("1.2.4-rc.2"), fix).bump(Version.parse("1.2.4-rc.2")).toString(), "1.2.4-rc.3");

const stable = new PrereleaseVersioningStrategy({ prereleaseType: "rc.1", prerelease: false });
assert.equal(stable.determineReleaseType(Version.parse("1.2.4-rc.3"), fix).bump(Version.parse("1.2.4-rc.3")).toString(), "1.2.4");
assert.equal(stable.determineReleaseType(Version.parse("1.2.3"), fix).bump(Version.parse("1.2.3")).toString(), "1.2.4");
console.log("release-please 17.6.0: rc.1 → rc.2 → rc.3 and stable-base promotion verified");

const { CommitSplit } = await import(pathToFileURL(join(installRoot, "node_modules/release-please/build/src/util/commit-split.js")));
const chartPaths = ["charts/inari-platform", "charts/inari-server", "charts/inari-console", "charts/inari-platform-graphs"];
const split = new CommitSplit({ includeEmpty: true, packagePaths: chartPaths });
const rootOnly = split.split([{ files: ["release-please-config.json", "rc-candidate.lock.json"] }]);
for (const path of chartPaths) {
  assert.equal((rootOnly[path] || []).length, 0, `${path}: root-only metadata unexpectedly became a chart release`);
}
const provenanceOnly = split.split([{
  files: chartPaths.map((path) => `${path}/Chart.yaml`),
  message: "fix(release): record deterministic package provenance",
}]);
for (const path of chartPaths) {
  assert.equal(provenanceOnly[path].length, 1, `${path}: package provenance must trigger a release candidate`);
}
const rc2 = Version.parse("1.2.4-rc.2");
assert.equal(
  rc.determineReleaseType(rc2, fix).bump(rc2).toString(),
  "1.2.4-rc.3",
  "provenance-only chart changes must advance the strict RC sequence",
);
console.log("release-please grouped packages ignore root-only commits and advance rc.2 to rc.3 for all-chart package provenance");

const schema = JSON.parse(readFileSync(join(installRoot, "node_modules/release-please/schemas/config.json"), "utf8"));
const ajv = new Ajv({ strict: false, allErrors: true });
const validate = ajv.compile(schema);
for (const path of configPaths) {
  const config = JSON.parse(readFileSync(path, "utf8"));
  assert.ok(validate(config), `${path}: ${JSON.stringify(validate.errors)}`);
  const packages = Object.values(config.packages);
  assert.ok(packages.length > 0, `${path}: no packages configured`);
  for (const pkg of packages) {
    assert.equal(pkg.versioning ?? config.versioning, "prerelease", `${path}: prerelease strategy missing`);
    assert.equal(typeof (pkg.prerelease ?? config.prerelease), "boolean", `${path}: release channel must be explicitly boolean`);
    assert.equal(pkg.prerelease, undefined, `${path}: package-level channel overrides are not allowed`);
    assert.equal(pkg["prerelease-type"], "rc.1", `${path}: every package needs prerelease-type rc.1`);
  }
  console.log(`schema valid with ${config.prerelease ? "RC" : "stable"} defaults: ${path}`);
}
