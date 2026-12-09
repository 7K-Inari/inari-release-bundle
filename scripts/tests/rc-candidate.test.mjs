import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, it } from "node:test";

import * as candidateTools from "../rc-candidate.mjs";
import {
  candidateMarkdown,
  canonicalJson,
  normalizeChartLock,
  removeTempTree,
  resolveCandidate,
  updateChartAnnotations,
  validateVersion,
} from "../rc-candidate.mjs";

const SHA = {
  server: "a".repeat(40),
  agent: "b".repeat(40),
  console: "c".repeat(40),
  bundle: "f".repeat(40),
  scheduled: "e".repeat(40),
  older: "d".repeat(40),
  contract: "7".repeat(40),
  main: "6".repeat(40),
  stable: "8".repeat(40),
};
const digest = (char) => `sha256:${char.repeat(64)}`;

// Components are stable in both bundle channels. Only bundle chart packages
// use the RC channel.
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

function selectionHash(lock) {
  return `sha256:${createHash("sha256").update(canonicalJson(lock)).digest("hex")}`;
}

function textHash(text) {
  return `sha256:${createHash("sha256").update(text).digest("hex")}`;
}

function withChartAnnotations(text, path, channel, lock, hash = selectionHash(lock)) {
  if (!path.endsWith("/Chart.yaml")) return text;
  return `${text}annotations:\n  inari.io/release-channel: "${channel}"\n  inari.io/candidate-lock-hash: "${hash}"\n`;
}

function chart(version, appVersion) {
  return `apiVersion: v2\nversion: ${version} # x-release-please-version\nappVersion: ${appVersion}\n`;
}

function bundleFiles(channel = "rc", serverChartVersion = `1.0.0-${channel}.10`) {
  return {
    "charts/inari-server/Chart.yaml": chart(channel === "rc" ? serverChartVersion : "1.0.0", "4.2.0"),
    "charts/inari-console/Chart.yaml": chart(channel === "rc" ? "0.5.0-rc.10" : "0.5.0", "2.8.0"),
    "charts/inari-console/values.yaml": "bundle:\n  repository: ghcr.io/7k-inari/inari-ui-bundle\n  tag: 2.8.0\n",
    "charts/inari-platform/Chart.yaml": chart(channel === "rc" ? "0.2.0-rc.1" : "0.2.0", "1.0.0"),
    "charts/inari-platform/values.yaml": "agent:\n  recommended: \"0.7.0\"\n",
    "charts/inari-platform-graphs/Chart.yaml": chart(channel === "rc" ? "0.1.0-rc.1" : "0.1.0", "1.0.0"),
  };
}

