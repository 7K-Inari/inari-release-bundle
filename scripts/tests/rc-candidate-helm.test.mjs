import assert from "node:assert/strict";
import { execFile as execFileCallback } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFile, mkdir, mkdtemp, readFile, readdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, dirname, join, posix } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { gunzipSync, gzipSync } from "node:zlib";
import { before, describe, it } from "node:test";

import * as candidateTools from "../rc-candidate.mjs";

const execFile = promisify(execFileCallback);
const HELM_VERSION = /^v4\.3\.1(?:\+|$)/;
const RC_CANDIDATE_CLI = fileURLToPath(new URL("../rc-candidate.sh", import.meta.url));
const REPOSITORY_ROOT = fileURLToPath(new URL("../..", import.meta.url));
const RC2_PLATFORM = {
  ref: "c69f8c6fd974d6e9a0519ea8912e2c6a2c77df1e",
  path: "charts/inari-platform",
  packageDigest: "sha256:d019446cffe4434231e7398e011bab441ed9b97c2c3e08b4c6f47ef577898235",
};
const CHART_PATHS = [
  "charts/inari-server",
  "charts/inari-console",
  "charts/inari-platform",
  "charts/inari-platform-graphs",
];
const SHA = {
  server: "a".repeat(40),
  agent: "b".repeat(40),
  console: "c".repeat(40),
  contract: "7".repeat(40),
};
const digest = (char) => `sha256:${char.repeat(64)}`;
const CONTROL_DIGESTS = {
  "inari-console": {
    packageDigest: "sha256:1ae26e2eef69c9c9d329f1478867901bd3c16a0caed0f3c9602d1b4657d4924d",
    contentDigest: "sha256:8a59e68617bf7bd1b780169ccb4b27767254bc332d6f4428279ddb519b032cbe",
  },
  "inari-platform": {
    packageDigest: "sha256:27a8032a90fea7f748810066dee377fb8c8eae78ce59e38d63b18c41562c7c4a",
    contentDigest: "sha256:b986cba8cf8b587e97ba8cfd8108ba44fa0e9d944d24fc01351f10996b761b79",
  },
  "inari-platform-graphs": {
    packageDigest: "sha256:51e65a653eeed96507c73f0a61c1ffa80cc72b99ded89f656929b474dbad5a94",
    contentDigest: "sha256:5480b4266378c6a6cffb2500d232d30926fa8bba061f0df65ecf8ccae69c4a1a",
  },
};
const evidenceDirectory = process.env.RC_DIGEST_EVIDENCE_DIR;
const sourceBase = process.env.RC_DIGEST_SOURCE_BASE || "unspecified";
let helmVersion;

async function run(command, args, options = {}) {
  const { stdout } = await execFile(command, args, { maxBuffer: 16 * 1024 * 1024, ...options });
  return stdout.trim();
}

async function commit(directory, message) {
  await execFile("git", ["-C", directory, "commit", "--quiet", "-m", message], {
    env: {
      ...process.env,
      GIT_AUTHOR_DATE: "2000-01-01T00:00:00Z",
      GIT_COMMITTER_DATE: "2000-01-01T00:00:00Z",
    },
  });
  return run("git", ["-C", directory, "rev-parse", "HEAD"]);
}

async function makeSingleChartRepository() {
  const directory = await mkdtemp(join(tmpdir(), "inari-rc-helm-seam-"));
  const chartDirectory = join(directory, "charts/inari-console");
  await mkdir(join(chartDirectory, "templates"), { recursive: true });
  await writeFile(join(chartDirectory, "Chart.yaml"), [
    "apiVersion: v2",
    "name: inari-console",
    "version: 1.0.0-rc.1",
    "appVersion: 2.8.0",
    "",
  ].join("\n"));
  await writeFile(join(chartDirectory, "values.yaml"), "bundle:\n  tag: 2.8.0\n");
  await writeFile(join(chartDirectory, "templates/configmap.yaml"), [
    "apiVersion: v1",
    "kind: ConfigMap",
    "metadata:",
    "  name: seam-fixture",
    "",
  ].join("\n"));
  await run("git", ["init", "--quiet", directory]);
  await run("git", ["-C", directory, "config", "user.name", "RC digest test"]);
  await run("git", ["-C", directory, "config", "user.email", "rc-digest@example.invalid"]);
  await run("git", ["-C", directory, "add", "charts/inari-console"]);
  return { directory, ref: await commit(directory, "test: chart fixture") };
}

function makeLock() {
  return {
    schemaVersion: 2,
    server: {
      version: "4.2.0",
      sourceTag: "v4.2.0",
      sourceSha: SHA.server,
      imageDigest: digest("1"),
      kubeproxyDigest: digest("2"),
      openApiDigest: digest("3"),
    },
    agent: {
      version: "0.7.0",
      sourceTag: "v0.7.0",
      sourceSha: SHA.agent,
      imageDigest: digest("4"),
      chartVersion: "0.7.0",
      chartDigest: digest("5"),
    },
    console: {
      version: "2.8.0",
      sourceTag: "v2.8.0",
      sourceSha: SHA.console,
      bundleDigest: digest("6"),
      serverContractVersion: "4.1.0",
      serverContractSourceTag: "v4.1.0",
      serverContractSourceSha: SHA.contract,
      serverContractOpenApiDigest: digest("8"),
    },
  };
}

function lockHash(lock) {
  return `sha256:${createHash("sha256").update(candidateTools.canonicalJson(lock)).digest("hex")}`;
}

function chartYaml({ name, version, appVersion, hash, dependencies = [], provenance = false }) {
  const dependencyLines = dependencies.length === 0 ? [] : [
    "dependencies:",
    ...dependencies.flatMap(({ dependencyName, dependencyVersion, directory }) => [
      `  - name: ${dependencyName}`,
      `    version: ${dependencyVersion}`,
      `    repository: file://./testdata/${directory}`,
    ]),
  ];
  return [
    "apiVersion: v2",
    `name: ${name}`,
    `version: ${version}`,
    `appVersion: ${appVersion}`,
    ...dependencyLines,
    "annotations:",
    '  inari.io/release-channel: "rc"',
    `  inari.io/candidate-lock-hash: "${hash}"`,
    ...(provenance ? ['  inari.io/package-provenance: "exact-source-deterministic-v1"'] : []),
    "",
  ].join("\n");
}

async function writeDependency(root, directory, name = directory) {
  const chartDirectory = join(root, "charts/inari-server/testdata", directory);
  await mkdir(join(chartDirectory, "templates"), { recursive: true });
  await writeFile(join(chartDirectory, "Chart.yaml"), [
    "apiVersion: v2",
    `name: ${name}`,
    "version: 1.0.0",
    "appVersion: 1.0.0",
    "",
  ].join("\n"));
  await writeFile(join(chartDirectory, "values.yaml"), `dependencyValue: ${name}\n`);
  await writeFile(join(chartDirectory, "templates/configmap.yaml"), [
    "apiVersion: v1",
    "kind: ConfigMap",
    "metadata:",
    `  name: ${name}-fixture`,
    "data:",
    `  value: ${name}`,
    "",
  ].join("\n"));
}

