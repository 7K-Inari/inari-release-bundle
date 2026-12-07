#!/usr/bin/env node
import { execFile as execFileCallback } from "node:child_process";
import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { mkdir, mkdtemp, readFile, readdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { promisify } from "node:util";

const execFile = promisify(execFileCallback);
const STABLE = /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/;
const RC = /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-rc\.([1-9][0-9]*)$/;
const SHA = /^[a-f0-9]{40}$/;
const DIGEST = /^sha256:[a-f0-9]{64}$/;
const CHART_PATHS = [
  "charts/inari-server",
  "charts/inari-console",
  "charts/inari-platform",
  "charts/inari-platform-graphs",
];
const REPOSITORIES = {
  server: "https://github.com/7K-Inari/inari-server.git",
  agent: "https://github.com/7K-Inari/inari-agent.git",
  console: "https://github.com/7K-Inari/inari-ui.git",
};

export function validateVersion(version, channel) {
  const valid = channel === "rc" ? RC.test(version) : channel === "stable" ? STABLE.test(version) : false;
  if (!valid) {
    const expected = channel === "rc" ? "X.Y.Z-rc.N" : channel === "stable" ? "X.Y.Z" : "channel rc or stable";
    throw new Error(`invalid ${channel} version '${version}' (expected ${expected})`);
  }
  return true;
}

function sorted(value) {
  if (Array.isArray(value)) return value.map(sorted);
  if (value && typeof value === "object") {
    return Object.fromEntries(Object.keys(value).sort().map((key) => [key, sorted(value[key])]));
  }
  return value;
}

export function canonicalJson(value) {
  return JSON.stringify(sorted(value));
}

function sha256(value) {
  return `sha256:${createHash("sha256").update(value).digest("hex")}`;
}

function required(object, key, component) {
  if (typeof object?.[key] !== "string" || object[key].length === 0) {
    throw new Error(`${component}.${key} is required`);
  }
  return object[key];
}

function validateComponent(component, name, channel) {
  const version = required(component, "version", name);
  validateVersion(version, channel);
  const sourceTag = required(component, "sourceTag", name);
  if (sourceTag !== `v${version}`) throw new Error(`${name}.sourceTag must be v${version}`);
  const sourceSha = required(component, "sourceSha", name);
  if (!SHA.test(sourceSha)) throw new Error(`${name}.sourceSha must be a full lowercase commit`);
}

function validateLock(lock) {
  if (lock?.schemaVersion !== 2) throw new Error("candidate lock schemaVersion must be 2");
  // RCs exist only for bundle charts. Components and the console's server
  // contract are always explicit stable releases.
  for (const name of ["server", "agent", "console"]) validateComponent(lock[name], name, "stable");
  validateVersion(required(lock.console, "serverContractVersion", "console"), "stable");
  const contractTag = required(lock.console, "serverContractSourceTag", "console");
  if (contractTag !== `v${lock.console.serverContractVersion}`) {
    throw new Error(`console.serverContractSourceTag must be v${lock.console.serverContractVersion}`);
  }
  const contractSha = required(lock.console, "serverContractSourceSha", "console");
  if (!SHA.test(contractSha)) throw new Error("console.serverContractSourceSha must be a full lowercase commit");
  for (const [name, fields] of Object.entries({
    server: ["imageDigest", "kubeproxyDigest", "openApiDigest"],
    agent: ["imageDigest", "chartDigest"],
    console: ["bundleDigest", "serverContractOpenApiDigest"],
  })) {
    for (const field of fields) {
      const value = required(lock[name], field, name);
      if (!DIGEST.test(value)) throw new Error(`${name}.${field} must be a sha256 digest`);
    }
  }
  if (lock.agent.chartVersion !== lock.agent.version) {
    throw new Error("agent.chartVersion must exactly match agent.version");
  }
  return lock;
}

function scalar(text, key, path) {
  const match = text.match(new RegExp(`^${key}:\\s*["']?([^\\s"'#]+)`, "m"));
  if (!match) throw new Error(`${path}: missing ${key}`);
  return match[1];
}

function sectionScalar(text, section, key, path) {
  const lines = text.split("\n");
  const start = lines.findIndex((line) => line.trimEnd() === `${section}:`);
  if (start < 0) throw new Error(`${path}: missing ${section} section`);
  for (let index = start + 1; index < lines.length; index += 1) {
    const line = lines[index];
    if (line && !/^\s/.test(line)) break;
    const escapedKey = key.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const match = line.match(new RegExp(`^\\s+${escapedKey}:\\s*["']?([^\\s"'#]+)`));
    if (match) return match[1];
  }
  throw new Error(`${path}: missing ${section}.${key}`);
}

function optionalSectionScalar(text, section, key, path) {
  try {
    return sectionScalar(text, section, key, path);
  } catch (error) {
    if (error.message.includes(": missing")) return null;
    throw error;
  }
}

async function readBundle(io, ref, channel) {
  const charts = {};
  for (const path of CHART_PATHS) {
    const chartPath = `${path}/Chart.yaml`;
    const text = await io.readBundle(ref, chartPath);
    const name = basename(path);
    const version = scalar(text, "version", chartPath);
    try {
      validateVersion(version, channel);
    } catch (error) {
      throw new Error(`${chartPath}: invalid chart version: ${error.message}`);
    }
    // Older stable tags predate the annotation and remain repairable. RCs must
    // carry explicit channel metadata; no RC default is inferred.
    const releaseChannel = optionalSectionScalar(text, "annotations", "inari.io/release-channel", chartPath)
      || (channel === "stable" ? "stable" : "<missing>");
    if (releaseChannel !== channel) {
      throw new Error(`${chartPath}: release-channel ${releaseChannel} does not match ${channel}`);
    }
    charts[name] = {
      version,
      appVersion: scalar(text, "appVersion", chartPath),
      releaseChannel,
      candidateLockHash: optionalSectionScalar(text, "annotations", "inari.io/candidate-lock-hash", chartPath),
    };
  }
  const consoleValuesPath = "charts/inari-console/values.yaml";
  const consoleValues = await io.readBundle(ref, consoleValuesPath);
  const platformValuesPath = "charts/inari-platform/values.yaml";
  const platformValues = await io.readBundle(ref, platformValuesPath);
  return {
    charts,
    consoleTag: sectionScalar(consoleValues, "bundle", "tag", consoleValuesPath),
    agentRecommended: sectionScalar(platformValues, "agent", "recommended", platformValuesPath).replace(/^v/, ""),
  };
}

function checkBundleSelection(bundle, selection, channel) {
  for (const [chart, component] of [["inari-server", "server"], ["inari-console", "console"]]) {
    if (bundle.charts[chart].appVersion !== selection[component].version) {
      throw new Error(`${chart} appVersion ${bundle.charts[chart].appVersion} does not match selected ${component} ${selection[component].version}`);
    }
  }
  if (bundle.consoleTag !== selection.console.version) {
    throw new Error(`inari-console bundle.tag ${bundle.consoleTag} does not match selected console ${selection.console.version}`);
  }
  if (bundle.agentRecommended !== selection.agent.version) {
    throw new Error(`${channel} agent recommendation ${bundle.agentRecommended} does not match ${selection.agent.version}`);
  }
}

function artifactReferences(selection) {
  return {
    "server.imageDigest": `ghcr.io/7k-inari/inari-server:${selection.server.version}`,
    "server.kubeproxyDigest": `ghcr.io/7k-inari/inari-kubeproxy:${selection.server.version}`,
    "server.openApiDigest": `ghcr.io/7k-inari/inari-server-openapi:${selection.server.version}`,
    "agent.imageDigest": `ghcr.io/7k-inari/inari-agent:v${selection.agent.version}`,
    "agent.chartDigest": `ghcr.io/7k-inari/charts/inari-agent:${selection.agent.chartVersion}`,
    "console.bundleDigest": `ghcr.io/7k-inari/inari-ui-bundle:${selection.console.version}`,
    "console.serverContractOpenApiDigest": `ghcr.io/7k-inari/inari-server-openapi:${selection.console.serverContractVersion}`,
  };
}

async function stableRelease(name, repository, tag, io) {
  let release;
  try {
    release = await io.resolveStableRelease(repository, tag);
  } catch (error) {
    throw new Error(`${name} stable release ${tag} cannot be resolved: ${error.message}`);
  }
  if (release.draft !== false || release.prerelease !== false) {
    throw new Error(`${name} stable release ${tag} must be published, non-draft, and non-prerelease`);
  }
  if (!SHA.test(release.sourceSha)) throw new Error(`${name} stable release ${tag} has no full source commit`);
  if (typeof release.releaseUrl !== "string" || !release.releaseUrl) {
    throw new Error(`${name} stable release ${tag} has no release URL`);
  }
  return release;
}

async function verifyStableRelease(name, repository, component, io) {
  const release = await stableRelease(name, repository, component.sourceTag, io);
  if (release.sourceSha !== component.sourceSha) {
    throw new Error(`${name} source tag ${component.sourceTag} resolves to ${release.sourceSha}, not locked SHA ${component.sourceSha}`);
  }
  return release;
}

async function verifyAgentChart(selection, io) {
  const ref = `ghcr.io/7k-inari/charts/inari-agent@${selection.agent.chartDigest}`;
  let chart;
  try {
    chart = await io.readAgentChart(ref);
  } catch (error) {
    throw new Error(`digest-pinned agent chart ${ref} cannot be read: ${error.message}`);
  }
  if (chart.version !== selection.agent.version) {
    throw new Error(`agent chart version ${chart.version} does not match ${selection.agent.version}`);
  }
  if (chart.appVersion !== `v${selection.agent.version}`) {
    throw new Error(`agent chart appVersion ${chart.appVersion} does not match v${selection.agent.version}`);
  }
}

async function verifySelection(selection, io) {
  const releases = {};
  for (const name of ["server", "agent", "console"]) {
    releases[name] = await verifyStableRelease(name, REPOSITORIES[name], selection[name], io);
  }
  releases.consoleContract = await verifyStableRelease(
    "console server contract",
    REPOSITORIES.server,
    {
      sourceTag: selection.console.serverContractSourceTag,
      sourceSha: selection.console.serverContractSourceSha,
    },
    io,
  );
  for (const [field, ref] of Object.entries(artifactReferences(selection))) {
    const [componentName, key] = field.split(".");
    let actual;
    try {
      actual = await io.resolveDigest(ref);
    } catch (error) {
      throw new Error(`required artifact ${ref} cannot be resolved: ${error.message}`);
    }
    const expected = selection[componentName][key];
    if (actual !== expected) {
      throw new Error(`${ref} has digest ${actual}, not locked digest ${expected}`);
    }
  }
  await verifyAgentChart(selection, io);
  return releases;
}

export async function selectionFromVersions(versions, io) {
  for (const name of ["server", "agent", "console"]) validateVersion(versions[name], "stable");
  const selection = { schemaVersion: 2 };
  for (const name of ["server", "agent", "console"]) {
    const version = versions[name];
    const sourceTag = `v${version}`;
    const release = await stableRelease(name, REPOSITORIES[name], sourceTag, io);
    selection[name] = { version, sourceTag, sourceSha: release.sourceSha };
  }
  const uiPackage = await io.readUiPackage(selection.console.sourceSha);
  try {
    validateVersion(uiPackage.inariServerSpecVersion, "stable");
  } catch (error) {
    throw new Error(`console server contract must be a strict stable version: ${error.message}`);
  }
  const contractRelease = await stableRelease(
    "console server contract",
    REPOSITORIES.server,
    `v${uiPackage.inariServerSpecVersion}`,
    io,
  );
  Object.assign(selection.console, {
    serverContractVersion: uiPackage.inariServerSpecVersion,
    serverContractSourceTag: `v${uiPackage.inariServerSpecVersion}`,
    serverContractSourceSha: contractRelease.sourceSha,
  });
  selection.agent.chartVersion = versions.agent;
  for (const [field, ref] of Object.entries(artifactReferences(selection))) {
    const [componentName, key] = field.split(".");
    selection[componentName][key] = await io.resolveDigest(ref);
  }
  await verifyAgentChart(selection, io);
  return validateLock(selection);
}

function parseBundleTag(tag) {
  const match = tag.match(/^inari-server-v(.+)$/);
  if (!match || !RC.test(match[1])) return null;
  return match[1];
}

function compareRcVersions(left, right) {
  // SemVer numeric identifiers are unbounded. Number would collapse distinct
  // versions above MAX_SAFE_INTEGER and could select an older scheduled RC.
  const a = left.match(RC).slice(1, 5).map((value) => BigInt(value));
  const b = right.match(RC).slice(1, 5).map((value) => BigInt(value));
  for (let index = 0; index < a.length; index += 1) {
    if (a[index] > b[index]) return 1;
    if (a[index] < b[index]) return -1;
  }
  return 0;
}

async function selectScheduledBundle(selection, io) {
  const expectedLockHash = sha256(canonicalJson(selection));
  const tags = (await io.listBundleTags())
    .map((tag) => ({ tag, version: parseBundleTag(tag) }))
    .filter((entry) => entry.version)
    .sort((a, b) => compareRcVersions(b.version, a.version));
  for (const entry of tags) {
    const ref = await io.resolveBundleTag(entry.tag);
    if (!SHA.test(ref)) throw new Error(`${entry.tag} does not resolve to a full commit`);
    const bundle = await readBundle(io, ref, "rc");
    if (bundle.charts["inari-server"].version !== entry.version) continue;
    try {
      checkBundleSelection(bundle, selection, "rc");
      for (const chart of Object.values(bundle.charts)) {
        if (chart.candidateLockHash !== expectedLockHash) throw new Error("candidate lock hash mismatch");
      }
      return { ref, sourceTag: entry.tag, bundle };
    } catch {
      // A newer lock may select artifacts that this older bundle RC did not
      // test. Keep looking only at exact RC tags; never substitute stable.
    }
  }
  throw new Error("selected bundle RC not published: no inari-server-vX.Y.Z-rc.N tag matches the reviewed component lock");
}

function componentEvidence(selection, releases) {
  const refs = artifactReferences(selection);
  return {
    server: {
      ...selection.server,
      releaseUrl: releases.server.releaseUrl,
      imageRef: `${refs["server.imageDigest"]}@${selection.server.imageDigest}`,
      kubeproxyRef: `${refs["server.kubeproxyDigest"]}@${selection.server.kubeproxyDigest}`,
      openApiRef: `${refs["server.openApiDigest"]}@${selection.server.openApiDigest}`,
    },
    agent: {
      ...selection.agent,
      releaseUrl: releases.agent.releaseUrl,
      imageRef: `${refs["agent.imageDigest"]}@${selection.agent.imageDigest}`,
      chartRef: `${refs["agent.chartDigest"]}@${selection.agent.chartDigest}`,
    },
    console: {
      ...selection.console,
      releaseUrl: releases.console.releaseUrl,
      bundleRef: `${refs["console.bundleDigest"]}@${selection.console.bundleDigest}`,
      serverContract: selection.console.serverContractVersion,
      serverContractReleaseUrl: releases.consoleContract.releaseUrl,
      serverContractOpenApiRef: `${refs["console.serverContractOpenApiDigest"]}@${selection.console.serverContractOpenApiDigest}`,
    },
  };
}

export async function resolveCandidate(input, io) {
  const channel = input.channel;
  if (!["rc", "stable"].includes(channel)) throw new Error("channel must be rc or stable");
  let selection;
  let lockHash;
  let bundleRef = input.bundleRef;
  let sourceTag = null;
  let bundle;

  if (channel === "rc") {
    selection = validateLock(input.lock);
    lockHash = sha256(canonicalJson(selection));
    if (bundleRef) {
      if (!SHA.test(bundleRef)) throw new Error("RC bundleRef must be a full bundle commit");
      if (input.bundleTag) {
        const version = parseBundleTag(input.bundleTag);
        if (!version) throw new Error("bundleTag must be an immutable inari-server-vX.Y.Z-rc.N tag");
        const actual = await io.resolveBundleTag(input.bundleTag);
        if (actual !== bundleRef) throw new Error(`${input.bundleTag} resolves to ${actual}, not candidate ${bundleRef}`);
        sourceTag = input.bundleTag;
      }
      bundle = await readBundle(io, bundleRef, channel);
      if (sourceTag && bundle.charts["inari-server"].version !== parseBundleTag(sourceTag)) {
        throw new Error(`${sourceTag} does not match the inari-server chart version at ${bundleRef}`);
      }
    } else {
      if (input.bundleTag) throw new Error("bundleTag requires an explicit bundleRef");
      const scheduled = await selectScheduledBundle(selection, io);
      bundleRef = scheduled.ref;
      sourceTag = scheduled.sourceTag;
      bundle = scheduled.bundle;
    }
  } else {
    if (!bundleRef || !SHA.test(bundleRef)) throw new Error("stable mode requires an explicit bundleRef full commit");
    if (input.bundleTag) throw new Error("stable mode does not accept an RC bundleTag");
    bundle = await readBundle(io, bundleRef, channel);
    selection = await selectionFromVersions({
      server: bundle.charts["inari-server"].appVersion,
      agent: bundle.agentRecommended,
      console: bundle.charts["inari-console"].appVersion,
    }, io);
    lockHash = sha256(canonicalJson(selection));
  }

  if (channel === "rc") {
    for (const [name, chart] of Object.entries(bundle.charts)) {
      if (chart.candidateLockHash !== lockHash) {
        throw new Error(`${name} candidate-lock-hash ${chart.candidateLockHash || "<missing>"} does not match reviewed lock ${lockHash}`);
      }
    }
  }
  checkBundleSelection(bundle, selection, channel);
  const releases = await verifySelection(selection, io);
  const uiPackage = await io.readUiPackage(selection.console.sourceSha);
  if (uiPackage.inariServerSpecVersion !== selection.console.serverContractVersion) {
    throw new Error(
      `console server contract ${uiPackage.inariServerSpecVersion} does not match locked ${selection.console.serverContractVersion}`,
    );
  }

  for (const path of CHART_PATHS) {
    const name = basename(path);
    if (sourceTag) {
      const ref = `ghcr.io/7k-inari/charts/${name}:${bundle.charts[name].version}`;
      bundle.charts[name].chartDigest = await io.resolveDigest(ref);
      bundle.charts[name].chartRef = `${ref}@${bundle.charts[name].chartDigest}`;
    } else {
      bundle.charts[name].packageDigest = await io.packageChart(bundleRef, path);
    }
    bundle.charts[name].contentDigest = await io.packageNormalizedChart(bundleRef, path);
  }

  const evidence = componentEvidence(selection, releases);
  const candidate = {
    schemaVersion: 1,
    resolverVersion: 3,
    channel,
    componentChannel: "stable",
    lockHash,
    runContext: input.runContext || {},
    bundle: {
      sourceSha: bundleRef,
      ...(sourceTag ? { sourceTag } : {}),
      charts: bundle.charts,
    },
    ...evidence,
  };
  // Run coordinates are evidence metadata, not artifact identity. A retry of
  // the same immutable selection must retain its candidate ID across attempts.
  const identity = { ...candidate };
  delete identity.runContext;
  candidate.candidateId = sha256(canonicalJson(identity));
  return candidate;
}

export function candidateMarkdown(candidate) {
  const rows = [
    ["server", candidate.server.version, candidate.server.sourceSha, candidate.server.imageDigest],
    ["kubeproxy", candidate.server.version, candidate.server.sourceSha, candidate.server.kubeproxyDigest],
    ["server OpenAPI", candidate.server.version, candidate.server.sourceSha, candidate.server.openApiDigest],
    ["agent", candidate.agent.version, candidate.agent.sourceSha, candidate.agent.imageDigest],
    ["agent chart", candidate.agent.chartVersion, candidate.agent.sourceSha, candidate.agent.chartDigest],
    ["console", candidate.console.version, candidate.console.sourceSha, candidate.console.bundleDigest],
    ["contract OpenAPI", candidate.console.serverContractVersion, candidate.console.serverContractSourceSha, candidate.console.serverContractOpenApiDigest],
  ];
  return [
    `### ${candidate.channel.toUpperCase()} E2E candidate`,
    "",
    `- **Candidate ID:** \`${candidate.candidateId}\``,
    `- **Lock hash:** \`${candidate.lockHash}\``,
    `- **Component channel:** \`STABLE\` (only bundle charts use the ${candidate.channel.toUpperCase()} channel)`,
    `- **Bundle source:** \`${candidate.bundle.sourceTag || candidate.bundle.sourceSha}\` (\`${candidate.bundle.sourceSha}\`)`,
    `- **UI/server contract:** \`${candidate.console.serverContract}\``,
    "",
    "| Artifact | Version | Source SHA | Digest |",
    "|---|---|---|---|",
    ...rows.map(([name, version, sha, digest]) => `| ${name} | \`${version}\` | \`${sha}\` | \`${digest}\` |`),
    "",
  ].join("\n");
}

export function createCandidateResult(candidate, outcome) {
  if (!["success", "failure", "cancelled"].includes(outcome.conclusion)) {
    throw new Error("candidate result conclusion must be success, failure, or cancelled");
  }
  if (!["success", "failure", "cancelled", "skipped"].includes(outcome.integration)) {
    throw new Error("candidate result integration must be success, failure, cancelled, or skipped");
  }
  if (outcome.conclusion === "success") {
    if (!["success", "skipped"].includes(outcome.integration) || !outcome.argoName || !outcome.argoUid || !outcome.s3Prefix) {
      throw new Error("successful result requires successful/skipped integration and complete Argo evidence");
    }
  }
  const runId = String(outcome.runId || candidate.runContext?.runId || "");
  const runAttempt = String(outcome.runAttempt || candidate.runContext?.runAttempt || "");
  if (!runId || !runAttempt) throw new Error("candidate result requires run ID and attempt");
  return {
    schemaVersion: 1,
    candidateId: candidate.candidateId,
    lockHash: candidate.lockHash,
    headSha: candidate.bundle.sourceSha,
    pullRequest: candidate.runContext?.pullRequest ?? null,
    runId,
    runAttempt,
    conclusion: outcome.conclusion,
    integration: outcome.integration,
    argo: {
      name: outcome.argoName || "",
      uid: outcome.argoUid || "",
      s3Prefix: outcome.s3Prefix || "",
    },
    evidenceHashes: outcome.evidenceHashes || {},
  };
}

export function normalizeChartYaml(text) {
  let replaced = false;
  const lines = text.split("\n").flatMap((line) => {
    if (/^version:/.test(line)) {
      replaced = true;
      return ["version: 0.0.0"];
    }
    // Channel and promotion provenance intentionally differ between an RC and
    // its stable promotion. All functional metadata, including appVersion,
    // dependencies, values, and templates, remains part of the package hash.
    if (/^\s+inari\.io\/(release-channel|promotion[^:]*|promoted-from[^:]*):/.test(line)) return [];
    return [line];
  });
  if (!replaced) throw new Error("Chart.yaml: missing version");
  return lines.join("\n");
}

function makeIo(bundleRoot) {
  const run = async (command, args) => {
    const { stdout } = await execFile(command, args, { maxBuffer: 16 * 1024 * 1024 });
    return stdout.trim();
  };
  const resolveSourceTag = async (repository, tag) => {
    const output = await run("git", ["ls-remote", "--exit-code", repository, `refs/tags/${tag}`, `refs/tags/${tag}^{}`]);
    const lines = output.split("\n").filter(Boolean).map((line) => line.split(/\s+/));
    const dereferenced = lines.find((line) => line[1] === `refs/tags/${tag}^{}`);
    const selected = dereferenced || lines.find((line) => line[1] === `refs/tags/${tag}`);
    if (!selected || !SHA.test(selected[0])) throw new Error(`tag ${tag} did not resolve to a commit`);
    return selected[0];
  };
  const packageChart = async (ref, path, normalize) => {
    const directory = await mkdtemp(join(tmpdir(), "inari-rc-chart-"));
    try {
      // Archive the selected commit instead of hashing a mutable working tree.
      // This also lets a scheduled run normalize an older published RC tag.
      const archive = join(directory, "source.tar");
      await run("git", ["-C", bundleRoot, "archive", "--format=tar", `--output=${archive}`, ref, path]);
      await run("tar", ["-xf", archive, "-C", directory]);
      const chartDirectory = join(directory, path);
      if (normalize) {
        const chartYaml = join(chartDirectory, "Chart.yaml");
        await writeFile(chartYaml, normalizeChartYaml(await readFile(chartYaml, "utf8")));
        await rm(join(chartDirectory, "CHANGELOG.md"), { force: true });
      }
      // Match the real publisher before hashing either package. Dependencies
      // are functional content and therefore remain in the normalized digest.
      await run("helm", ["dependency", "build", chartDirectory]);
      const packages = join(directory, "packages");
      await mkdir(packages);
      await run("helm", ["package", chartDirectory, "--destination", packages]);
      const files = await readdir(packages);
      if (files.length !== 1 || !files[0].endsWith(".tgz")) throw new Error(`unexpected Helm package output for ${path}`);
      const hash = createHash("sha256");
      await new Promise((resolveHash, reject) => {
        const stream = createReadStream(join(packages, files[0]));
        stream.on("data", (chunk) => hash.update(chunk));
        stream.on("error", reject);
        stream.on("end", resolveHash);
      });
      return `sha256:${hash.digest("hex")}`;
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  };
  return {
    resolveSourceTag,
    async resolveStableRelease(repository, tag) {
      const url = new URL(repository);
      const [owner, repo] = url.pathname.replace(/^\//, "").replace(/\.git$/, "").split("/");
      const release = JSON.parse(await run("gh", ["api", `repos/${owner}/${repo}/releases/tags/${tag}`]));
      return {
        draft: release.draft,
        prerelease: release.prerelease,
        sourceSha: await resolveSourceTag(repository, tag),
        releaseUrl: release.html_url,
      };
    },
    async resolveDigest(ref) {
      const digest = await run("oras", ["resolve", ref]);
      if (!DIGEST.test(digest)) throw new Error(`ORAS returned invalid digest for ${ref}`);
      return digest;
    },
    async readBundle(ref, path) {
      return run("git", ["-C", bundleRoot, "show", `${ref}:${path}`]);
    },
    async readUiPackage(sha) {
      const directory = await mkdtemp(join(tmpdir(), "inari-rc-ui-"));
      try {
        await run("git", ["clone", "--quiet", "--filter=blob:none", "--no-checkout", REPOSITORIES.console, directory]);
        const text = await run("git", ["-C", directory, "show", `${sha}:package.json`]);
        return JSON.parse(text);
      } finally {
        await rm(directory, { recursive: true, force: true });
      }
    },
    async readAgentChart(ref) {
      const directory = await mkdtemp(join(tmpdir(), "inari-rc-agent-chart-"));
      try {
        await run("oras", ["pull", ref, "--output", directory]);
        const files = (await readdir(directory)).filter((file) => file.endsWith(".tgz"));
        if (files.length !== 1) throw new Error(`expected one chart package in ${ref}`);
        const text = await run("helm", ["show", "chart", join(directory, files[0])]);
        return {
          version: scalar(text, "version", ref),
          appVersion: scalar(text, "appVersion", ref),
        };
      } finally {
        await rm(directory, { recursive: true, force: true });
      }
    },
    async packageChart(ref, path) {
      return packageChart(ref, path, false);
    },
    async packageNormalizedChart(ref, path) {
      return packageChart(ref, path, true);
    },
    async listBundleTags() {
      const output = await run("git", ["-C", bundleRoot, "tag", "--list", "inari-server-v*-rc.*"]);
      return output ? output.split("\n") : [];
    },
    async resolveBundleTag(tag) {
      return run("git", ["-C", bundleRoot, "rev-parse", `${tag}^{commit}`]);
    },
  };
}

export async function updateChartAnnotations(bundleRoot, annotations) {
  // Channel and lock-hash annotations are reviewed chart metadata, not version
  // overrides. Besides making the artifact self-describing, these tracked
  // changes let release-please generate grouped proposals when only the RC
  // channel or reviewed stable-component lock changes.
  for (const path of CHART_PATHS) {
    const file = join(bundleRoot, path, "Chart.yaml");
    const lines = (await readFile(file, "utf8")).split("\n");
    if (lines.at(-1) === "") lines.pop();
    let start = lines.findIndex((line) => line === "annotations:");
    if (start < 0) {
      lines.push("", "annotations:");
      start = lines.length - 1;
    }
    let end = start + 1;
    while (end < lines.length && (!lines[end] || /^\s/.test(lines[end]))) end += 1;
    for (const [key, value] of Object.entries(annotations)) {
      const escapedKey = key.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      const pattern = new RegExp(`^\\s+${escapedKey}:`);
      let found = -1;
      for (let index = start + 1; index < end; index += 1) {
        if (pattern.test(lines[index])) { found = index; break; }
      }
      if (found >= 0) lines[found] = `  ${key}: "${value}"`;
      else {
        lines.splice(end, 0, `  ${key}: "${value}"`);
        end += 1;
      }
    }
    await writeFile(file, `${lines.join("\n")}\n`);
  }
}

function parseArgs(argv) {
  const result = { _: [] };
  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (!arg.startsWith("--")) result._.push(arg);
    else {
      const key = arg.slice(2);
      const value = argv[index + 1];
      if (!value || value.startsWith("--")) throw new Error(`--${key} requires a value`);
      result[key] = value;
      index += 1;
    }
  }
  return result;
}

async function main() {
  const [command, ...rest] = process.argv.slice(2);
  const args = parseArgs(rest);
  const bundleRoot = resolve(args["bundle-root"] || dirname(dirname(fileURLToPath(import.meta.url))));
  const io = makeIo(bundleRoot);
  if (command === "lock") {
    const selection = await selectionFromVersions({
      server: args.server,
      agent: args.agent,
      console: args.console,
    }, io);
    const output = args.output || "rc-candidate.lock.json";
    const lockHash = sha256(canonicalJson(selection));
    await writeFile(output, `${canonicalJson(selection)}\n`);
    await updateChartAnnotations(bundleRoot, { "inari.io/candidate-lock-hash": lockHash });
    console.log(`wrote reviewed stable-component selection for a bundle RC to ${output}`);
    console.log(`updated chart candidate-lock-hash annotations to ${lockHash}`);
    return;
  }
  if (command === "channel") {
    const channel = args.channel || args._[0];
    if (!["rc", "stable"].includes(channel)) throw new Error("channel requires --channel rc or --channel stable");
    await updateChartAnnotations(bundleRoot, {
      "inari.io/release-channel": channel,
      ...(channel === "stable" ? { "inari.io/candidate-lock-hash": "" } : {}),
    });
    console.log(`set bundle chart release-channel annotations to ${channel}; release-please owns all versions`);
    return;
  }
  if (command !== "resolve") throw new Error("usage: rc-candidate.sh {lock|channel|resolve} [options]");
  const channel = args.channel || "rc";
  const lock = channel === "rc" ? JSON.parse(await readFile(args.lock || "rc-candidate.lock.json", "utf8")) : undefined;
  const candidate = await resolveCandidate({
    channel,
    lock,
    bundleRef: args["bundle-ref"],
    bundleTag: args["bundle-tag"],
    runContext: {
      ...(process.env.GITHUB_RUN_ID ? { runId: process.env.GITHUB_RUN_ID } : {}),
      ...(process.env.GITHUB_RUN_ATTEMPT ? { runAttempt: process.env.GITHUB_RUN_ATTEMPT } : {}),
      ...(process.env.GITHUB_PR_NUMBER ? { pullRequest: Number(process.env.GITHUB_PR_NUMBER) } : {}),
    },
  }, io);
  const output = args.output || `${channel}-candidate.json`;
  await writeFile(output, `${canonicalJson(candidate)}\n`);
  if (args.summary) await writeFile(args.summary, candidateMarkdown(candidate));
  console.log(`candidate-id=${candidate.candidateId}`);
  console.log(`candidate-file=${output}`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((error) => {
    console.error(`rc-candidate: ${error.message}`);
    process.exitCode = 1;
  });
}