function makeIo(lock = makeLock(), overrides = {}) {
  const channel = overrides.channel || "rc";
  const files = overrides.files || bundleFiles(channel);
  const annotatedFiles = overrides.omitAnnotations ? files : Object.fromEntries(Object.entries(files).map(([path, text]) => [
    path,
    withChartAnnotations(text, path, channel, lock, overrides.annotationLockHash ?? selectionHash(lock)),
  ]));
  const refs = new Map([
    [`ghcr.io/7k-inari/inari-server:${lock.server.version}`, lock.server.imageDigest],
    [`ghcr.io/7k-inari/inari-kubeproxy:${lock.server.version}`, lock.server.kubeproxyDigest],
    [`ghcr.io/7k-inari/inari-server-openapi:${lock.server.version}`, lock.server.openApiDigest],
    [`ghcr.io/7k-inari/inari-agent:v${lock.agent.version}`, lock.agent.imageDigest],
    [`ghcr.io/7k-inari/charts/inari-agent:${lock.agent.chartVersion}`, lock.agent.chartDigest],
    [`ghcr.io/7k-inari/inari-ui-bundle:${lock.console.version}`, lock.console.bundleDigest],
    [`ghcr.io/7k-inari/inari-server-openapi:${lock.console.serverContractVersion}`, lock.console.serverContractOpenApiDigest],
  ]);
  const tags = new Map([
    [lock.server.sourceTag, SHA.server],
    [lock.agent.sourceTag, SHA.agent],
    [lock.console.sourceTag, SHA.console],
    [lock.console.serverContractSourceTag, SHA.contract],
  ]);
  for (const name of ["inari-server", "inari-console", "inari-platform", "inari-platform-graphs"]) {
    const chartText = files[`charts/${name}/Chart.yaml`];
    const version = chartText.match(/^version:\s*([^\s#]+)/m)[1];
    refs.set(`ghcr.io/7k-inari/charts/${name}:${version}`, digest("7"));
  }
  const sourceSha = (tag) => {
    if (overrides.sourceSha) return overrides.sourceSha;
    const sha = tags.get(tag);
    if (!sha) throw new Error(`missing fake source tag ${tag}`);
    return sha;
  };
  return {
    async resolveSourceTag(_repository, tag) {
      return sourceSha(tag);
    },
    async resolveStableRelease(_repository, tag) {
      if (overrides.releaseByTag?.[tag]?.missing) throw new Error(`missing fake release ${tag}`);
      return {
        draft: false,
        prerelease: false,
        sourceSha: sourceSha(tag),
        releaseUrl: `https://example.test/releases/${tag}`,
        ...overrides.releaseByTag?.[tag],
      };
    },
    async resolveDigest(ref) {
      if (overrides.digestByRef?.[ref]) return overrides.digestByRef[ref];
      const value = refs.get(ref);
      if (!value) throw new Error(`missing fake artifact ${ref}`);
      return value;
    },
    async readBundle(ref, path) {
      if (overrides.readBundle) return overrides.readBundle(ref, path);
      const value = annotatedFiles[path];
      if (value === undefined) throw new Error(`missing fake bundle file ${ref}:${path}`);
      return value;
    },
    async readUiPackage(_sha) {
      return { inariServerSpecVersion: overrides.uiContract ?? "4.1.0" };
    },
    async packageChart(_ref, path) {
      return `package:${path}`;
    },
    async packageNormalizedChart(_ref, path) {
      return overrides.contentDigestByPath?.[path] || `content:${path}`;
    },
    async verifyConsoleContract() {
      if (overrides.contractDrift) throw new Error("snapshot drift");
    },
    async readAgentChart(_ref) {
      return overrides.agentChart || {
        version: lock.agent.chartVersion,
        appVersion: `v${lock.agent.version}`,
      };
    },
    async listBundleTags() {
      return overrides.bundleTags || [];
    },
    async resolveBundleTag(tag) {
      return overrides.bundleTagShas?.[tag] || SHA.scheduled;
    },
  };
}

function makePromotionIo(candidate, result, lock, overrides = {}) {
  const base = makeIo(lock, overrides);
  const candidateName = `rc-candidate-${candidate.runContext.runId}-${candidate.runContext.runAttempt}`;
  const resultName = `rc-candidate-result-${candidate.runContext.runId}-${candidate.runContext.runAttempt}`;
  const artifacts = {
    [candidateName]: { filename: "candidate.json", value: candidate },
    [resultName]: { filename: "candidate-result.json", value: result },
    ...overrides.artifacts,
  };
  return {
    ...base,
    async readWorkflowRun(runId, runAttempt) {
      if (runId !== candidate.runContext.runId || runAttempt !== candidate.runContext.runAttempt) {
        throw new Error("missing fake workflow run attempt");
      }
      return {
        event: "pull_request",
        conclusion: "success",
        headSha: candidate.bundle.sourceSha,
        workflowPath: ".github/workflows/release-e2e.yaml",
        pullRequests: [candidate.runContext.pullRequest],
        ...overrides.run,
      };
    },
    async readRunArtifact(_runId, name, filename) {
      const artifact = artifacts[name];
      if (!artifact || artifact.expired || artifact.filename !== filename) throw new Error(`missing fake artifact ${name}/${filename}`);
      const text = artifact.text || `${canonicalJson(artifact.value)}\n`;
      return { text, sha256: textHash(text) };
    },
    async readPullRequest(number) {
      if (number !== candidate.runContext.pullRequest) throw new Error("wrong fake pull request");
      return { headSha: candidate.bundle.sourceSha, state: "open", merged: false, ...overrides.pullRequest };
    },
    async readMainRef() {
      return overrides.mainRef || SHA.main;
    },
    async readBundle(ref, path) {
      if (ref === (overrides.mainRef || SHA.main) && path === "rc-candidate.lock.json") {
        return `${canonicalJson(overrides.mainLock || lock)}\n`;
      }
      return base.readBundle(ref, path);
    },
  };
}

describe("strict release versions", () => {
  for (const version of ["0.0.0-rc.1", "1.2.3-rc.10"]) {
    it(`accepts ${version} as RC`, () => assert.equal(validateVersion(version, "rc"), true));
  }
  for (const version of ["1.2.3-rc.0", "1.2.3-rc.01", "1.2.3-rc", "1.2.3", "1.2.3-beta.1", "edge", "main-abc", "latest", "1.02.3-rc.1", "1.2.3-rc.1;echo"]) {
    it(`rejects ${version} as RC`, () => assert.throws(() => validateVersion(version, "rc"), /expected X.Y.Z-rc.N/));
  }
  it("accepts only strict stable versions in stable mode", () => {
    assert.equal(validateVersion("1.2.3", "stable"), true);
    assert.throws(() => validateVersion("1.2.3-rc.1", "stable"));
    assert.throws(() => validateVersion("01.2.3", "stable"));
  });
});

describe("normalized chart packaging", () => {
  it("pins only the generated Chart.lock timestamp", () => {
    const lock = `dependencies:\n- name: redis\n  repository: https://charts.bitnami.com/bitnami\n  version: 28.3.10\ndigest: sha256:0a4086f57fb5c1e6268940780a593bad506398ecdac3a7d2ba7fa6154c791f37\ngenerated: "2026-12-09T06:30:51.533926942Z"\n`;
    const later = lock.replace("2026-12-09T06:30:51.533926942Z", "2026-12-09T06:31:48.660190042Z");
    const normalized = normalizeChartLock(lock);
    assert.equal(normalizeChartLock(later), normalized);
    assert.match(normalized, /generated: "1970-01-01T00:00:00Z"/);
    assert.match(normalized, /name: redis/);
    assert.match(normalized, /version: 28\.3\.10/);
    assert.match(normalized, /digest: sha256:0a4086f57fb5c1e6268940780a593bad506398ecdac3a7d2ba7fa6154c791f37/);
    assert.throws(() => normalizeChartLock(lock.replace(/^generated:.*\n/m, "")), /exactly one generated/);
    assert.throws(() => normalizeChartLock(`${lock}generated: "2026-12-09T06:32:00Z"\n`), /exactly one generated/);
  });
});

describe("immutable candidate resolution", () => {
  it("resolves RC charts with stable components deterministically", async () => {
    const lock = makeLock();
    const input = { channel: "rc", lock, bundleRef: SHA.bundle, runContext: { runId: "42", pullRequest: 7 } };
    const first = await resolveCandidate(input, makeIo(lock));
    const second = await resolveCandidate(input, makeIo(lock));
    assert.equal(canonicalJson(first), canonicalJson(second));
    assert.equal(first.channel, "rc");
    assert.equal(first.componentChannel, "stable");
    assert.equal(first.resolverVersion, 3);
    assert.equal(first.server.releaseUrl, `https://example.test/releases/${lock.server.sourceTag}`);
    assert.equal(first.server.imageRef, `ghcr.io/7k-inari/inari-server:${lock.server.version}@${lock.server.imageDigest}`);
    assert.equal(first.agent.imageRef, `ghcr.io/7k-inari/inari-agent:v${lock.agent.version}@${lock.agent.imageDigest}`);
    assert.equal(first.console.serverContract, "4.1.0");
    assert.equal(first.console.serverContractSourceSha, SHA.contract);
    assert.equal(
      first.console.serverContractOpenApiRef,
      `ghcr.io/7k-inari/inari-server-openapi:4.1.0@${lock.console.serverContractOpenApiDigest}`,
    );
    assert.equal(first.bundle.sourceSha, SHA.bundle);
    assert.equal(first.bundle.charts["inari-server"].packageDigest, "package:charts/inari-server");
    assert.equal(first.bundle.charts["inari-server"].contentDigest, "content:charts/inari-server");
    assert.match(first.candidateId, /^sha256:[a-f0-9]{64}$/);
    assert.match(candidateMarkdown(first), /Candidate ID/);
    assert.match(candidateMarkdown(first), /Component channel.*STABLE/);
    assert.match(candidateMarkdown(first), /4\.2\.0/);
  });

  it("rejects a component RC in a bundle RC lock", async () => {
    const lock = makeLock();
    lock.server.version = "4.2.0-rc.1";
    lock.server.sourceTag = "v4.2.0-rc.1";
    await assert.rejects(resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock)), /invalid stable version/);
  });

  it("keeps the same candidate ID across run attempts with identical artifacts", async () => {
    const lock = makeLock();
    const first = await resolveCandidate(
      { channel: "rc", lock, bundleRef: SHA.bundle, runContext: { runId: "42", runAttempt: "1" } },
      makeIo(lock),
    );
    const rerun = await resolveCandidate(
      { channel: "rc", lock, bundleRef: SHA.bundle, runContext: { runId: "42", runAttempt: "2" } },
      makeIo(lock),
    );
    assert.equal(rerun.candidateId, first.candidateId);
    assert.notEqual(canonicalJson(rerun), canonicalJson(first));
  });

  it("fails when a required digest is missing", async () => {
    const lock = makeLock();
    delete lock.server.openApiDigest;
    await assert.rejects(resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock)), /openApiDigest/);
  });

  it("fails when a source tag moved", async () => {
    const lock = makeLock();
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { sourceSha: "9".repeat(40) })),
      /source tag.*locked SHA/i,
    );
  });

  it("requires a published non-draft, non-prerelease GitHub Release for every stable input", async () => {
    for (const release of [{ draft: true }, { prerelease: true }, { missing: true }]) {
      const lock = makeLock();
      await assert.rejects(
        resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, {
          releaseByTag: { [lock.server.sourceTag]: release },
        })),
        /server stable release/i,
      );
    }
    const lock = makeLock();
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, {
        releaseByTag: { [lock.console.serverContractSourceTag]: { prerelease: true } },
      })),
      /console server contract stable release/i,
    );
  });

  it("fails when a registry tag digest differs from the lock", async () => {
    const lock = makeLock();
    const ref = `ghcr.io/7k-inari/inari-server:${lock.server.version}`;
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { digestByRef: { [ref]: digest("9") } })),
      /digest.*locked digest/i,
    );
  });

  it("locks a UI/server contract that differs from the selected runtime server", async () => {
    const lock = makeLock();
    const compatible = await resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock));
    assert.equal(compatible.server.version, "4.2.0");
    assert.equal(compatible.console.serverContract, "4.1.0");
    assert.match(candidateMarkdown(compatible), /contract OpenAPI/);
    for (const uiContract of ["4.2.0-rc.1", "edge", "main-abc", "latest", "", "4.0.0"]) {
      await assert.rejects(
        resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { uiContract })),
        /console server contract/,
      );
    }
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { contractDrift: true })),
      /snapshot drift/,
    );
  });

  it("fails on agent chart/image or recommendation mismatch", async () => {
    const lock = makeLock();
    lock.agent.chartVersion = "0.7.1";
    await assert.rejects(resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock)), /chartVersion.*version/);

    const recommendationLock = makeLock();
    const files = bundleFiles();
    files["charts/inari-platform/values.yaml"] = "agent:\n  recommended: \"0.6.0\"\n";
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock: recommendationLock, bundleRef: SHA.bundle }, makeIo(recommendationLock, { files })),
      /rc agent recommendation/,
    );
  });

  it("verifies metadata from the digest-pulled agent chart package", async () => {
    const lock = makeLock();
    for (const agentChart of [
      { version: "0.7.1", appVersion: "v0.7.0" },
      { version: "0.7.0", appVersion: "0.7.0" },
    ]) {
      await assert.rejects(
        resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { agentChart })),
        /agent chart (version|appVersion)/,
      );
    }
  });

  it("fails on chart appVersion or console bundle.tag mismatch", async () => {
    const lock = makeLock();
    const files = bundleFiles();
    files["charts/inari-console/Chart.yaml"] = chart("0.5.0-rc.10", "2.8.1");
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { files })),
      /inari-console appVersion/,
    );
    files["charts/inari-console/Chart.yaml"] = chart("0.5.0-rc.10", "2.8.0");
    files["charts/inari-console/values.yaml"] = "bundle:\n  tag: edge\n";
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { files })),
      /bundle.tag/,
    );
  });

  it("rejects mixed bundle chart channels", async () => {
    const lock = makeLock();
    const files = bundleFiles();
    files["charts/inari-server/Chart.yaml"] = chart("1.0.0", "4.2.0");
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { files })),
      /chart version/,
    );
  });

  it("fails when chart metadata does not match the reviewed lock", async () => {
    const lock = makeLock();
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { annotationLockHash: digest("9") })),
      /candidate-lock-hash.*does not match reviewed lock/,
    );
  });
});