async function makeBundleFixture(label = "matrix", { provenance = false } = {}) {
  const directory = await mkdtemp(join(tmpdir(), `inari-rc-helm-${label}-`));
  const source = join(directory, "source");
  await mkdir(source);
  const lock = makeLock();
  const hash = lockHash(lock);
  await writeFile(join(source, "rc-candidate.lock.json"), `${candidateTools.canonicalJson(lock)}\n`);

  const dependencies = ["alpha", "beta", "gamma", "delta"].map((name) => ({
    dependencyName: name,
    dependencyVersion: "1.0.0",
    directory: name,
  }));
  const serverDirectory = join(source, "charts/inari-server");
  await mkdir(join(serverDirectory, "templates"), { recursive: true });
  await writeFile(join(serverDirectory, "Chart.yaml"), chartYaml({
    name: "inari-server",
    version: "1.0.0-rc.10",
    appVersion: lock.server.version,
    hash,
    dependencies,
    provenance,
  }));
  await writeFile(join(serverDirectory, "values.yaml"), "serverValue: baseline\n");
  await writeFile(join(serverDirectory, "templates/configmap.yaml"), [
    "apiVersion: v1",
    "kind: ConfigMap",
    "metadata:",
    "  name: parent-fixture",
    "data:",
    "  value: baseline",
    "",
  ].join("\n"));
  for (const name of ["alpha", "beta", "gamma", "delta"]) await writeDependency(source, name);
  await writeDependency(source, "alpha-alias", "alpha");

  const charts = {
    "inari-console": { version: "0.5.0-rc.10", appVersion: lock.console.version },
    "inari-platform": { version: "0.2.0-rc.1", appVersion: "1.0.0" },
    "inari-platform-graphs": { version: "0.1.0-rc.1", appVersion: "1.0.0" },
  };
  for (const [name, chart] of Object.entries(charts)) {
    const chartDirectory = join(source, "charts", name);
    await mkdir(chartDirectory, { recursive: true });
    await writeFile(join(chartDirectory, "Chart.yaml"), chartYaml({ name, hash, ...chart, provenance }));
  }
  await writeFile(join(source, "charts/inari-console/values.yaml"), "bundle:\n  tag: 2.8.0\n");
  await mkdir(join(source, "charts/inari-console/templates"), { recursive: true });
  await writeFile(join(source, "charts/inari-console/templates/configmap.yaml"), [
    "apiVersion: v1",
    "kind: ConfigMap",
    "metadata:",
    "  name: console-control",
    "",
  ].join("\n"));
  await writeFile(join(source, "charts/inari-platform/values.yaml"), 'agent:\n  recommended: "0.7.0"\n');

  await run("git", ["init", "--quiet", source]);
  await run("git", ["-C", source, "config", "user.name", "RC digest test"]);
  await run("git", ["-C", source, "config", "user.email", "rc-digest@example.invalid"]);
  await run("git", ["-C", source, "add", "rc-candidate.lock.json", "charts"]);
  const ref = await commit(source, "test: dependency-bearing candidate fixture");
  const clones = [];
  for (const name of ["clone-a", "clone-b"]) {
    const clone = join(directory, name);
    await run("git", ["clone", "--quiet", source, clone]);
    assert.equal(await run("git", ["-C", clone, "rev-parse", "HEAD"]), ref);
    assert.equal(await run("git", ["-C", clone, "status", "--porcelain"]), "");
    clones.push({ name, directory: clone });
  }
  return { directory, source, ref, lock, hash, clones };
}

function fakeStableIo(lock) {
  const sourceByTag = new Map([
    [lock.server.sourceTag, SHA.server],
    [lock.agent.sourceTag, SHA.agent],
    [lock.console.sourceTag, SHA.console],
    [lock.console.serverContractSourceTag, SHA.contract],
  ]);
  const digestByRef = new Map([
    [`ghcr.io/7k-inari/inari-server:${lock.server.version}`, lock.server.imageDigest],
    [`ghcr.io/7k-inari/inari-kubeproxy:${lock.server.version}`, lock.server.kubeproxyDigest],
    [`ghcr.io/7k-inari/inari-server-openapi:${lock.server.version}`, lock.server.openApiDigest],
    [`ghcr.io/7k-inari/inari-agent:v${lock.agent.version}`, lock.agent.imageDigest],
    [`ghcr.io/7k-inari/charts/inari-agent:${lock.agent.chartVersion}`, lock.agent.chartDigest],
    [`ghcr.io/7k-inari/inari-ui-bundle:${lock.console.version}`, lock.console.bundleDigest],
    [`ghcr.io/7k-inari/inari-server-openapi:${lock.console.serverContractVersion}`, lock.console.serverContractOpenApiDigest],
  ]);
  return {
    async resolveStableRelease(_repository, tag) {
      const sourceSha = sourceByTag.get(tag);
      if (!sourceSha) throw new Error(`unexpected fake stable release ${tag}`);
      return { draft: false, prerelease: false, sourceSha, releaseUrl: `https://example.test/releases/${tag}` };
    },
    async resolveDigest(ref) {
      const value = digestByRef.get(ref);
      if (!value) throw new Error(`unexpected fake artifact ${ref}`);
      return value;
    },
    async readUiPackage(sha) {
      assert.equal(sha, lock.console.sourceSha);
      return { inariServerSpecVersion: lock.console.serverContractVersion };
    },
    async verifyConsoleContract() {},
    async readAgentChart() {
      return { version: lock.agent.chartVersion, appVersion: `v${lock.agent.version}` };
    },
    async resolveSourceTag() {
      throw new Error("unexpected remote source-tag resolution");
    },
  };
}

function bytesDigest(bytes) {
  return `sha256:${createHash("sha256").update(bytes).digest("hex")}`;
}

async function runPublisher(args, options = {}) {
  try {
    const { stdout, stderr } = await execFile(RC_CANDIDATE_CLI, args, {
      maxBuffer: 16 * 1024 * 1024,
      ...options,
    });
    return { status: 0, stdout, stderr };
  } catch (error) {
    return {
      status: typeof error.code === "number" ? error.code : 1,
      stdout: error.stdout || "",
      stderr: error.stderr || error.message,
    };
  }
}

async function packageWithPublisher(root, ref, chartPath, output, options = {}) {
  await mkdir(dirname(output), { recursive: true });
  const result = await runPublisher([
    "package",
    "--bundle-root", root,
    "--bundle-ref", ref,
    "--chart-path", chartPath,
    "--output", output,
  ], options);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const digest = result.stdout.trim();
  assert.match(digest, /^sha256:[a-f0-9]{64}$/);
  const bytes = await readFile(output);
  assert.equal(digest, bytesDigest(bytes));
  return { digest, bytes, output };
}

function tarString(bytes) {
  const end = bytes.indexOf(0);
  return bytes.subarray(0, end < 0 ? bytes.length : end).toString("utf8");
}

