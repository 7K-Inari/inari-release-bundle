#!/usr/bin/env node
import { execFile as execFileCallback } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { createReadStream } from "node:fs";
import { copyFile, mkdir, mkdtemp, readFile, readdir, rename, rm, utimes, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, dirname, join, posix, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { promisify } from "node:util";
import { gunzipSync, gzipSync } from "node:zlib";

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

// Temporary git clones can still have settling filesystem entries during
// cleanup. Keep the retry policy in one testable seam.
export async function removeTempTree(path, remove = rm) {
  await remove(path, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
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
    const channelAnnotation = optionalSectionScalar(text, "annotations", "inari.io/release-channel", chartPath);
    const releaseChannel = channelAnnotation || (channel === "stable" ? "stable" : "<missing>");
    if (releaseChannel !== channel) {
      throw new Error(`${chartPath}: release-channel ${releaseChannel} does not match ${channel}`);
    }
    charts[name] = {
      version,
      appVersion: scalar(text, "appVersion", chartPath),
      releaseChannel,
      releaseChannelExplicit: channelAnnotation !== null,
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

async function verifyConsoleContract(selection, io) {
  try {
    await io.verifyConsoleContract(selection.console);
  } catch (error) {
    throw new Error(`console server contract snapshot verification failed: ${error.message}`);
  }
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
  await verifyConsoleContract(selection, io);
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

function assertCandidateIdentity(candidate) {
  if (!candidate || candidate.channel !== "rc" || candidate.componentChannel !== "stable" || candidate.resolverVersion !== 3) {
    throw new Error("green evidence is not a resolver-v3 RC candidate with stable components");
  }
  const identity = { ...candidate };
  delete identity.candidateId;
  delete identity.runContext;
  if (sha256(canonicalJson(identity)) !== candidate.candidateId) {
    throw new Error("candidate artifact identity hash does not match its immutable contents");
  }
}

async function loadGreenEvidence(input, expectedLockHash, io) {
  const runId = String(input.runId);
  const runAttempt = String(input.runAttempt);
  const run = await io.readWorkflowRun(runId, runAttempt);
  if (run.event !== "pull_request" || run.conclusion !== "success" || run.workflowPath !== ".github/workflows/release-e2e.yaml") {
    throw new Error("promotion source must be a successful pull_request release-e2e run");
  }
  if (run.headSha !== input.bundleRef || !run.pullRequests.includes(input.pullRequest)) {
    throw new Error("promotion source run does not match the RC head and pull request");
  }
  const candidateArtifactName = `rc-candidate-${runId}-${runAttempt}`;
  const resultArtifactName = `rc-candidate-result-${runId}-${runAttempt}`;
  const candidateArtifact = await io.readRunArtifact(runId, candidateArtifactName, "candidate.json");
  const resultArtifact = await io.readRunArtifact(runId, resultArtifactName, "candidate-result.json");
  const candidate = JSON.parse(candidateArtifact.text);
  const result = JSON.parse(resultArtifact.text);
  assertCandidateIdentity(candidate);
  if (candidate.bundle.sourceSha !== input.bundleRef || candidate.lockHash !== expectedLockHash) {
    throw new Error("candidate artifact head or lock does not match the promotion request");
  }
  if (String(candidate.runContext?.runId) !== runId
    || String(candidate.runContext?.runAttempt) !== runAttempt
    || candidate.runContext?.pullRequest !== input.pullRequest) {
    throw new Error("candidate artifact run or pull request identity is mismatched");
  }
  if (result.schemaVersion !== 1 || result.conclusion !== "success" || result.integration !== "success"
    || result.candidateId !== candidate.candidateId || result.lockHash !== candidate.lockHash
    || result.headSha !== candidate.bundle.sourceSha || String(result.runId) !== runId
    || String(result.runAttempt) !== runAttempt || result.pullRequest !== input.pullRequest) {
    throw new Error("candidate result is not a successful exact-head release gate");
  }
  if (!result.argo?.name || !SHA.test(result.argo.uid) && !/^[A-Za-z0-9-]+$/.test(result.argo.uid || "")
    || result.argo.s3Prefix !== `e2e/${result.argo.uid}/`) {
    throw new Error("candidate result has missing or inconsistent Argo/S3 evidence");
  }
  return {
    run,
    candidate,
    result,
    candidateArtifact: { name: candidateArtifactName, sha256: candidateArtifact.sha256 },
    resultArtifact: { name: resultArtifactName, sha256: resultArtifact.sha256 },
  };
}

async function requireCurrentMain(candidate, io) {
  const mainRef = await io.readMainRef();
  if (!SHA.test(mainRef)) throw new Error("current main did not resolve to a full commit");
  const mainLock = JSON.parse(await io.readBundle(mainRef, "rc-candidate.lock.json"));
  if (sha256(canonicalJson(mainLock)) !== candidate.lockHash) {
    throw new Error("current main component lock differs from the green RC");
  }
  for (const path of CHART_PATHS) {
    const name = basename(path);
    const digest = await io.packageNormalizedChart(mainRef, path);
    if (digest !== candidate.bundle.charts[name]?.contentDigest) {
      throw new Error(`current main functional chart content differs for ${name}`);
    }
  }
}

async function buildPromotionReceipt(input, expectedLockHash, io) {
  const green = await loadGreenEvidence(input, expectedLockHash, io);
  await requireCurrentMain(green.candidate, io);
  const charts = {};
  for (const path of CHART_PATHS) {
    const name = basename(path);
    const chart = green.candidate.bundle.charts[name];
    const match = chart?.version?.match(RC);
    if (!match) throw new Error(`green RC chart ${name} has invalid version ${chart?.version}`);
    charts[name] = {
      version: chart.version,
      stableVersion: `${match[1]}.${match[2]}.${match[3]}`,
      contentDigest: chart.contentDigest,
      ...(chart.chartDigest ? { chartDigest: chart.chartDigest } : {}),
    };
  }
  const receipt = {
    schemaVersion: 1,
    sourceCandidateId: green.candidate.candidateId,
    lockHash: green.candidate.lockHash,
    rcPullRequest: input.pullRequest,
    rcHeadSha: input.bundleRef,
    run: {
      id: String(input.runId),
      attempt: String(input.runAttempt),
      candidateArtifact: green.candidateArtifact,
      resultArtifact: green.resultArtifact,
    },
    rcCharts: charts,
    argo: green.result.argo,
    ...(green.candidate.bundle.sourceTag ? { sourceTag: green.candidate.bundle.sourceTag } : {}),
  };
  return { receipt: { ...receipt, receiptHash: sha256(canonicalJson(receipt)) }, green };
}

async function requireCurrentRcPullRequest(pullRequestNumber, expectedHead, io) {
  const pullRequest = await io.readPullRequest(pullRequestNumber);
  if (pullRequest.headSha !== expectedHead || (pullRequest.state !== "open" && !pullRequest.merged)) {
    throw new Error("promotion source RC pull request is no longer open at the green head");
  }
}

export async function createPromotionReceipt(input, io) {
  validateLock(input.lock);
  if (!Number.isInteger(input.pullRequest) || input.pullRequest < 1) throw new Error("promotion requires a pull request number");
  if (!SHA.test(input.bundleRef)) throw new Error("promotion requires the full RC head commit");
  const lockHash = sha256(canonicalJson(input.lock));
  await requireCurrentRcPullRequest(input.pullRequest, input.bundleRef, io);
  const { receipt } = await buildPromotionReceipt(input, lockHash, io);
  return receipt;
}

export async function verifyPromotionReceipt(receipt, io) {
  if (receipt?.schemaVersion !== 1 || !DIGEST.test(receipt.receiptHash || "")) {
    throw new Error("invalid promotion receipt schema or hash");
  }
  await requireCurrentRcPullRequest(receipt.rcPullRequest, receipt.rcHeadSha, io);
  const { receipt: expected, green } = await buildPromotionReceipt({
    pullRequest: receipt.rcPullRequest,
    bundleRef: receipt.rcHeadSha,
    runId: receipt.run?.id,
    runAttempt: receipt.run?.attempt,
  }, receipt.lockHash, io);
  if (canonicalJson(receipt) !== canonicalJson(expected)) {
    throw new Error("promotion receipt does not match the verified green evidence and current main");
  }
  return green;
}

export async function resolveCandidate(input, io) {
  const channel = input.channel;
  if (!["rc", "stable"].includes(channel)) throw new Error("channel must be rc or stable");
  let selection;
  let lockHash;
  let bundleRef = input.bundleRef;
  let sourceTag = null;
  let bundle;
  const promotion = channel === "stable" && input.promotionReceipt !== undefined;
  if (channel === "rc" && input.promotionReceipt !== undefined) {
    throw new Error("RC resolution cannot carry a stable promotion receipt");
  }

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
    if (promotion) {
      selection = validateLock(input.lock);
      lockHash = sha256(canonicalJson(selection));
      if (lockHash !== input.promotionReceipt.lockHash) {
        throw new Error("stable promotion lock does not match the green RC receipt");
      }
      await verifyPromotionReceipt(input.promotionReceipt, io);
    } else {
      selection = await selectionFromVersions({
        server: bundle.charts["inari-server"].appVersion,
        agent: bundle.agentRecommended,
        console: bundle.charts["inari-console"].appVersion,
      }, io);
      lockHash = sha256(canonicalJson(selection));
    }
  }

  if (channel === "rc") {
    for (const [name, chart] of Object.entries(bundle.charts)) {
      if (chart.candidateLockHash !== lockHash) {
        throw new Error(`${name} candidate-lock-hash ${chart.candidateLockHash || "<missing>"} does not match reviewed lock ${lockHash}`);
      }
    }
  } else if (promotion) {
    for (const [name, chart] of Object.entries(bundle.charts)) {
      const expected = input.promotionReceipt.rcCharts[name];
      if (!chart.releaseChannelExplicit || chart.candidateLockHash !== lockHash) {
        throw new Error(`${name} stable promotion must preserve explicit channel and reviewed lock provenance`);
      }
      if (!expected || chart.version !== expected.stableVersion) {
        throw new Error(`${name} stable base ${chart.version} is not exact RC suffix removal from ${expected?.stableVersion}`);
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
  await verifyConsoleContract(selection, io);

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
    if (promotion && bundle.charts[name].contentDigest !== input.promotionReceipt.rcCharts[name].contentDigest) {
      throw new Error(`${name} functional chart content differs from the green RC promotion receipt`);
    }
  }

  const evidence = componentEvidence(selection, releases);
  const candidate = {
    schemaVersion: 1,
    resolverVersion: 3,
    channel,
    componentChannel: "stable",
    lockHash,
    ...(promotion ? {
      promotedFrom: {
        candidateId: input.promotionReceipt.sourceCandidateId,
        receiptHash: input.promotionReceipt.receiptHash,
      },
    } : {}),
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

const MANUAL_WORKFLOW_PREFIX = "7K-Inari/inari-release-bundle/.github/workflows/e2e-manual.yaml@";
const DEBUG_TAG = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;
const DEBUG_VERSION = /^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$/;
const DEBUG_SOURCE_TAG = /^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$/;
const DEBUG_SCHEMA = {
  server: {
    required: ["version", "sourceSha", "imageRef", "kubeproxyRef", "openApiRef"],
    optional: ["sourceTag"],
  },
  agent: {
    required: ["version", "sourceSha", "chartVersion", "imageRef", "chartRef"],
    optional: ["sourceTag"],
  },
  console: {
    required: ["version", "sourceSha", "imageRef", "serverContractVersion", "serverContractSourceSha", "serverContractOpenApiRef"],
    optional: ["sourceTag", "serverContractSourceTag"],
  },
};
const DEBUG_ARTIFACT_REPOSITORIES = {
  server: {
    imageRef: "ghcr.io/7k-inari/inari-server",
    kubeproxyRef: "ghcr.io/7k-inari/inari-kubeproxy",
    openApiRef: "ghcr.io/7k-inari/inari-server-openapi",
  },
  agent: {
    imageRef: "ghcr.io/7k-inari/inari-agent",
    chartRef: "ghcr.io/7k-inari/charts/inari-agent",
  },
  console: {
    imageRef: "ghcr.io/7k-inari/inari-ui-bundle",
    serverContractOpenApiRef: "ghcr.io/7k-inari/inari-server-openapi",
  },
};

function debugString(value, field, maximum = 1024) {
  if (typeof value !== "string" || !value.trim() || value.length > maximum) {
    throw new Error(`${field} must be a non-empty string of at most ${maximum} characters`);
  }
  return value;
}

function parseDebugRef(value, field, repository) {
  const ref = debugString(value, field);
  const prefix = `${repository}:`;
  const separator = ref.lastIndexOf("@");
  if (!ref.startsWith(prefix) || separator < prefix.length) {
    throw new Error(`${field} must use ${repository}:TAG@sha256:DIGEST`);
  }
  const tag = ref.slice(prefix.length, separator);
  const digest = ref.slice(separator + 1);
  if (!DEBUG_TAG.test(tag) || tag === "latest" || !DIGEST.test(digest)) {
    throw new Error(`${field} must use an explicit non-latest tag and sha256 digest`);
  }
  return { ref, repository, tag, digest };
}

export function verifyArtifactMetadata({ ref, manifest, config = {}, sourceRepository, sourceSha }) {
  const metadata = [
    manifest?.annotations || {},
    config?.annotations || {},
    config?.config?.Labels || {},
  ];
  const revisions = [...new Set(metadata.map((entry) => entry["org.opencontainers.image.revision"]).filter((value) => typeof value === "string" && value))];
  if (revisions.length !== 1 || revisions[0] !== sourceSha) {
    throw new Error(
      `${ref} has no OCI revision ${sourceSha}; the component publisher must supply an exact source revision or accepted signed provenance`,
    );
  }
  const normalizeSource = (value) => value.replace(/\.git$/, "").replace(/\/$/, "").toLowerCase();
  const sources = metadata.map((entry) => entry["org.opencontainers.image.source"]).filter((value) => typeof value === "string" && value);
  if (sources.some((value) => normalizeSource(value) !== normalizeSource(sourceRepository))) {
    throw new Error(`${ref} OCI source metadata does not match ${sourceRepository}`);
  }
  return true;
}

function parseDebugOverride(raw, name) {
  if (raw === undefined || raw === "") return null;
  const text = debugString(raw, `${name} override`, 16384);
  let value;
  try {
    value = JSON.parse(text);
  } catch {
    throw new Error(`${name} override must be valid JSON`);
  }
  if (!value || Array.isArray(value) || typeof value !== "object") {
    throw new Error(`${name} override must be a JSON object`);
  }
  const schema = DEBUG_SCHEMA[name];
  const allowed = new Set([...schema.required, ...schema.optional]);
  for (const key of Object.keys(value)) {
    if (!allowed.has(key)) throw new Error(`${name} override has unknown field ${key}`);
  }
  for (const key of schema.required) debugString(value[key], `${name}.${key}`);
  for (const key of schema.optional) {
    if (Object.hasOwn(value, key)) debugString(value[key], `${name}.${key}`, 128);
  }
  for (const key of Object.keys(value).filter((key) => key === "version" || key === "chartVersion" || key === "serverContractVersion")) {
    if (!DEBUG_VERSION.test(value[key])) throw new Error(`${name}.${key} must be a bounded temporary display version`);
  }
  for (const key of Object.keys(value).filter((key) => key === "sourceSha" || key === "serverContractSourceSha")) {
    if (!SHA.test(value[key])) throw new Error(`${name}.${key} must be a full lowercase commit`);
  }
  for (const key of schema.optional) {
    if (Object.hasOwn(value, key) && !DEBUG_SOURCE_TAG.test(value[key])) {
      throw new Error(`${name}.${key} must be a bounded source tag`);
    }
  }
  if (name === "agent" && value.version !== value.chartVersion) {
    throw new Error("agent chartVersion must exactly match agent version for debug parity");
  }
  return value;
}

function parseManualOverrides(input) {
  return Object.fromEntries(
    ["server", "agent", "console"]
      .map((name) => [name, parseDebugOverride(input[`${name}Override`], name)])
      .filter(([, value]) => value !== null),
  );
}

export function parseManualOverrideBundle(raw) {
  if (raw === undefined || raw === "") return {};
  const text = debugString(raw, "debug overrides", 49152);
  let value;
  try {
    value = JSON.parse(text);
  } catch {
    throw new Error("debug overrides must be valid JSON");
  }
  if (!value || Array.isArray(value) || typeof value !== "object") {
    throw new Error("debug overrides must be a JSON object with server/agent/console groups");
  }
  for (const key of Object.keys(value)) {
    if (!["server", "agent", "console"].includes(key)) throw new Error(`debug overrides has unknown component ${key}`);
  }
  const result = {};
  for (const name of ["server", "agent", "console"]) {
    if (Object.hasOwn(value, name)) result[`${name}Override`] = canonicalJson(parseDebugOverride(JSON.stringify(value[name]), name));
  }
  return result;
}

function manualReason(value) {
  if (value === undefined || value === "") return "";
  if (typeof value !== "string" || value.length > 500 || !value.trim() || /[\u0000-\u001f\u007f]/.test(value)) {
    throw new Error("debug reason must be one non-empty bounded line of at most 500 characters");
  }
  return value;
}

async function verifyDebugSourceTag(component, name, repository, io, field = "sourceTag") {
  if (!component[field]) return;
  const actual = await io.resolveSourceTag(repository, component[field]);
  if (actual !== component.sourceSha) {
    throw new Error(`${name}.${field} resolves to ${actual}, not the supplied source commit`);
  }
}

async function verifyDebugArtifact(reference, field, sourceRepository, sourceSha, io) {
  const tagRef = `${reference.repository}:${reference.tag}`;
  let actual;
  try {
    actual = await io.resolveDigest(tagRef);
  } catch (error) {
    throw new Error(`${field} tag ${tagRef} cannot be resolved: ${error.message}`);
  }
  if (actual !== reference.digest) {
    throw new Error(`${field} tag ${tagRef} resolves to ${actual}, not supplied ${reference.digest}`);
  }
  await io.verifyArtifactSource({
    ref: reference.ref,
    repository: reference.repository,
    sourceRepository,
    sourceSha,
  });
}

async function applyServerDebug(component, io) {
  await verifyDebugSourceTag(component, "server", REPOSITORIES.server, io);
  const refs = Object.fromEntries(Object.entries(DEBUG_ARTIFACT_REPOSITORIES.server).map(([field, repository]) => [
    field,
    parseDebugRef(component[field], `server.${field}`, repository),
  ]));
  for (const [field, reference] of Object.entries(refs)) {
    await verifyDebugArtifact(reference, `server.${field}`, REPOSITORIES.server, component.sourceSha, io);
  }
  return {
    version: component.version,
    sourceSha: component.sourceSha,
    ...(component.sourceTag ? { sourceTag: component.sourceTag } : {}),
    imageDigest: refs.imageRef.digest,
    kubeproxyDigest: refs.kubeproxyRef.digest,
    openApiDigest: refs.openApiRef.digest,
    imageRef: refs.imageRef.ref,
    kubeproxyRef: refs.kubeproxyRef.ref,
    openApiRef: refs.openApiRef.ref,
  };
}

async function applyAgentDebug(component, io) {
  await verifyDebugSourceTag(component, "agent", REPOSITORIES.agent, io);
  const image = parseDebugRef(component.imageRef, "agent.imageRef", DEBUG_ARTIFACT_REPOSITORIES.agent.imageRef);
  const chart = parseDebugRef(component.chartRef, "agent.chartRef", DEBUG_ARTIFACT_REPOSITORIES.agent.chartRef);
  await verifyDebugArtifact(image, "agent.imageRef", REPOSITORIES.agent, component.sourceSha, io);
  await verifyDebugArtifact(chart, "agent.chartRef", REPOSITORIES.agent, component.sourceSha, io);
  const metadata = await io.readAgentChart(chart.ref);
  if (metadata.version !== component.chartVersion) {
    throw new Error(`agent chart version ${metadata.version} does not match ${component.chartVersion}`);
  }
  if (metadata.appVersion !== image.tag) {
    throw new Error(`agent chart appVersion ${metadata.appVersion} does not match image tag ${image.tag}`);
  }
  return {
    version: component.version,
    sourceSha: component.sourceSha,
    ...(component.sourceTag ? { sourceTag: component.sourceTag } : {}),
    chartVersion: component.chartVersion,
    imageDigest: image.digest,
    chartDigest: chart.digest,
    imageRef: image.ref,
    chartRef: chart.ref,
  };
}

async function applyConsoleDebug(component, io) {
  await verifyDebugSourceTag(component, "console", REPOSITORIES.console, io);
  const contractComponent = { ...component, sourceSha: component.serverContractSourceSha };
  await verifyDebugSourceTag(contractComponent, "console contract", REPOSITORIES.server, io, "serverContractSourceTag");
  const image = parseDebugRef(component.imageRef, "console.imageRef", DEBUG_ARTIFACT_REPOSITORIES.console.imageRef);
  const contract = parseDebugRef(
    component.serverContractOpenApiRef,
    "console.serverContractOpenApiRef",
    DEBUG_ARTIFACT_REPOSITORIES.console.serverContractOpenApiRef,
  );
  await verifyDebugArtifact(image, "console.imageRef", REPOSITORIES.console, component.sourceSha, io);
  await verifyDebugArtifact(
    contract,
    "console.serverContractOpenApiRef",
    REPOSITORIES.server,
    component.serverContractSourceSha,
    io,
  );
  const uiPackage = await io.readUiPackage(component.sourceSha);
  if (uiPackage.inariServerSpecVersion !== component.serverContractVersion) {
    throw new Error(
      `console server contract ${uiPackage.inariServerSpecVersion} does not match debug ${component.serverContractVersion}`,
    );
  }
  await verifyConsoleContract({
    console: {
      sourceSha: component.sourceSha,
      serverContractOpenApiDigest: contract.digest,
    },
  }, io);
  return {
    version: component.version,
    sourceSha: component.sourceSha,
    ...(component.sourceTag ? { sourceTag: component.sourceTag } : {}),
    bundleDigest: image.digest,
    bundleRef: image.ref,
    serverContract: component.serverContractVersion,
    serverContractVersion: component.serverContractVersion,
    serverContractSourceSha: component.serverContractSourceSha,
    ...(component.serverContractSourceTag ? { serverContractSourceTag: component.serverContractSourceTag } : {}),
    serverContractOpenApiDigest: contract.digest,
    serverContractOpenApiRef: contract.ref,
  };
}

export async function resolveManualCandidate(input, io) {
  if (input.cosignVerify !== true) throw new Error("manual candidates require cosign-verify=true");
  if (input.event !== "workflow_dispatch") throw new Error("manual candidates require workflow_dispatch");
  if (typeof input.workflowRef !== "string" || !input.workflowRef.startsWith(MANUAL_WORKFLOW_PREFIX)) {
    throw new Error("manual candidates require the dedicated e2e-manual caller");
  }
  if (input.controlRef !== "refs/heads/main") throw new Error("manual resolver control must be on refs/heads/main");
  if (!SHA.test(input.controlSha || "")) throw new Error("manual resolver control SHA must be a full lowercase commit");
  if (!["smoke", "nightly"].includes(input.mode)) throw new Error("manual mode must be smoke or nightly");
  if (!["rc", "stable"].includes(input.channel)) throw new Error("manual channel must be rc or stable");
  if (input.channel === "stable" && input.mode === "nightly") throw new Error("stable+nightly is invalid");
  if (typeof input.includeQuarantined !== "boolean") throw new Error("manual include-quarantined must be boolean");
  if (input.mode === "smoke" && input.includeQuarantined) throw new Error("smoke never enables quarantined tests");
  if (!SHA.test(input.bundleRef || "")) throw new Error("manual bundle-ref must be a full bundle commit");
  if (input.promotionReceipt !== undefined) throw new Error("manual candidates cannot use stable promotion evidence");

  const bundled = parseManualOverrideBundle(input.overrideBundle);
  if (Object.keys(bundled).length > 0 && ["server", "agent", "console"].some((name) => {
    const raw = input[`${name}Override`];
    return raw !== undefined && raw !== "";
  })) {
    throw new Error("grouped debug-overrides cannot be mixed with individual component inputs");
  }
  const overrides = parseManualOverrides({ ...input, ...bundled });
  const names = Object.keys(overrides).sort();
  const reason = manualReason(input.debugReason);
  if (names.length > 0 && !reason) throw new Error("debug reason is required with component overrides");
  const runContext = {
    ...(input.runContext || {}),
    manual: true,
    event: input.event,
    workflowRef: input.workflowRef,
    mode: input.mode,
    includeQuarantined: input.includeQuarantined,
    resolverControlSha: input.controlSha,
    resolverControlRef: input.controlRef,
    ...(reason ? { debugReason: reason } : {}),
  };
  const base = await resolveCandidate({
    channel: input.channel,
    lock: input.lock,
    bundleRef: input.bundleRef,
    bundleTag: input.bundleTag,
    runContext,
  }, io);
  if (names.length === 0) return base;

  const candidate = { ...base, componentChannel: "debug" };
  for (const name of names) {
    if (name === "server") candidate.server = await applyServerDebug(overrides.server, io);
    if (name === "agent") candidate.agent = await applyAgentDebug(overrides.agent, io);
    if (name === "console") candidate.console = await applyConsoleDebug(overrides.console, io);
  }
  candidate.debug = {
    schemaVersion: 1,
    baseCandidateId: base.candidateId,
    overriddenComponents: names,
    resolverControlSha: input.controlSha,
  };
  delete candidate.candidateId;
  const identity = { ...candidate };
  delete identity.runContext;
  candidate.candidateId = sha256(canonicalJson(identity));
  return candidate;
}

export function candidateMarkdown(candidate) {
  if (candidate.componentChannel === "debug") {
    const rows = [
      ["server", candidate.server.version, candidate.server.sourceSha, candidate.server.imageRef],
      ["kubeproxy", candidate.server.version, candidate.server.sourceSha, candidate.server.kubeproxyRef],
      ["server OpenAPI", candidate.server.version, candidate.server.sourceSha, candidate.server.openApiRef],
      ["agent", candidate.agent.version, candidate.agent.sourceSha, candidate.agent.imageRef],
      ["agent chart", candidate.agent.chartVersion, candidate.agent.sourceSha, candidate.agent.chartRef],
      ["console", candidate.console.version, candidate.console.sourceSha, candidate.console.bundleRef],
      ["contract OpenAPI", candidate.console.serverContractVersion, candidate.console.serverContractSourceSha, candidate.console.serverContractOpenApiRef],
    ];
    return [
      "### DEBUG E2E candidate — NON-RELEASE / NON-GATING",
      "",
      `- **Candidate ID:** \`${candidate.candidateId}\``,
      `- **Base candidate ID:** \`${candidate.debug.baseCandidateId}\``,
      `- **Lock hash (unchanged base lock):** \`${candidate.lockHash}\``,
      `- **Overridden components:** ${candidate.debug.overriddenComponents.map((name) => `\`${name}\``).join(", ")}`,
      `- **Resolver control SHA:** \`${candidate.debug.resolverControlSha}\``,
      `- **Bundle source:** \`${candidate.bundle.sourceTag || candidate.bundle.sourceSha}\` (\`${candidate.bundle.sourceSha}\`)`,
      `- **UI/server contract:** \`${candidate.console.serverContract}\``,
      ...(candidate.runContext?.debugReason ? [`- **Human reason:** ${JSON.stringify(candidate.runContext.debugReason)}`] : []),
      "- **Release, promotion, M0, scheduled-nightly, load, chaos, and restore credit:** NONE",
      "",
      "| Artifact | Version | Source SHA | Immutable reference |",
      "|---|---|---|---|",
      ...rows.map(([name, version, sha, ref]) => `| ${name} | \`${version}\` | \`${sha}\` | \`${ref}\` |`),
      "",
    ].join("\n");
  }
  const manual = candidate.runContext?.manual === true;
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
    `### ${candidate.channel.toUpperCase()} ${manual ? "MANUAL " : ""}E2E candidate${manual ? " — NON-RELEASE / NON-GATING" : ""}`,
    "",
    `- **Candidate ID:** \`${candidate.candidateId}\``,
    ...(manual ? ["- **Release, promotion, M0, scheduled-nightly, load, chaos, and restore credit:** NONE"] : []),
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
    ...(candidate.componentChannel === "debug" ? {
      componentChannel: "debug",
      debug: candidate.debug,
    } : {}),
    ...(candidate.runContext?.manual === true ? { manual: true, releaseCredit: false } : {}),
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

export function normalizeChartLock(text) {
  let replaced = 0;
  const lines = text.split("\n").map((line) => {
    if (!/^generated:/.test(line)) return line;
    replaced += 1;
    return 'generated: "1970-01-01T00:00:00Z"';
  });
  if (replaced !== 1) throw new Error("Chart.lock: expected exactly one generated timestamp");
  return lines.join("\n");
}

function archiveString(bytes) {
  const end = bytes.indexOf(0);
  return bytes.subarray(0, end < 0 ? bytes.length : end).toString("utf8");
}

function archiveNumber(bytes) {
  if (bytes.length > 0 && bytes[0] & 0x80) {
    let value = BigInt(bytes[0] & 0x7f);
    for (const byte of bytes.subarray(1)) value = value * 256n + BigInt(byte);
    if (value > BigInt(Number.MAX_SAFE_INTEGER)) throw new Error("chart archive numeric field exceeds safe integer range");
    return Number(value);
  }
  const text = archiveString(bytes).trim();
  return text ? Number.parseInt(text, 8) : 0;
}

function archivePax(body) {
  const result = Object.create(null);
  let offset = 0;
  while (offset < body.length) {
    const space = body.indexOf(0x20, offset);
    if (space < 0) throw new Error("malformed chart archive PAX record length");
    const length = Number(body.subarray(offset, space).toString("ascii"));
    if (!Number.isInteger(length) || length <= 0 || offset + length > body.length) {
      throw new Error("invalid chart archive PAX record length");
    }
    const record = body.subarray(space + 1, offset + length).toString("utf8");
    if (!record.endsWith("\n")) throw new Error("malformed chart archive PAX record terminator");
    const entry = record.slice(0, -1);
    const equals = entry.indexOf("=");
    if (equals <= 0) throw new Error("malformed chart archive PAX key/value");
    const key = entry.slice(0, equals);
    if (Object.hasOwn(result, key)) throw new Error(`duplicate chart archive PAX key ${JSON.stringify(key)}`);
    result[key] = entry.slice(equals + 1);
    offset += length;
  }
  return result;
}

function archivePath(path) {
  if (!path || path.includes("\0") || path.includes("\\") || path.startsWith("/") || /^[A-Za-z]:/.test(path)) {
    throw new Error(`unsafe chart archive path ${JSON.stringify(path)}`);
  }
  if (path.split("/").includes("..")) throw new Error(`chart archive path traversal ${JSON.stringify(path)}`);
  const normalized = posix.normalize(path).replace(/^\.\//, "").replace(/\/+$/, "");
  if (!normalized || normalized === "." || normalized.startsWith("../")) {
    throw new Error(`unsafe normalized chart archive path ${JSON.stringify(path)}`);
  }
  return normalized;
}

function chartTarEntries(tarBytes) {
  if (tarBytes.length < 1024 || tarBytes.length % 512 !== 0) throw new Error("truncated chart archive");
  const entries = [];
  const paths = new Map();
  let offset = 0;
  let localPax = {};
  let longName = null;
  let pendingRaw = [];
  let foundEnd = false;
  while (offset + 512 <= tarBytes.length) {
    const headerStart = offset;
    const header = tarBytes.subarray(offset, offset + 512);
    offset += 512;
    if (header.every((value) => value === 0)) {
      if (pendingRaw.length > 0 || longName !== null || Object.keys(localPax).length > 0) {
        throw new Error("unterminated chart archive metadata entry");
      }
      if (!tarBytes.subarray(offset).every((value) => value === 0)) throw new Error("nonzero chart archive trailing data");
      foundEnd = true;
      break;
    }
    const storedChecksum = archiveNumber(header.subarray(148, 156));
    let checksum = 0;
    for (let index = 0; index < header.length; index += 1) checksum += index >= 148 && index < 156 ? 0x20 : header[index];
    if (checksum !== storedChecksum) throw new Error("chart archive checksum mismatch");
    const headerSize = archiveNumber(header.subarray(124, 136));
    const type = String.fromCharCode(header[156] || 0x30);
    const effectiveSize = !["x", "g", "L", "K"].includes(type) && localPax.size !== undefined
      ? Number(localPax.size)
      : headerSize;
    if (!Number.isSafeInteger(effectiveSize) || effectiveSize < 0 || offset + effectiveSize > tarBytes.length) {
      throw new Error("truncated or invalid chart archive payload");
    }
    const body = tarBytes.subarray(offset, offset + effectiveSize);
    offset += Math.ceil(effectiveSize / 512) * 512;
    if (offset > tarBytes.length) throw new Error("truncated chart archive padding");
    pendingRaw.push(tarBytes.subarray(headerStart, offset));
    if (type === "g") throw new Error("global chart archive PAX headers are not supported");
    if (type === "x") {
      if (Object.keys(localPax).length > 0) throw new Error("duplicate chart archive PAX headers");
      localPax = archivePax(body);
      continue;
    }
    if (type === "L") {
      if (longName !== null) throw new Error("duplicate chart archive long-name headers");
      longName = body.toString("utf8").replace(/\0.*$/s, "").replace(/\n$/, "");
      continue;
    }
    if (type === "K") continue;
    if (type !== "0" && type !== "5") throw new Error(`unsupported chart archive entry type ${type}`);
    if (type === "5" && effectiveSize !== 0) throw new Error("chart archive directory has a payload");
    const headerName = archiveString(header.subarray(0, 100));
    const prefix = archiveString(header.subarray(345, 500));
    const headerPath = prefix ? `${prefix}/${headerName}` : headerName;
    if (localPax.path && longName && localPax.path !== longName) {
      throw new Error("conflicting chart archive PAX and GNU paths");
    }
    const path = archivePath(localPax.path || longName || headerPath);
    if (paths.has(path)) throw new Error(`duplicate chart archive path ${path}`);
    paths.set(path, type);
    entries.push({ path, type, raw: Buffer.concat(pendingRaw) });
    pendingRaw = [];
    localPax = {};
    longName = null;
  }
  if (!foundEnd) throw new Error("chart archive has no end marker");
  for (const entry of entries) {
    let ancestor = entry.path;
    while (ancestor.includes("/")) {
      ancestor = ancestor.slice(0, ancestor.lastIndexOf("/"));
      if (paths.get(ancestor) === "0") throw new Error(`chart archive file/directory collision at ${ancestor}`);
    }
  }
  return entries;
}

export async function canonicalizeChartPackage(packagePath) {
  // Keep each original tar record intact: only dependency member sequence and
  // the gzip wrapper are nonfunctional. Dependency-free Helm bytes are untouched.
  const original = await readFile(packagePath);
  const entries = chartTarEntries(gunzipSync(original));
  const hasDependencies = entries.some((entry) => /(?:^|\/)charts\/[^/]+(?:\/|$)/.test(entry.path));
  if (!hasDependencies) return { hasDependencies: false, changed: false };
  const ordered = [...entries].sort((left, right) => Buffer.compare(Buffer.from(left.path), Buffer.from(right.path)));
  const tarBytes = Buffer.concat([...ordered.map((entry) => entry.raw), Buffer.alloc(1024)]);
  const canonical = gzipSync(tarBytes, { level: 9 });
  canonical.writeUInt32LE(0, 4);
  canonical[9] = 255;
  if (original.equals(canonical)) return { hasDependencies: true, changed: false };
  const temporary = `${packagePath}.${process.pid}.${randomUUID()}.tmp`;
  try {
    await writeFile(temporary, canonical, { flag: "wx" });
    await rename(temporary, packagePath);
  } finally {
    await rm(temporary, { force: true });
  }
  return { hasDependencies: true, changed: true };
}

export function makeIo(bundleRoot, { onPackage } = {}) {
  const run = async (command, args, options = {}) => {
    const { stdout } = await execFile(command, args, { maxBuffer: 16 * 1024 * 1024, ...options });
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
      // Helm writes the current time into an otherwise reproducible Chart.lock.
      // Pin only that nonfunctional field; dependency selections and their lock
      // digest remain hashed. Apply this to both package modes so candidate IDs
      // are stable before publication as well as across scheduled RC reruns.
      const chartLock = join(chartDirectory, "Chart.lock");
      try {
        await writeFile(chartLock, normalizeChartLock(await readFile(chartLock, "utf8")));
      } catch (error) {
        if (error.code !== "ENOENT") throw error;
      }
      // Git archive and dependency downloads otherwise leak commit/current
      // timestamps into Helm's tar entries. Normalize metadata before hashing
      // so identical immutable content is reproducible across attempts and
      // RC/stable commits.
      const epoch = new Date(0);
      const entries = await readdir(chartDirectory, { recursive: true });
      for (const entry of entries) await utimes(join(chartDirectory, entry), epoch, epoch);
      await utimes(chartDirectory, epoch, epoch);
      const packages = join(directory, "packages");
      await mkdir(packages);
      await run("helm", ["package", chartDirectory, "--destination", packages]);
      const files = await readdir(packages);
      if (files.length !== 1 || !files[0].endsWith(".tgz")) throw new Error(`unexpected Helm package output for ${path}`);
      const packagePath = join(packages, files[0]);
      await canonicalizeChartPackage(packagePath);
      const hash = createHash("sha256");
      await new Promise((resolveHash, reject) => {
        const stream = createReadStream(packagePath);
        stream.on("data", (chunk) => hash.update(chunk));
        stream.on("error", reject);
        stream.on("end", resolveHash);
      });
      const digest = `sha256:${hash.digest("hex")}`;
      if (onPackage) {
        await onPackage({ ref, path, normalize, packagePath, digest });
      }
      return digest;
    } finally {
      await removeTempTree(directory);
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
    async verifyArtifactSource({ ref, repository, sourceRepository, sourceSha }) {
      const directory = await mkdtemp(join(tmpdir(), "inari-rc-revision-"));
      try {
        const manifest = JSON.parse(await run("oras", ["manifest", "fetch", ref]));
        let config = {};
        if (manifest.config && DIGEST.test(manifest.config.digest || "")) {
          const configPath = join(directory, "config.json");
          await run("oras", ["blob", "fetch", `${repository}@${manifest.config.digest}`, "--output", configPath]);
          config = JSON.parse(await readFile(configPath, "utf8"));
        }
        verifyArtifactMetadata({ ref, manifest, config, sourceRepository, sourceSha });
      } finally {
        await removeTempTree(directory);
      }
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
        await removeTempTree(directory);
      }
    },
    async verifyConsoleContract(consoleSelection) {
      const directory = await mkdtemp(join(tmpdir(), "inari-rc-contract-"));
      try {
        const ui = join(directory, "ui");
        const artifact = join(directory, "artifact");
        await run("git", ["clone", "--quiet", "--filter=blob:none", "--no-checkout", REPOSITORIES.console, ui]);
        await run("git", ["-C", ui, "checkout", "--quiet", consoleSelection.sourceSha]);
        await mkdir(artifact);
        const ref = `ghcr.io/7k-inari/inari-server-openapi@${consoleSelection.serverContractOpenApiDigest}`;
        await run("oras", ["pull", ref, "--output", artifact]);
        let spec = join(artifact, "dist/openapi.yaml");
        try {
          await readFile(spec);
        } catch {
          spec = join(artifact, "openapi.yaml");
          await readFile(spec);
        }
        // Reuse the UI's own snapshot/path drift gate, but feed it the exact
        // digest-pulled artifact rather than allowing a mutable tag lookup.
        await run("sh", [join(ui, "scripts/check-api-drift.sh")], {
          env: { ...process.env, DRIFT_SPEC_FILE: spec },
        });
      } finally {
        await removeTempTree(directory);
      }
    },
    async readAgentChart(ref) {
      const directory = await mkdtemp(join(tmpdir(), "inari-rc-agent-chart-"));
      try {
        // Helm OCI layers do not necessarily carry org.opencontainers.image.title.
        // Plain `oras pull` skips those unnamed layers, so fetch the manifest's
        // single chart blob explicitly by its content digest instead.
        const manifest = JSON.parse(await run("oras", ["manifest", "fetch", ref]));
        if (!Array.isArray(manifest.layers) || manifest.layers.length !== 1 || !DIGEST.test(manifest.layers[0].digest)) {
          throw new Error(`expected one digest-addressed Helm layer in ${ref}`);
        }
        const repository = ref.slice(0, ref.indexOf("@"));
        const packagePath = join(directory, "inari-agent-chart.tgz");
        await run("oras", ["blob", "fetch", `${repository}@${manifest.layers[0].digest}`, "--output", packagePath]);
        const text = await run("helm", ["show", "chart", packagePath]);
        return {
          version: scalar(text, "version", ref),
          appVersion: scalar(text, "appVersion", ref),
        };
      } finally {
        await removeTempTree(directory);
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
    async currentRef() {
      return run("git", ["-C", bundleRoot, "rev-parse", "HEAD"]);
    },
    async readWorkflowRun(runId, runAttempt) {
      const repository = process.env.GITHUB_REPOSITORY;
      if (!/^[^/]+\/[^/]+$/.test(repository || "")) throw new Error("GITHUB_REPOSITORY is required for promotion evidence");
      const workflowRun = JSON.parse(await run("gh", ["api", `repos/${repository}/actions/runs/${runId}`]));
      return {
        event: workflowRun.event,
        conclusion: workflowRun.conclusion,
        headSha: workflowRun.head_sha,
        workflowPath: workflowRun.path,
        pullRequests: (workflowRun.pull_requests || []).map((pr) => pr.number),
        runAttempt,
      };
    },
    async readRunArtifact(runId, name, filename) {
      const repository = process.env.GITHUB_REPOSITORY;
      if (!/^[^/]+\/[^/]+$/.test(repository || "")) throw new Error("GITHUB_REPOSITORY is required for promotion evidence");
      const directory = await mkdtemp(join(tmpdir(), "inari-rc-evidence-"));
      try {
        await run("gh", ["run", "download", runId, "--repo", repository, "--name", name, "--dir", directory]);
        const bytes = await readFile(join(directory, filename));
        return { text: bytes.toString("utf8"), sha256: sha256(bytes) };
      } finally {
        await removeTempTree(directory);
      }
    },
    async readPullRequest(number) {
      const repository = process.env.GITHUB_REPOSITORY;
      if (!/^[^/]+\/[^/]+$/.test(repository || "")) throw new Error("GITHUB_REPOSITORY is required for promotion evidence");
      const pr = JSON.parse(await run("gh", ["api", `repos/${repository}/pulls/${number}`]));
      return { headSha: pr.head.sha, state: pr.state, merged: Boolean(pr.merged_at) };
    },
    async readMainRef() {
      await run("git", ["-C", bundleRoot, "fetch", "origin", "main"]);
      return run("git", ["-C", bundleRoot, "rev-parse", "origin/main"]);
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
  if (command === "package") {
    const chartPath = args["chart-path"];
    if (!CHART_PATHS.includes(chartPath)) throw new Error(`package chart-path must be one of ${CHART_PATHS.join(", ")}`);
    const bundleRef = args["bundle-ref"];
    if (!SHA.test(bundleRef)) throw new Error("package requires a full bundle commit");
    const output = args.output;
    if (!output) throw new Error("package requires --output");
    const publisherIo = makeIo(bundleRoot, {
      async onPackage({ packagePath }) {
        await mkdir(dirname(output), { recursive: true });
        await copyFile(packagePath, output);
      },
    });
    console.log(await publisherIo.packageChart(bundleRef, chartPath));
    return;
  }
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
    await updateChartAnnotations(bundleRoot, { "inari.io/release-channel": channel });
    if (channel === "rc") {
      // A new RC window starts a new provenance chain. Stable promotion keeps
      // both the component lock and its completed receipt as release evidence.
      await rm(join(bundleRoot, "rc-promotion.lock.json"), { force: true });
    }
    console.log(`set bundle chart release-channel annotations to ${channel}; release-please owns all versions`);
    return;
  }
  if (command === "promote") {
    const lock = JSON.parse(await readFile(args.lock || "rc-candidate.lock.json", "utf8"));
    const bundleRef = args["bundle-ref"] || await io.currentRef();
    const pullRequest = Number(args.pr || process.env.GITHUB_PR_NUMBER);
    const receipt = await createPromotionReceipt({
      lock,
      bundleRef,
      pullRequest,
      runId: args["run-id"],
      runAttempt: args["run-attempt"] || "1",
    }, io);
    const output = args.output || "rc-promotion.lock.json";
    await writeFile(output, `${canonicalJson(receipt)}\n`);
    console.log(`wrote current-green RC promotion receipt to ${output}`);
    console.log(`source-candidate-id=${receipt.sourceCandidateId}`);
    console.log(`receipt-hash=${receipt.receiptHash}`);
    return;
  }
  if (command === "result") {
    const candidatePath = args.candidate || "candidate.json";
    const bytes = await readFile(candidatePath);
    const candidate = JSON.parse(bytes.toString("utf8"));
    const result = createCandidateResult(candidate, {
      conclusion: process.env.RESULT_CONCLUSION || "failure",
      integration: process.env.RESULT_INTEGRATION || "failure",
      argoName: process.env.ARGO_NAME || "",
      argoUid: process.env.ARGO_UID || "",
      s3Prefix: process.env.ARGO_UID ? `e2e/${process.env.ARGO_UID}/` : "",
      evidenceHashes: { "candidate.json": sha256(bytes) },
    });
    const output = args.output || "candidate-result.json";
    await writeFile(output, `${canonicalJson(result)}\n`);
    console.log(`candidate-result-file=${output}`);
    return;
  }
  if (command === "digest") {
    const chartPath = args["chart-path"];
    if (!CHART_PATHS.includes(chartPath)) throw new Error(`digest chart-path must be one of ${CHART_PATHS.join(", ")}`);
    const bundleRef = args["bundle-ref"] || await io.currentRef();
    if (!SHA.test(bundleRef)) throw new Error("digest requires a full bundle commit");
    console.log(await io.packageNormalizedChart(bundleRef, chartPath));
    return;
  }
  if (!["resolve", "resolve-manual"].includes(command)) {
    throw new Error("usage: rc-candidate.sh {lock|channel|promote|result|digest|package|resolve|resolve-manual} [options]");
  }
  const manual = command === "resolve-manual";
  const channel = args.channel || "rc";
  const promotionReceipt = args["promotion-receipt"]
    ? JSON.parse(await readFile(args["promotion-receipt"], "utf8"))
    : undefined;
  const lock = channel === "rc" || promotionReceipt
    ? JSON.parse(await readFile(args.lock || "rc-candidate.lock.json", "utf8"))
    : undefined;
  const runContext = {
    ...(process.env.GITHUB_RUN_ID ? { runId: process.env.GITHUB_RUN_ID } : {}),
    ...(process.env.GITHUB_RUN_ATTEMPT ? { runAttempt: process.env.GITHUB_RUN_ATTEMPT } : {}),
    ...(process.env.GITHUB_PR_NUMBER ? { pullRequest: Number(process.env.GITHUB_PR_NUMBER) } : {}),
  };
  const includeQuarantined = args["include-quarantined"] || process.env.INCLUDE_QUARANTINED || "false";
  if (manual && !["true", "false"].includes(includeQuarantined)) throw new Error("include-quarantined must be true or false");
  const candidate = manual ? await resolveManualCandidate({
    channel,
    lock,
    promotionReceipt,
    bundleRef: args["bundle-ref"],
    bundleTag: args["bundle-tag"],
    cosignVerify: (args["cosign-verify"] || "true") === "true",
    mode: args.mode,
    event: args.event || process.env.GITHUB_EVENT_NAME,
    workflowRef: args["workflow-ref"] || process.env.GITHUB_WORKFLOW_REF,
    controlSha: args["control-sha"],
    controlRef: args["control-ref"] || process.env.GITHUB_REF,
    includeQuarantined: includeQuarantined === "true",
    debugReason: args["debug-reason"],
    overrideBundle: args["debug-overrides"],
    serverOverride: args["server-override"],
    agentOverride: args["agent-override"],
    consoleOverride: args["console-override"],
    runContext,
  }, io) : await resolveCandidate({
    channel,
    lock,
    promotionReceipt,
    bundleRef: args["bundle-ref"],
    bundleTag: args["bundle-tag"],
    runContext,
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