describe("candidate result evidence", () => {
  it("binds the final result to candidate, run, integration, Argo, and evidence identity", async () => {
    assert.equal(typeof candidateTools.createCandidateResult, "function");
    const lock = makeLock();
    const candidate = await resolveCandidate({
      channel: "rc",
      lock,
      bundleRef: SHA.bundle,
      runContext: { runId: "42", runAttempt: "2", pullRequest: 7 },
    }, makeIo(lock));
    const result = candidateTools.createCandidateResult(candidate, {
      conclusion: "success",
      integration: "success",
      argoName: "e2e-stack-abcd",
      argoUid: "1234",
      s3Prefix: "e2e/1234/",
      evidenceHashes: { "candidate.json": digest("a") },
    });
    assert.equal(result.schemaVersion, 1);
    assert.equal(result.candidateId, candidate.candidateId);
    assert.equal(result.lockHash, candidate.lockHash);
    assert.equal(result.headSha, SHA.bundle);
    assert.equal(result.pullRequest, 7);
    assert.equal(result.runId, "42");
    assert.equal(result.runAttempt, "2");
    assert.equal(result.argo.uid, "1234");
    assert.equal(result.evidenceHashes["candidate.json"], digest("a"));
    assert.throws(() => candidateTools.createCandidateResult(candidate, {
      conclusion: "success",
      integration: "failure",
      argoName: "e2e-stack-abcd",
      argoUid: "1234",
      s3Prefix: "e2e/1234/",
    }), /successful result/);
  });
});