function tarNumber(bytes) {
  if (bytes.length > 0 && bytes[0] & 0x80) {
    let value = BigInt(bytes[0] & 0x7f);
    for (const byte of bytes.subarray(1)) value = value * 256n + BigInt(byte);
    if (value > BigInt(Number.MAX_SAFE_INTEGER)) throw new Error("tar numeric field exceeds safe integer range");
    return Number(value);
  }
  const text = tarString(bytes).trim();
  return text ? Number.parseInt(text, 8) : 0;
}

function parsePax(body) {
  const result = {};
  let offset = 0;
  while (offset < body.length) {
    const space = body.indexOf(0x20, offset);
    if (space < 0) throw new Error("malformed PAX record length");
    const length = Number(body.subarray(offset, space).toString("ascii"));
    if (!Number.isInteger(length) || length <= 0 || offset + length > body.length) throw new Error("invalid PAX record length");
    const record = body.subarray(space + 1, offset + length).toString("utf8");
    if (!record.endsWith("\n")) throw new Error("malformed PAX record terminator");
    const entry = record.slice(0, -1);
    const equals = entry.indexOf("=");
    if (equals <= 0) throw new Error("malformed PAX key/value");
    result[entry.slice(0, equals)] = entry.slice(equals + 1);
    offset += length;
  }
  return result;
}

