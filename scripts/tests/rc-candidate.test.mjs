import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, it } from "node:test";

import {
  candidateMarkdown,
  canonicalJson,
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
};
const digest = (char) => `sha256:${char.repeat(64)}`;

// Components are stable in both bundle channels. Only bundle chart packages
// use the RC channel.
function makeLock() {
  return {
    schemaVersion: 1,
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
    },
  };
}

function selectionHash(lock) {
  return `sha256:${createHash("sha256").update(canonicalJson(lock)).digest("hex")}`;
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
  ]);
  const tags = new Map([
    [lock.server.sourceTag, SHA.server],
    [lock.agent.sourceTag, SHA.agent],
    [lock.console.sourceTag, SHA.console],
  ]);
  for (const name of ["inari-server", "inari-console", "inari-platform", "inari-platform-graphs"]) {
    const chartText = files[`charts/${name}/Chart.yaml`];
    const version = chartText.match(/^version:\s*([^\s#]+)/m)[1];
    refs.set(`ghcr.io/7k-inari/charts/${name}:${version}`, digest("7"));
  }
  return {
    async resolveSourceTag(_repository, tag) {
      if (overrides.sourceSha) return overrides.sourceSha;
      const sha = tags.get(tag);
      if (!sha) throw new Error(`missing fake source tag ${tag}`);
      return sha;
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
    async listBundleTags() {
      return overrides.bundleTags || [];
    },
    async resolveBundleTag(tag) {
      return overrides.bundleTagShas?.[tag] || SHA.scheduled;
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

describe("immutable candidate resolution", () => {
  it("resolves RC charts with stable components deterministically", async () => {
    const lock = makeLock();
    const input = { channel: "rc", lock, bundleRef: SHA.bundle, runContext: { runId: "42", pullRequest: 7 } };
    const first = await resolveCandidate(input, makeIo(lock));
    const second = await resolveCandidate(input, makeIo(lock));
    assert.equal(canonicalJson(first), canonicalJson(second));
    assert.equal(first.channel, "rc");
    assert.equal(first.componentChannel, "stable");
    assert.equal(first.server.imageRef, `ghcr.io/7k-inari/inari-server:${lock.server.version}@${lock.server.imageDigest}`);
    assert.equal(first.agent.imageRef, `ghcr.io/7k-inari/inari-agent:v${lock.agent.version}@${lock.agent.imageDigest}`);
    assert.equal(first.console.serverContract, "4.1.0");
    assert.equal(first.bundle.sourceSha, SHA.bundle);
    assert.equal(first.bundle.charts["inari-server"].packageDigest, "package:charts/inari-server");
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

  it("fails when a registry tag digest differs from the lock", async () => {
    const lock = makeLock();
    const ref = `ghcr.io/7k-inari/inari-server:${lock.server.version}`;
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { digestByRef: { [ref]: digest("9") } })),
      /digest.*locked digest/i,
    );
  });

  it("records a different stable UI/server contract but rejects non-stable contracts", async () => {
    const lock = makeLock();
    const compatible = await resolveCandidate(
      { channel: "rc", lock, bundleRef: SHA.bundle },
      makeIo(lock, { uiContract: "4.0.0" }),
    );
    assert.equal(compatible.console.serverContract, "4.0.0");
    for (const uiContract of ["4.2.0-rc.1", "edge", "main-abc", "latest", ""]) {
      await assert.rejects(
        resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { uiContract })),
        /console server contract must be a strict stable version/,
      );
    }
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