async function greenPromotion(overrides = {}) {
  const lock = makeLock();
  const candidate = await resolveCandidate({
    channel: "rc",
    lock,
    bundleRef: SHA.bundle,
    runContext: { runId: "42", runAttempt: "1", pullRequest: 7 },
  }, makeIo(lock));
  const result = candidateTools.createCandidateResult(candidate, {
    conclusion: "success",
    integration: "success",
    argoName: "e2e-stack-abcd",
    argoUid: "1234",
    s3Prefix: "e2e/1234/",
  });
  return { lock, candidate, result, io: makePromotionIo(candidate, result, lock, overrides) };
}

describe("current-green RC promotion", () => {
  it("creates a verifiable receipt from the exact successful release-e2e head", async () => {
    assert.equal(typeof candidateTools.createPromotionReceipt, "function");
    const { lock, candidate, io } = await greenPromotion();
    const receipt = await candidateTools.createPromotionReceipt({
      pullRequest: 7,
      bundleRef: SHA.bundle,
      lock,
      runId: "42",
      runAttempt: "1",
    }, io);
    assert.equal(receipt.schemaVersion, 1);
    assert.equal(receipt.sourceCandidateId, candidate.candidateId);
    assert.equal(receipt.lockHash, candidate.lockHash);
    assert.equal(receipt.rcCharts["inari-server"].version, "1.0.0-rc.10");
    assert.equal(receipt.rcCharts["inari-server"].stableVersion, "1.0.0");
    assert.equal(receipt.run.candidateArtifact.sha256, textHash(`${canonicalJson(candidate)}\n`));
    assert.match(receipt.receiptHash, /^sha256:[a-f0-9]{64}$/);
    const verified = await candidateTools.verifyPromotionReceipt(receipt, io);
    assert.equal(verified.candidate.candidateId, candidate.candidateId);
  });

  it("rejects unrelated, failed, wrong-head, and expired green evidence", async () => {
    for (const overrides of [
      { run: { event: "workflow_dispatch" } },
      { run: { conclusion: "failure" } },
      { run: { workflowPath: ".github/workflows/e2e-nightly.yaml" } },
      { run: { headSha: SHA.older } },
      { pullRequest: { headSha: SHA.older } },
      { artifacts: { "rc-candidate-result-42-1": { filename: "candidate-result.json", expired: true } } },
    ]) {
      const { lock, io } = await greenPromotion(overrides);
      await assert.rejects(candidateTools.createPromotionReceipt({
        pullRequest: 7,
        bundleRef: SHA.bundle,
        lock,
        runId: "42",
        runAttempt: "1",
      }, io));
    }
  });

  it("invalidates an existing receipt when the RC PR advances or closes unmerged", async () => {
    for (const pullRequest of [{ headSha: SHA.older }, { state: "closed", merged: false }]) {
      const { lock, candidate, result, io } = await greenPromotion();
      const receipt = await candidateTools.createPromotionReceipt({
        pullRequest: 7, bundleRef: SHA.bundle, lock, runId: "42", runAttempt: "1",
      }, io);
      await assert.rejects(
        candidateTools.verifyPromotionReceipt(
          receipt,
          makePromotionIo(candidate, result, lock, { pullRequest }),
        ),
        /no longer open at the green head/,
      );
    }
  });

  it("invalidates a receipt when the main component lock or functional chart content changes", async () => {
    const changedLock = makeLock();
    changedLock.server.version = "4.2.1";
    for (const overrides of [
      { mainLock: changedLock },
      { contentDigestByPath: { "charts/inari-server": digest("9") } },
    ]) {
      const { lock, io } = await greenPromotion();
      const receipt = await candidateTools.createPromotionReceipt({
        pullRequest: 7, bundleRef: SHA.bundle, lock, runId: "42", runAttempt: "1",
      }, io);
      await assert.rejects(
        candidateTools.verifyPromotionReceipt(receipt, makePromotionIo(
          (await greenPromotion()).candidate,
          (await greenPromotion()).result,
          lock,
          overrides,
        )),
        /current|content|lock/i,
      );
    }
  });

  it("resolves stable promotion from the same lock and only strips RC suffixes", async () => {
    const { lock, io } = await greenPromotion();
    const receipt = await candidateTools.createPromotionReceipt({
      pullRequest: 7, bundleRef: SHA.bundle, lock, runId: "42", runAttempt: "1",
    }, io);
    const stableIo = makePromotionIo(
      (await greenPromotion()).candidate,
      (await greenPromotion()).result,
      lock,
      { channel: "stable", files: bundleFiles("stable") },
    );
    const promoted = await resolveCandidate({
      channel: "stable",
      bundleRef: SHA.stable,
      lock,
      promotionReceipt: receipt,
    }, stableIo);
    assert.equal(promoted.channel, "stable");
    assert.equal(promoted.lockHash, receipt.lockHash);
    assert.equal(promoted.promotedFrom.candidateId, receipt.sourceCandidateId);
    assert.equal(promoted.promotedFrom.receiptHash, receipt.receiptHash);

    const badFiles = bundleFiles("stable");
    badFiles["charts/inari-server/Chart.yaml"] = chart("1.0.1", "4.2.0");
    await assert.rejects(resolveCandidate({
      channel: "stable", bundleRef: SHA.stable, lock, promotionReceipt: receipt,
    }, makePromotionIo((await greenPromotion()).candidate, (await greenPromotion()).result, lock, {
      channel: "stable", files: badFiles,
    })), /stable base|suffix|promotion/i);
  });
});