function safeArchivePath(path) {
  if (!path || path.includes("\0") || path.includes("\\") || path.startsWith("/") || /^[A-Za-z]:/.test(path)) {
    throw new Error(`unsafe archive path ${JSON.stringify(path)}`);
  }
  if (path.split("/").includes("..")) throw new Error(`archive path traversal ${JSON.stringify(path)}`);
  const normalized = posix.normalize(path).replace(/^\.\//, "");
  if (!normalized || normalized === "." || normalized.startsWith("../")) {
    throw new Error(`unsafe normalized archive path ${JSON.stringify(path)}`);
  }
  return normalized;
}

function parseTar(tarBytes) {
  const entries = [];
  const paths = new Set();
  let offset = 0;
  let localPax = {};
  let globalPax = {};
  let longName = null;
  let longLink = null;
  while (offset + 512 <= tarBytes.length) {
    const header = tarBytes.subarray(offset, offset + 512);
    offset += 512;
    if (header.every((value) => value === 0)) break;
    const storedChecksum = tarNumber(header.subarray(148, 156));
    let checksum = 0;
    for (let index = 0; index < header.length; index += 1) {
      checksum += index >= 148 && index < 156 ? 0x20 : header[index];
    }
    if (checksum !== storedChecksum) throw new Error(`tar checksum mismatch at header ${entries.length}`);
    const headerSize = tarNumber(header.subarray(124, 136));
    const type = String.fromCharCode(header[156] || 0x30);
    const effectiveSize = !["x", "g", "L", "K"].includes(type) && localPax.size !== undefined
      ? Number(localPax.size)
      : headerSize;
    if (!Number.isSafeInteger(effectiveSize) || effectiveSize < 0 || offset + effectiveSize > tarBytes.length) {
      throw new Error("truncated or invalid tar entry payload");
    }
    const body = tarBytes.subarray(offset, offset + effectiveSize);
    offset += Math.ceil(effectiveSize / 512) * 512;
    if (offset > tarBytes.length) throw new Error("truncated tar entry padding");
    if (type === "x") {
      localPax = parsePax(body);
      continue;
    }
    if (type === "g") {
      globalPax = { ...globalPax, ...parsePax(body) };
      continue;
    }
    if (type === "L") {
      longName = body.toString("utf8").replace(/\0.*$/s, "").replace(/\n$/, "");
      continue;
    }
    if (type === "K") {
      longLink = body.toString("utf8").replace(/\0.*$/s, "").replace(/\n$/, "");
      continue;
    }
    const headerName = tarString(header.subarray(0, 100));
    const prefix = tarString(header.subarray(345, 500));
    const headerPath = prefix ? `${prefix}/${headerName}` : headerName;
    const path = safeArchivePath(localPax.path || longName || headerPath);
    if (paths.has(path)) throw new Error(`duplicate archive path ${path}`);
    paths.add(path);
    const linkname = localPax.linkpath || longLink || tarString(header.subarray(157, 257));
    const pax = { ...globalPax, ...localPax };
    entries.push({
      index: entries.length,
      path,
      headerPath,
      nameSource: localPax.path ? "pax" : longName ? "gnu" : "header",
      type,
      mode: tarNumber(header.subarray(100, 108)),
      uid: pax.uid !== undefined ? Number(pax.uid) : tarNumber(header.subarray(108, 116)),
      gid: pax.gid !== undefined ? Number(pax.gid) : tarNumber(header.subarray(116, 124)),
      uname: pax.uname || tarString(header.subarray(265, 297)),
      gname: pax.gname || tarString(header.subarray(297, 329)),
      mtime: pax.mtime || tarNumber(header.subarray(136, 148)),
      size: effectiveSize,
      linkname,
      pax,
      contentSha256: type === "0" ? bytesDigest(body) : null,
      body,
    });
    localPax = {};
    longName = null;
    longLink = null;
  }
  return entries;
}

function packageInventory(bytes, depth = 0) {
  if (depth > 4) throw new Error("dependency archive nesting is too deep");
  const tarBytes = gunzipSync(bytes);
  const entries = parseTar(tarBytes);
  const dependencies = [];
  for (const entry of entries) {
    if (entry.type === "0" && /(?:^|\/)charts\/[^/]+\.tgz$/.test(entry.path)) {
      dependencies.push({ path: entry.path, archive: packageInventory(entry.body, depth + 1) });
    }
  }
  return {
    packageSha256: bytesDigest(bytes),
    tarSha256: bytesDigest(tarBytes),
    gzip: { mtime: bytes.readUInt32LE(4), os: bytes[9] },
    entries: entries.map(({ body: _body, ...entry }) => entry),
    dependencies,
  };
}

function comparableArchive(archive) {
  return {
    entries: archive.entries.map(({ index: _index, ...entry }) => entry)
      .sort((left, right) => left.path < right.path ? -1 : left.path > right.path ? 1 : 0),
    dependencies: archive.dependencies.map((dependency) => ({
      path: dependency.path,
      archive: comparableArchive(dependency.archive),
    })).sort((left, right) => left.path < right.path ? -1 : left.path > right.path ? 1 : 0),
  };
}

function classifyPackagePair(baseline, current) {
  if (!baseline || !current) return "artifact-missing";
  if (baseline.record.archive.tarSha256 === current.record.archive.tarSha256) return "gzip-wrapper-only";
  const baselineOrder = baseline.record.archive.entries.map((entry) => entry.path);
  const currentOrder = current.record.archive.entries.map((entry) => entry.path);
  if (candidateTools.canonicalJson(comparableArchive(baseline.record.archive))
    === candidateTools.canonicalJson(comparableArchive(current.record.archive))) {
    return candidateTools.canonicalJson(baselineOrder) === candidateTools.canonicalJson(currentOrder)
      ? "nonordering-archive-metadata"
      : "outer-order-only";
  }
  const baselineDependencies = baseline.record.archive.dependencies;
  const currentDependencies = current.record.archive.dependencies;
  if (candidateTools.canonicalJson(baselineOrder) === candidateTools.canonicalJson(currentOrder)
    && candidateTools.canonicalJson(baselineDependencies.map((entry) => entry.path))
      === candidateTools.canonicalJson(currentDependencies.map((entry) => entry.path))
    && baselineDependencies.length > 0) {
    return "inner-dependency-archive";
  }
  return "functional-or-relevant-metadata";
}

function packageObserver(sample, hash, observations) {
  return async (event) => {
    const bytes = await readFile(event.packagePath);
    assert.equal(event.digest, `sha256:${createHash("sha256").update(bytes).digest("hex")}`);
    const record = {
      format: "rc-digest-regression-package-v1",
      sourceBase,
      helmVersion,
      fixtureHead: event.ref,
      lockHash: hash,
      sample,
      chartPath: event.path,
      mode: event.normalize ? "normalized" : "raw",
      packageFilename: basename(event.packagePath),
      packageDigest: event.digest,
      archive: packageInventory(bytes),
    };
    observations.push({ record, bytes });
    if (evidenceDirectory) {
      const stem = `${sample}-${basename(event.path)}-${record.mode}`;
      await writeFile(join(evidenceDirectory, `${stem}.tgz`), bytes);
      await writeFile(join(evidenceDirectory, `${stem}.json`), `${JSON.stringify(record, null, 2)}\n`);
    }
  };
}

function candidateIo(root, lock, hash, sample, observations) {
  return {
    ...candidateTools.makeIo(root, { onPackage: packageObserver(sample, hash, observations) }),
    ...fakeStableIo(lock),
  };
}

async function assertPublisherParity({
  root,
  ref,
  chartPath,
  outputDirectory,
  sample,
  candidate,
  observations,
  attempts = 2,
}) {
  const name = basename(chartPath);
  const observed = observations.find(({ record }) => record.sample === sample
    && record.chartPath === chartPath && record.mode === "raw");
  assert.ok(observed, `missing observed raw candidate package for ${sample}/${chartPath}`);
  const expectedDigest = candidate.bundle.charts[name].packageDigest;
  assert.equal(observed.record.packageDigest, expectedDigest);
  const publishers = [];
  for (let attempt = 0; attempt < attempts; attempt += 1) {
    const publisher = await packageWithPublisher(
      root,
      ref,
      chartPath,
      join(outputDirectory, `${sample}-${name}-${attempt}.tgz`),
    );
    assert.equal(publisher.digest, expectedDigest, `${sample}/${name} publisher digest`);
    assert.deepEqual(publisher.bytes, observed.bytes, `${sample}/${name} publisher bytes`);
    if (evidenceDirectory) {
      await writeFile(join(evidenceDirectory, `${sample}-${name}-publisher-${attempt}.tgz`), publisher.bytes);
    }
    publishers.push(publisher);
  }

  const inventory = packageInventory(publishers[0].bytes);
  assert.equal(inventory.gzip.mtime, 0);
  assert.equal(inventory.gzip.os, 255);
  if (chartPath === "charts/inari-server") {
    const paths = inventory.entries.map((entry) => entry.path);
    assert.deepEqual(paths, [...paths].sort((left, right) => Buffer.compare(Buffer.from(left), Buffer.from(right))));
    assert.ok(inventory.entries.some((entry) => /(?:^|\/)charts\/[^/]+(?:\/|$)/.test(entry.path)),
      "local file dependencies must be visible as expanded chart members");
    assert.deepEqual(comparableArchive(inventory), comparableArchive(packageInventory(observed.bytes)));
    const lock = parseTar(gunzipSync(publishers[0].bytes)).find((entry) => entry.path === "inari-server/Chart.lock");
    assert.ok(lock, "dependency-bearing package must contain Chart.lock");
    const lockText = lock.body.toString("utf8");
    assert.equal(lockText.split("\n").filter((line) => line.startsWith("generated:")).length, 1);
    assert.match(lockText, /^generated: "1970-01-01T00:00:00Z"$/m);
    assert.match(lockText, /digest: sha256:[a-f0-9]{64}/);
    for (const dependency of ["alpha", "beta", "gamma", "delta"]) {
      assert.match(lockText, new RegExp(`name: ${dependency}(?:\\n|$)`));
    }
  } else {
    assert.equal(inventory.dependencies.length, 0);
    assert.equal(inventory.entries.some((entry) => /(?:^|\/)charts\/[^/]+(?:\/|$)/.test(entry.path)), false);
  }
  return publishers;
}

function identityDifferences(baseline, current, sample) {
  const differences = [];
  for (const path of CHART_PATHS) {
    const name = basename(path);
    for (const field of ["packageDigest", "contentDigest"]) {
      if (baseline.bundle.charts[name][field] !== current.bundle.charts[name][field]) {
        differences.push({ sample, path, field, baseline: baseline.bundle.charts[name][field], current: current.bundle.charts[name][field] });
      }
    }
  }
  if (baseline.candidateId !== current.candidateId) {
    differences.push({ sample, field: "candidateId", baseline: baseline.candidateId, current: current.candidateId });
  }
  return differences;
}

function writeOctal(header, value, offset, length) {
  const text = value.toString(8).padStart(length - 1, "0");
  if (text.length >= length) throw new Error("test tar numeric field overflow");
  header.write(`${text}\0`, offset, length, "ascii");
}

function testTar(entries) {
  const records = [];
  for (const entry of entries) {
    const body = Buffer.isBuffer(entry.body) ? entry.body : Buffer.from(entry.body || "");
    const header = Buffer.alloc(512);
    header.write(entry.path, 0, 100, "utf8");
    writeOctal(header, entry.mode ?? 0o644, 100, 8);
    writeOctal(header, entry.uid ?? 0, 108, 8);
    writeOctal(header, entry.gid ?? 0, 116, 8);
    writeOctal(header, entry.type === "5" ? 0 : body.length, 124, 12);
    writeOctal(header, entry.mtime ?? 0, 136, 12);
    header.write(entry.type || "0", 156, 1, "ascii");
    if (entry.linkname) header.write(entry.linkname, 157, 100, "utf8");
    header.write("ustar\0", 257, 6, "ascii");
    header.write("00", 263, 2, "ascii");
    header.write(entry.uname || "", 265, 32, "utf8");
    header.write(entry.gname || "", 297, 32, "utf8");
    for (let index = 148; index < 156; index += 1) header[index] = 0x20;
    let checksum = 0;
    for (const byte of header) checksum += byte;
    const checksumText = checksum.toString(8).padStart(6, "0");
    header.write(`${checksumText}\0 `, 148, 8, "ascii");
    records.push(header, body);
    if (body.length % 512 !== 0) records.push(Buffer.alloc(512 - body.length % 512));
  }
  return Buffer.concat([...records, Buffer.alloc(1024)]);
}

function testPackage(entries, { gzipMtime = 0, gzipOs = 3, tarBytes } = {}) {
  const bytes = gzipSync(tarBytes || testTar(entries), { level: 9 });
  bytes.writeUInt32LE(gzipMtime, 4);
  bytes[9] = gzipOs;
  return bytes;
}

function paxRecord(key, value) {
  const suffix = ` ${key}=${value}\n`;
  let length = suffix.length + 1;
  while (`${length}${suffix}`.length !== length) length = `${length}${suffix}`.length;
  return `${length}${suffix}`;
}

before(async () => {
  helmVersion = await run("helm", ["version", "--short"]);
  assert.match(helmVersion, HELM_VERSION, "the real-Helm regression requires Helm v4.3.1");
  if (evidenceDirectory) await mkdir(evidenceDirectory, { recursive: true });
});

describe("real Helm candidate packaging test seam", () => {
  it("exposes the production IO factory to the regression harness", () => {
    assert.equal(typeof candidateTools.makeIo, "function");
  });

  it("observes the exact hashed package after hashing and still cleans its checkout", async () => {
    const fixture = await makeSingleChartRepository();
    const observed = [];
    try {
      const io = candidateTools.makeIo(fixture.directory, {
        async onPackage(event) {
          const bytes = await readFile(event.packagePath);
          const copy = join(fixture.directory, "observed.tgz");
          await copyFile(event.packagePath, copy);
          observed.push({ event, bytes, copy });
        },
      });
      const digest = await io.packageChart(fixture.ref, "charts/inari-console");
      assert.equal(observed.length, 1);
      const [{ event, bytes, copy }] = observed;
      assert.equal(event.ref, fixture.ref);
      assert.equal(event.path, "charts/inari-console");
      assert.equal(event.normalize, false);
      assert.equal(event.digest, digest);
      assert.equal(event.digest, `sha256:${createHash("sha256").update(bytes).digest("hex")}`);
      assert.deepEqual(await readFile(copy), bytes);
      assert.equal(await run("git", ["-C", fixture.directory, "status", "--porcelain"]), "?? observed.tgz");
    } finally {
      await rm(fixture.directory, { recursive: true, force: true });
    }
  });
});

describe("publisher raw package parity", () => {
  it("reproduces the reviewed dependency-free RC2 package through candidate and publisher entry points", async () => {
    const directory = await mkdtemp(join(tmpdir(), "inari-rc-publisher-rc2-"));
    try {
      const candidates = [];
      for (let iteration = 0; iteration < 2; iteration += 1) {
        let bytes;
        const io = candidateTools.makeIo(REPOSITORY_ROOT, {
          async onPackage(event) {
            assert.equal(event.normalize, false);
            bytes = await readFile(event.packagePath);
          },
        });
        const digest = await io.packageChart(RC2_PLATFORM.ref, RC2_PLATFORM.path);
        assert.equal(digest, RC2_PLATFORM.packageDigest);
        assert.equal(bytesDigest(bytes), RC2_PLATFORM.packageDigest);
        candidates.push({ digest, bytes });
      }
      const publishers = [];
      for (let iteration = 0; iteration < 2; iteration += 1) {
        publishers.push(await packageWithPublisher(
          REPOSITORY_ROOT,
          RC2_PLATFORM.ref,
          RC2_PLATFORM.path,
          join(directory, `publisher-${iteration}.tgz`),
        ));
      }
      for (const publisher of publishers) {
        assert.equal(publisher.digest, RC2_PLATFORM.packageDigest);
        for (const candidate of candidates) assert.deepEqual(publisher.bytes, candidate.bytes);
      }
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });

  it("retains provenance through normalization and intentionally moves raw and normalized identity", async () => {
    const fixture = await makeSingleChartRepository();
    const chartPath = "charts/inari-console";
    const packageAt = async (ref, normalize) => {
      let bytes;
      const io = candidateTools.makeIo(fixture.directory, {
        async onPackage(event) {
          assert.equal(event.normalize, normalize);
          bytes = await readFile(event.packagePath);
        },
      });
      const digest = normalize
        ? await io.packageNormalizedChart(ref, chartPath)
        : await io.packageChart(ref, chartPath);
      return { digest, bytes };
    };
    try {
      const baselineRaw = await packageAt(fixture.ref, false);
      const baselineNormalized = await packageAt(fixture.ref, true);
      const chartFile = join(fixture.directory, chartPath, "Chart.yaml");
      const original = await readFile(chartFile, "utf8");
      assert.equal(original.includes("inari.io/package-provenance"), false);
      await writeFile(chartFile, `${original}annotations:\n  inari.io/package-provenance: "exact-source-deterministic-v1"\n`);
      await run("git", ["-C", fixture.directory, "add", "--", "charts/inari-console/Chart.yaml"]);
      const provenanceRef = await commit(fixture.directory, "test: record package provenance");

      const firstRaw = await packageAt(provenanceRef, false);
      const firstNormalized = await packageAt(provenanceRef, true);
      const secondRaw = await packageAt(provenanceRef, false);
      const secondNormalized = await packageAt(provenanceRef, true);
      assert.notEqual(firstRaw.digest, baselineRaw.digest, "packageDigest must include intentional provenance");
      assert.notEqual(firstNormalized.digest, baselineNormalized.digest, "contentDigest must include intentional provenance");
      assert.deepEqual(firstRaw.bytes, secondRaw.bytes, "annotated candidate package must be deterministic");
      assert.deepEqual(firstNormalized.bytes, secondNormalized.bytes, "annotated normalized package must be deterministic");

      const publisher = await packageWithPublisher(
        fixture.directory,
        provenanceRef,
        chartPath,
        join(fixture.directory, "publisher-provenance.tgz"),
      );
      assert.equal(publisher.digest, firstRaw.digest);
      assert.deepEqual(publisher.bytes, firstRaw.bytes);

      const chartEntry = parseTar(gunzipSync(firstNormalized.bytes))
        .find((entry) => entry.path === "inari-console/Chart.yaml");
      assert.ok(chartEntry, "normalized package must contain Chart.yaml");
      assert.match(chartEntry.body.toString("utf8"), /^  inari\.io\/package-provenance: "?exact-source-deterministic-v1"?$/m);
    } finally {
      await rm(fixture.directory, { recursive: true, force: true });
    }
  });

  it("matches direct candidate and publisher bytes for all four charts with package provenance", async () => {
    const fixture = await makeBundleFixture("publisher", { provenance: true });
    const observations = [];
    try {
      for (const chartPath of CHART_PATHS) {
        const name = basename(chartPath);
        const sample = `publisher-direct-${name}`;
        const io = candidateIo(fixture.clones[0].directory, fixture.lock, fixture.hash, sample, observations);
        const packageDigest = await io.packageChart(fixture.ref, chartPath);
        const candidate = { bundle: { charts: { [name]: { packageDigest } } } };
        await assertPublisherParity({
          root: fixture.clones[0].directory,
          ref: fixture.ref,
          chartPath,
          outputDirectory: join(fixture.directory, "publisher-direct"),
          sample,
          candidate,
          observations,
        });
      }
    } finally {
      await rm(fixture.directory, { recursive: true, force: true });
    }
  });

  it("rejects invalid publisher inputs and cleans temporary packages after output failures", async () => {
    const fixture = await makeSingleChartRepository();
    try {
      const valid = [
        "package",
        "--bundle-root", fixture.directory,
        "--bundle-ref", fixture.ref,
        "--chart-path", "charts/inari-console",
      ];
      const invalidCases = [
        {
          args: [...valid.map((value) => value === fixture.ref ? "not-a-commit" : value), "--output", join(fixture.directory, "bad-ref.tgz")],
          expected: /package.*bundle commit/i,
          output: join(fixture.directory, "bad-ref.tgz"),
        },
        {
          args: [...valid, "--output", join(fixture.directory, "bad-path.tgz")].map((value) => value === "charts/inari-console" ? "charts/not-a-chart" : value),
          expected: /package.*chart-path/i,
          output: join(fixture.directory, "bad-path.tgz"),
        },
        {
          args: valid,
          expected: /package.*output/i,
          output: join(fixture.directory, "missing-output.tgz"),
        },
      ];
      for (const testCase of invalidCases) {
        const result = await runPublisher(testCase.args);
        assert.notEqual(result.status, 0);
        assert.match(result.stderr, testCase.expected);
        assert.equal(result.stdout, "");
        await assert.rejects(readFile(testCase.output), { code: "ENOENT" });
      }

      const isolatedTemp = join(fixture.directory, "isolated-tmp");
      const outputDirectory = join(fixture.directory, "output-is-a-directory");
      await mkdir(isolatedTemp);
      await mkdir(outputDirectory);
      const result = await runPublisher([...valid, "--output", outputDirectory], {
        env: { ...process.env, TMPDIR: isolatedTemp },
      });
      assert.notEqual(result.status, 0);
      assert.equal(result.stdout, "");
      assert.deepEqual(await readdir(isolatedTemp), []);
      assert.equal(await run("git", ["-C", fixture.directory, "status", "--porcelain"]), "");
    } finally {
      await rm(fixture.directory, { recursive: true, force: true });
    }
  });
});

describe("dependency-bearing immutable candidate identities", () => {
  it("keeps raw, normalized, and candidate digests stable across the fixed clean-checkout matrix", async () => {
    const fixture = await makeBundleFixture();
    const observations = [];
    const differences = [];
    let baseline;
    let baselineSample;
    const directBaselines = new Map();
    const directBaselineSamples = new Map();
    try {
      for (const clone of fixture.clones) {
        assert.equal(await readFile(join(clone.directory, "rc-candidate.lock.json"), "utf8"), `${candidateTools.canonicalJson(fixture.lock)}\n`);
        for (const normalize of [false, true]) {
          const sample = `${clone.name}-direct`;
          const io = candidateIo(clone.directory, fixture.lock, fixture.hash, sample, observations);
          const value = normalize
            ? await io.packageNormalizedChart(fixture.ref, CHART_PATHS[0])
            : await io.packageChart(fixture.ref, CHART_PATHS[0]);
          const key = normalize ? "normalized" : "raw";
          if (!directBaselines.has(key)) {
            directBaselines.set(key, value);
            directBaselineSamples.set(key, sample);
          } else if (directBaselines.get(key) !== value) {
            differences.push({ sample, path: CHART_PATHS[0], field: key, baseline: directBaselines.get(key), current: value });
          }
        }
        for (let iteration = 0; iteration < 4; iteration += 1) {
          const sample = `${clone.name}-resolve-${iteration}`;
          const io = candidateIo(clone.directory, fixture.lock, fixture.hash, sample, observations);
          const candidate = await candidateTools.resolveCandidate({
            channel: "rc",
            lock: fixture.lock,
            bundleRef: fixture.ref,
            runContext: { runId: "local-fixture", runAttempt: String(iteration + 1), pullRequest: 7 },
          }, io);
          assert.equal(candidate.lockHash, fixture.hash);
          assert.equal(candidate.bundle.sourceSha, fixture.ref);
          for (const [name, expected] of Object.entries(CONTROL_DIGESTS)) {
            assert.equal(candidate.bundle.charts[name].packageDigest, expected.packageDigest, `${name} raw control identity changed`);
            assert.equal(candidate.bundle.charts[name].contentDigest, expected.contentDigest, `${name} normalized control identity changed`);
          }
          if (iteration === 0) {
            for (const path of [CHART_PATHS[0], CHART_PATHS[1]]) {
              await assertPublisherParity({
                root: clone.directory,
                ref: fixture.ref,
                chartPath: path,
                outputDirectory: join(fixture.directory, "publisher-matrix"),
                sample,
                candidate,
                observations,
              });
            }
          }
          if (evidenceDirectory) {
            await writeFile(join(evidenceDirectory, `${sample}-fixture-candidate.json`), `${candidateTools.canonicalJson(candidate)}\n`);
          }
          if (!baseline) {
            baseline = candidate;
            baselineSample = sample;
          } else differences.push(...identityDifferences(baseline, candidate, sample));
          assert.equal(await run("git", ["-C", clone.directory, "status", "--porcelain"]), "");
        }
      }
      if (differences.length > 0 && evidenceDirectory) {
        const classifications = differences.filter((difference) => difference.path).map((difference) => {
          const mode = difference.field === "packageDigest" || difference.field === "raw" ? "raw" : "normalized";
          const originalSample = ["raw", "normalized"].includes(difference.field)
            ? directBaselineSamples.get(mode)
            : baselineSample;
          const select = (sample) => observations.find(({ record }) => record.sample === sample
            && record.chartPath === difference.path && record.mode === mode);
          return {
            ...difference,
            classification: classifyPackagePair(select(originalSample), select(difference.sample)),
          };
        });
        const summary = { sourceBase, helmVersion, fixtureHead: fixture.ref, lockHash: fixture.hash, differences, classifications };
        await writeFile(join(evidenceDirectory, "mismatch-summary.json"), `${JSON.stringify(summary, null, 2)}\n`);
        await writeFile(join(evidenceDirectory, "classification.json"), `${JSON.stringify({ sourceBase, helmVersion, fixtureHead: fixture.ref, classifications }, null, 2)}\n`);
      }
      assert.equal(differences.length, 0, `same-input identities diverged; inspect ${join(evidenceDirectory || "<unset RC_DIGEST_EVIDENCE_DIR>", "mismatch-summary.json")}: ${JSON.stringify(differences)}`);
    } finally {
      await rm(fixture.directory, { recursive: true, force: true });
    }
  });

  it("keeps deliberate parent and dependency changes visible without moving control charts", async () => {
    const fixture = await makeBundleFixture("functional");
    const observations = [];
    const resolveAt = async (ref, sample) => candidateTools.resolveCandidate({
      channel: "rc",
      lock: fixture.lock,
      bundleRef: ref,
      runContext: { runId: "functional-fixture", runAttempt: "1", pullRequest: 7 },
    }, candidateIo(fixture.source, fixture.lock, fixture.hash, sample, observations));
    const variants = [
      {
        name: "parent-content",
        contentEqual: false,
        edits: [{ path: "charts/inari-server/templates/configmap.yaml", from: "  value: baseline\n", to: "  value: changed\n" }],
      },
      {
        name: "parent-version",
        contentEqual: true,
        edits: [{ path: "charts/inari-server/Chart.yaml", from: "version: 1.0.0-rc.10\n", to: "version: 1.0.0-rc.11\n" }],
      },
      {
        name: "dependency-content",
        contentEqual: false,
        edits: [{ path: "charts/inari-server/testdata/alpha/templates/configmap.yaml", from: "  value: alpha\n", to: "  value: alpha-changed\n" }],
      },
      {
        name: "dependency-version",
        contentEqual: false,
        edits: [
          { path: "charts/inari-server/testdata/alpha/Chart.yaml", from: "version: 1.0.0\n", to: "version: 1.1.0\n" },
          {
            path: "charts/inari-server/Chart.yaml",
            from: "  - name: alpha\n    version: 1.0.0\n    repository: file://./testdata/alpha\n",
            to: "  - name: alpha\n    version: 1.1.0\n    repository: file://./testdata/alpha\n",
          },
        ],
      },
      {
        name: "dependency-repository",
        contentEqual: false,
        edits: [{
          path: "charts/inari-server/Chart.yaml",
          from: "    repository: file://./testdata/alpha\n",
          to: "    repository: file://./testdata/alpha-alias\n",
        }],
      },
    ];
    try {
      const baseline = await resolveAt(fixture.ref, "functional-baseline");
      for (const variant of variants) {
        const originals = new Map();
        for (const edit of variant.edits) {
          const absolute = join(fixture.source, edit.path);
          const text = await readFile(absolute, "utf8");
          originals.set(edit.path, text);
          assert.equal(text.split(edit.from).length - 1, 1, `${variant.name} edit target must be unique`);
          await writeFile(absolute, text.replace(edit.from, edit.to));
        }
        const paths = variant.edits.map((edit) => edit.path);
        await run("git", ["-C", fixture.source, "add", ...paths]);
        const variantRef = await commit(fixture.source, `test: ${variant.name}`);
        const candidate = await resolveAt(variantRef, `functional-${variant.name}`);
        await assertPublisherParity({
          root: fixture.source,
          ref: variantRef,
          chartPath: CHART_PATHS[0],
          outputDirectory: join(fixture.directory, "publisher-functional"),
          sample: `functional-${variant.name}`,
          candidate,
          observations,
          attempts: 1,
        });
        const baselineChart = baseline.bundle.charts["inari-server"];
        const chart = candidate.bundle.charts["inari-server"];
        assert.notEqual(chart.packageDigest, baselineChart.packageDigest, `${variant.name} must change packageDigest`);
        if (variant.contentEqual) {
          assert.equal(chart.contentDigest, baselineChart.contentDigest, `${variant.name} must preserve normalized content`);
        } else {
          assert.notEqual(chart.contentDigest, baselineChart.contentDigest, `${variant.name} must change contentDigest`);
        }
        assert.notEqual(candidate.candidateId, baseline.candidateId, `${variant.name} must change candidateId`);
        assert.equal(candidate.lockHash, baseline.lockHash);
        for (const name of ["inari-console", "inari-platform", "inari-platform-graphs"]) {
          assert.equal(candidate.bundle.charts[name].packageDigest, baseline.bundle.charts[name].packageDigest, `${variant.name} moved ${name} packageDigest`);
          assert.equal(candidate.bundle.charts[name].contentDigest, baseline.bundle.charts[name].contentDigest, `${variant.name} moved ${name} contentDigest`);
        }
        for (const [path, text] of originals) await writeFile(join(fixture.source, path), text);
        await run("git", ["-C", fixture.source, "add", ...paths]);
        await commit(fixture.source, `test: restore ${variant.name}`);
      }
    } finally {
      await rm(fixture.directory, { recursive: true, force: true });
    }
  });
});

describe("canonical dependency-bearing chart packages", () => {
  const dependencyEntries = () => [
    { path: "parent/Chart.yaml", body: "parent\n", mtime: 0, uid: 0, gid: 0 },
    { path: "parent/charts/beta/Chart.yaml", body: "beta\n", mtime: 0, uid: 0, gid: 0 },
    { path: "parent/charts/alpha/Chart.yaml", body: "alpha\n", mtime: 0, uid: 0, gid: 0 },
    { path: "parent/values.yaml", body: "value: baseline\n", mtime: 0, uid: 0, gid: 0 },
  ];

  it("exposes the narrowly scoped outer-package canonicalizer", () => {
    assert.equal(typeof candidateTools.canonicalizeChartPackage, "function");
  });

  it("sorts dependency-bearing members, fixes only the gzip wrapper, and preserves relevant metadata", async () => {
    assert.equal(typeof candidateTools.canonicalizeChartPackage, "function");
    const directory = await mkdtemp(join(tmpdir(), "inari-rc-canonical-order-"));
    try {
      const first = join(directory, "first.tgz");
      const second = join(directory, "second.tgz");
      const plain = join(directory, "plain.tgz");
      const firstBytes = testPackage(dependencyEntries(), { gzipMtime: 123, gzipOs: 3 });
      const reordered = dependencyEntries().reverse();
      const secondBytes = testPackage(reordered, { gzipMtime: 456, gzipOs: 255 });
      const plainBytes = testPackage([
        { path: "parent/values.yaml", body: "value: plain\n", mtime: 123, uid: 10, gid: 20 },
        { path: "parent/Chart.yaml", body: "plain\n", mtime: 123, uid: 10, gid: 20 },
      ], { gzipMtime: 999, gzipOs: 3 });
      await Promise.all([writeFile(first, firstBytes), writeFile(second, secondBytes), writeFile(plain, plainBytes)]);
      await candidateTools.canonicalizeChartPackage(first);
      await candidateTools.canonicalizeChartPackage(second);
      const canonical = await readFile(first);
      assert.deepEqual(await readFile(second), canonical);
      assert.deepEqual(await readFile(plain), plainBytes, "nondependency chart bytes must not change");
      const inventory = packageInventory(canonical);
      assert.equal(inventory.gzip.mtime, 0);
      assert.equal(inventory.gzip.os, 255);
      assert.deepEqual(inventory.entries.map((entry) => entry.path), [
        "parent/Chart.yaml",
        "parent/charts/alpha/Chart.yaml",
        "parent/charts/beta/Chart.yaml",
        "parent/values.yaml",
      ]);

      for (const [name, change] of [
        ["mode", (entry) => ({ ...entry, mode: 0o755 })],
        ["mtime", (entry) => ({ ...entry, mtime: 1 })],
        ["uid", (entry) => ({ ...entry, uid: 1 })],
      ]) {
        const changed = join(directory, `${name}.tgz`);
        const entries = dependencyEntries();
        entries[2] = change(entries[2]);
        await writeFile(changed, testPackage(entries));
        await candidateTools.canonicalizeChartPackage(changed);
        assert.notDeepEqual(await readFile(changed), canonical, `${name} metadata must remain visible`);
      }
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });

  it("rejects unsafe, duplicate, malformed, and special entries without changing the original", async () => {
    assert.equal(typeof candidateTools.canonicalizeChartPackage, "function");
    const directory = await mkdtemp(join(tmpdir(), "inari-rc-canonical-reject-"));
    const valid = testPackage(dependencyEntries());
    const cases = [
      ["absolute", testPackage([{ path: "/etc/passwd", body: "bad" }, ...dependencyEntries()])],
      ["traversal", testPackage([{ path: "parent/charts/alpha/../../escape", body: "bad" }])],
      ["duplicate", testPackage([...dependencyEntries(), { path: "parent/./Chart.yaml", body: "duplicate" }])],
      ["collision", testPackage([
        { path: "parent/charts/a", body: "file" },
        { path: "parent/charts/a/b", body: "child" },
      ])],
      ["pax-path", testPackage([
        { path: "pax", type: "x", body: paxRecord("path", "../escape") },
        { path: "parent/charts/alpha/Chart.yaml", body: "alpha" },
      ])],
      ["duplicate-pax-path", testPackage([
        {
          path: "pax",
          type: "x",
          body: paxRecord("path", "../escape") + paxRecord("path", "parent/charts/alpha/Chart.yaml"),
        },
        { path: "parent/charts/alpha/Chart.yaml", body: "alpha" },
      ])],
      ["gnu-path", testPackage([
        { path: "longname", type: "L", body: Buffer.from("/tmp/escape\0") },
        { path: "parent/charts/alpha/Chart.yaml", body: "alpha" },
      ])],
      ["global-pax", testPackage([
        { path: "global", type: "g", body: paxRecord("mtime", "0") },
        ...dependencyEntries(),
      ])],
      ["truncated", testPackage([], { tarBytes: gunzipSync(valid).subarray(0, 300) })],
      ...["1", "2", "3", "4", "6"].map((type) => [
        `special-${type}`,
        testPackage([{ path: `parent/charts/special-${type}`, type, linkname: "target", body: "" }]),
      ]),
    ];
    try {
      for (const [name, bytes] of cases) {
        const file = join(directory, `${name}.tgz`);
        await writeFile(file, bytes);
        await assert.rejects(candidateTools.canonicalizeChartPackage(file), name);
        assert.deepEqual(await readFile(file), bytes, `${name} must leave the original untouched`);
      }
      assert.deepEqual((await readdir(directory)).sort(), cases.map(([name]) => `${name}.tgz`).sort());
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });

  it("isolates concurrent canonicalization and cleans temporary outputs", async () => {
    assert.equal(typeof candidateTools.canonicalizeChartPackage, "function");
    const directory = await mkdtemp(join(tmpdir(), "inari-rc-canonical-concurrent-"));
    try {
      const first = join(directory, "first.tgz");
      const second = join(directory, "second.tgz");
      await writeFile(first, testPackage(dependencyEntries(), { gzipMtime: 1 }));
      await writeFile(second, testPackage(dependencyEntries().reverse(), { gzipMtime: 2 }));
      await Promise.all([
        candidateTools.canonicalizeChartPackage(first),
        candidateTools.canonicalizeChartPackage(second),
        candidateTools.canonicalizeChartPackage(first),
      ]);
      assert.deepEqual(await readFile(first), await readFile(second));
      assert.deepEqual((await readdir(directory)).sort(), ["first.tgz", "second.tgz"]);
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });
});

describe("real Helm packaging cleanup isolation", () => {
  it("isolates concurrent package modes and cleans dependency and observer failures", async () => {
    const fixture = await makeBundleFixture("cleanup");
    const broken = await makeBundleFixture("broken");
    const isolatedTemp = join(fixture.directory, "isolated-tmp");
    await mkdir(isolatedTemp);
    const chartPath = "charts/inari-server/Chart.yaml";
    const chartFile = join(broken.source, chartPath);
    const chartText = await readFile(chartFile, "utf8");
    await writeFile(chartFile, chartText.replace("file://./testdata/alpha\n", "file://./testdata/missing\n"));
    await run("git", ["-C", broken.source, "add", chartPath]);
    const brokenRef = await commit(broken.source, "test: missing local dependency");
    const previousTemp = process.env.TMPDIR;
    process.env.TMPDIR = isolatedTemp;
    const observations = [];
    try {
      const root = fixture.clones[0].directory;
      const io = (sample) => candidateIo(root, fixture.lock, fixture.hash, sample, observations);
      const results = await Promise.allSettled([
        io("concurrent-server-raw-a").packageChart(fixture.ref, CHART_PATHS[0]),
        io("concurrent-server-raw-b").packageChart(fixture.ref, CHART_PATHS[0]),
        io("concurrent-server-normalized-a").packageNormalizedChart(fixture.ref, CHART_PATHS[0]),
        io("concurrent-server-normalized-b").packageNormalizedChart(fixture.ref, CHART_PATHS[0]),
        io("concurrent-console-raw").packageChart(fixture.ref, CHART_PATHS[1]),
        io("concurrent-console-normalized").packageNormalizedChart(fixture.ref, CHART_PATHS[1]),
        candidateIo(broken.source, broken.lock, broken.hash, "intentional-dependency-failure", observations)
          .packageChart(brokenRef, CHART_PATHS[0]),
        candidateTools.makeIo(root, {
          async onPackage() { throw new Error("intentional observer failure"); },
        }).packageChart(fixture.ref, CHART_PATHS[0]),
      ]);
      for (let index = 0; index < 6; index += 1) {
        assert.equal(results[index].status, "fulfilled", `unexpected concurrent packaging failure: ${results[index].reason}`);
      }
      assert.equal(results[0].value, results[1].value);
      assert.equal(results[2].value, results[3].value);
      assert.equal(results[4].value, CONTROL_DIGESTS["inari-console"].packageDigest);
      assert.equal(results[5].value, CONTROL_DIGESTS["inari-console"].contentDigest);
      assert.notEqual(results[0].value, results[4].value);
      assert.notEqual(results[2].value, results[5].value);
      assert.equal(results[6].status, "rejected");
      assert.match(results[6].reason.message, /dependency build|missing|no such file/i);
      assert.equal(results[7].status, "rejected");
      assert.match(results[7].reason.message, /intentional observer failure/);
      assert.deepEqual(await readdir(isolatedTemp), []);
      for (const clone of fixture.clones) assert.equal(await run("git", ["-C", clone.directory, "status", "--porcelain"]), "");
      assert.equal(await run("git", ["-C", broken.source, "status", "--porcelain"]), "");
    } finally {
      if (previousTemp === undefined) delete process.env.TMPDIR;
      else process.env.TMPDIR = previousTemp;
      await rm(fixture.directory, { recursive: true, force: true });
      await rm(broken.directory, { recursive: true, force: true });
    }
  });
});