describe("chart release metadata", () => {
  it("updates channel and lock annotations without touching versions", async () => {
    const directory = await mkdtemp(join(tmpdir(), "inari-chart-metadata-"));
    try {
      for (const name of ["inari-server", "inari-console", "inari-platform", "inari-platform-graphs"]) {
        const chartDirectory = join(directory, "charts", name);
        await mkdir(chartDirectory, { recursive: true });
        await writeFile(join(chartDirectory, "Chart.yaml"), "version: 1.2.3\nappVersion: 4.2.0\n");
      }
      await updateChartAnnotations(directory, { "inari.io/release-channel": "rc" });
      await updateChartAnnotations(directory, { "inari.io/candidate-lock-hash": digest("a") });
      await updateChartAnnotations(directory, { "inari.io/release-channel": "stable" });
      const text = await readFile(join(directory, "charts", "inari-server", "Chart.yaml"), "utf8");
      assert.match(text, /^version: 1\.2\.3$/m);
      assert.match(text, /^  inari\.io\/release-channel: "stable"$/m);
      assert.match(text, /^  inari\.io\/candidate-lock-hash: "sha256:a{64}"$/m);
      assert.equal((text.match(/^annotations:$/gm) || []).length, 1);
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });
});

describe("scheduled and stable selection", () => {
  it("selects the highest matching published bundle RC tag", async () => {
    const lock = makeLock();
    const files = bundleFiles("rc", "1.0.0-rc.10");
    const io = makeIo(lock, {
      files,
      bundleTags: ["inari-server-v1.0.0-rc.2", "inari-server-v1.0.0-rc.10", "inari-server-v2.0.0"],
    });
    const result = await resolveCandidate({ channel: "rc", lock }, io);
    assert.equal(result.bundle.sourceTag, "inari-server-v1.0.0-rc.10");
    assert.equal(result.bundle.sourceSha, SHA.scheduled);
    assert.ok(result.bundle.charts["inari-server"].chartDigest);
  });

  it("skips a newer RC whose lock annotations do not match", async () => {
    const lock = makeLock();
    const lowFiles = bundleFiles("rc", "1.0.0-rc.1");
    const highFiles = bundleFiles("rc", "1.0.0-rc.2");
    const filesByRef = { [SHA.scheduled]: lowFiles, [SHA.older]: highFiles };
    const io = makeIo(lock, {
      files: lowFiles,
      bundleTags: ["inari-server-v1.0.0-rc.1", "inari-server-v1.0.0-rc.2"],
      bundleTagShas: { "inari-server-v1.0.0-rc.1": SHA.scheduled, "inari-server-v1.0.0-rc.2": SHA.older },
      digestByRef: { "ghcr.io/7k-inari/charts/inari-server:1.0.0-rc.2": digest("8") },
      async readBundle(ref, path) {
        const hash = ref === SHA.older ? digest("9") : selectionHash(lock);
        return withChartAnnotations(filesByRef[ref][path], path, "rc", lock, hash);
      },
    });
    const result = await resolveCandidate({ channel: "rc", lock }, io);
    assert.equal(result.bundle.sourceTag, "inari-server-v1.0.0-rc.1");
  });

  it("reuses the recorded scheduled bundle tag and candidate ID on a rerun", async () => {
    const lock = makeLock();
    const files = bundleFiles("rc", "1.0.0-rc.1");
    const io = makeIo(lock, { files, bundleTags: ["inari-server-v1.0.0-rc.1"] });
    const first = await resolveCandidate({ channel: "rc", lock, runContext: { runId: "42", runAttempt: "1" } }, io);
    const rerun = await resolveCandidate({
      channel: "rc",
      lock,
      bundleRef: first.bundle.sourceSha,
      bundleTag: first.bundle.sourceTag,
      runContext: { runId: "42", runAttempt: "2" },
    }, io);
    assert.equal(rerun.bundle.sourceTag, first.bundle.sourceTag);
    assert.equal(rerun.bundle.sourceSha, first.bundle.sourceSha);
    assert.equal(rerun.candidateId, first.candidateId);
    assert.ok(rerun.bundle.charts["inari-server"].chartDigest);
  });

  it("fails when the recorded scheduled bundle tag moved", async () => {
    const lock = makeLock();
    const io = makeIo(lock, {
      files: bundleFiles("rc", "1.0.0-rc.1"),
      bundleTagShas: { "inari-server-v1.0.0-rc.1": SHA.older },
    });
    await assert.rejects(resolveCandidate({
      channel: "rc",
      lock,
      bundleRef: SHA.scheduled,
      bundleTag: "inari-server-v1.0.0-rc.1",
    }, io), /not candidate/);
  });

  it("orders RC numeric identifiers with arbitrary precision", async () => {
    const lock = makeLock();
    const low = "1.0.0-rc.9007199254740992";
    const high = "1.0.0-rc.9007199254740993";
    const lowFiles = bundleFiles("rc", low);
    const highFiles = bundleFiles("rc", high);
    const filesByRef = { [SHA.scheduled]: lowFiles, [SHA.older]: highFiles };
    const io = makeIo(lock, {
      files: lowFiles,
      bundleTags: [`inari-server-v${low}`, `inari-server-v${high}`],
      bundleTagShas: { [`inari-server-v${low}`]: SHA.scheduled, [`inari-server-v${high}`]: SHA.older },
      digestByRef: { [`ghcr.io/7k-inari/charts/inari-server:${high}`]: digest("8") },
      async readBundle(ref, path) {
        return withChartAnnotations(filesByRef[ref][path], path, "rc", lock);
      },
    });
    const result = await resolveCandidate({ channel: "rc", lock }, io);
    assert.equal(result.bundle.sourceTag, `inari-server-v${high}`);
    assert.equal(result.bundle.sourceSha, SHA.older);
  });

  it("fails instead of selecting an older mismatched RC or stable", async () => {
    const lock = makeLock();
    const files = bundleFiles("rc", "1.0.0-rc.10");
    files["charts/inari-console/values.yaml"] = "bundle:\n  tag: edge\n";
    const io = makeIo(lock, { files, bundleTags: ["inari-server-v1.0.0-rc.2", "inari-server-v2.0.0"] });
    await assert.rejects(resolveCandidate({ channel: "rc", lock }, io), /selected bundle RC not published/);
  });

  it("keeps explicit stable mode exact and independent of the RC lock", async () => {
    const lock = makeLock();
    const result = await resolveCandidate({ channel: "stable", bundleRef: SHA.bundle }, makeIo(lock, { channel: "stable" }));
    assert.equal(result.channel, "stable");
    assert.equal(result.componentChannel, "stable");
    assert.equal(result.server.version, "4.2.0");
    assert.equal(result.agent.version, "0.7.0");
    assert.equal(result.console.version, "2.8.0");
  });

  it("keeps older unannotated stable tags repairable", async () => {
    const lock = makeLock();
    const result = await resolveCandidate(
      { channel: "stable", bundleRef: SHA.bundle },
      makeIo(lock, { channel: "stable", omitAnnotations: true }),
    );
    assert.equal(result.channel, "stable");
    assert.equal(result.bundle.charts["inari-server"].releaseChannel, "stable");
  });

  it("does not allow scheduled stable fallback", async () => {
    await assert.rejects(resolveCandidate({ channel: "stable" }, makeIo(makeLock(), { channel: "stable" })), /explicit bundleRef/);
  });
});

describe("temporary checkout cleanup", () => {
  it("enables bounded retries for transient ENOTEMPTY cleanup failures", async () => {
    let captured;
    await removeTempTree("/tmp/candidate-cleanup-test", async (path, options) => {
      captured = { path, options };
    });
    assert.equal(captured.path, "/tmp/candidate-cleanup-test");
    assert.equal(captured.options.recursive, true);
    assert.equal(captured.options.force, true);
    assert.equal(captured.options.maxRetries, 5);
    assert.equal(captured.options.retryDelay, 100);
  });
});
