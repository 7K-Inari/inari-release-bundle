import assert from "node:assert/strict";
import { describe, it } from "node:test";

import {
  candidateMarkdown,
  canonicalJson,
  resolveCandidate,
  validateVersion,
} from "../rc-candidate.mjs";

const SHA = {
  server: "a".repeat(40),
  agent: "b".repeat(40),
  console: "c".repeat(40),
  bundle: "f".repeat(40),
  scheduled: "e".repeat(40),
};
const digest = (char) => `sha256:${char.repeat(64)}`;

function makeLock(channel = "rc") {
  const suffix = channel === "rc" ? "-rc.1" : "";
  return {
    schemaVersion: 1,
    server: {
      version: `4.2.0${suffix}`,
      sourceTag: `v4.2.0${suffix}`,
      sourceSha: SHA.server,
      imageDigest: digest("1"),
      kubeproxyDigest: digest("2"),
      openApiDigest: digest("3"),
    },
    agent: {
      version: `0.7.0${suffix}`,
      sourceTag: `v0.7.0${suffix}`,
      sourceSha: SHA.agent,
      imageDigest: digest("4"),
      chartVersion: `0.7.0${suffix}`,
      chartDigest: digest("5"),
    },
    console: {
      version: `2.8.0${suffix}`,
      sourceTag: `v2.8.0${suffix}`,
      sourceSha: SHA.console,
      bundleDigest: digest("6"),
    },
  };
}

function chart(version, appVersion) {
  return `apiVersion: v2\nversion: ${version} # x-release-please-version\nappVersion: ${appVersion}\n`;
}

function bundleFiles(channel = "rc", serverChartVersion = `1.0.0-${channel}.10`) {
  const suffix = channel === "rc" ? "-rc.1" : "";
  const serverChart = channel === "rc" ? serverChartVersion : "1.0.0";
  return {
    "charts/inari-server/Chart.yaml": chart(serverChart, `4.2.0${suffix}`),
    "charts/inari-console/Chart.yaml": chart(channel === "rc" ? "0.5.0-rc.10" : "0.5.0", `2.8.0${suffix}`),
    "charts/inari-console/values.yaml": `bundle:\n  repository: ghcr.io/7k-inari/inari-ui-bundle\n  tag: 2.8.0${suffix}\n`,
    "charts/inari-platform/Chart.yaml": chart("0.2.0", "1.0.0"),
    "charts/inari-platform/values.yaml": `agent:\n  recommended: "0.7.0${suffix}"\n`,
    "charts/inari-platform-graphs/Chart.yaml": chart("0.1.0", "1.0.0"),
  };
}

function makeIo(lock = makeLock(), overrides = {}) {
  const suffix = lock.server.version.includes("-rc.") ? lock.server.version.slice(lock.server.version.indexOf("-rc.")) : "";
  const files = overrides.files || bundleFiles(suffix ? "rc" : "stable");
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
      const value = files[path];
      if (value === undefined) throw new Error(`missing fake bundle file ${ref}:${path}`);
      return value;
    },
    async readUiPackage(_sha) {
      return { inariServerSpecVersion: overrides.uiContract || lock.server.version };
    },
    async packageChart(_ref, path) {
      return `package:${path}`;
    },
    async listBundleTags() {
      return overrides.bundleTags || [];
    },
    async resolveBundleTag(_tag) {
      return SHA.scheduled;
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
  it("resolves source SHAs and every digest deterministically", async () => {
    const lock = makeLock();
    const input = { channel: "rc", lock, bundleRef: SHA.bundle, runContext: { runId: "42", pullRequest: 7 } };
    const first = await resolveCandidate(input, makeIo(lock));
    const second = await resolveCandidate(input, makeIo(lock));
    assert.equal(canonicalJson(first), canonicalJson(second));
    assert.equal(first.channel, "rc");
    assert.equal(first.server.imageRef, `ghcr.io/7k-inari/inari-server:${lock.server.version}@${lock.server.imageDigest}`);
    assert.equal(first.agent.imageRef, `ghcr.io/7k-inari/inari-agent:v${lock.agent.version}@${lock.agent.imageDigest}`);
    assert.equal(first.console.serverContract, lock.server.version);
    assert.equal(first.bundle.sourceSha, SHA.bundle);
    assert.equal(first.bundle.charts["inari-server"].packageDigest, "package:charts/inari-server");
    assert.match(first.candidateId, /^sha256:[a-f0-9]{64}$/);
    assert.match(candidateMarkdown(first), /Candidate ID/);
    assert.match(candidateMarkdown(first), /4.2.0-rc.1/);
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

  it("fails on UI/server contract mismatch", async () => {
    const lock = makeLock();
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { uiContract: "4.2.0-rc.99" })),
      /server contract/i,
    );
  });

  it("fails on agent chart/image version mismatch", async () => {
    const lock = makeLock();
    lock.agent.chartVersion = "0.7.0-rc.2";
    await assert.rejects(resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock)), /chartVersion.*version/);
  });

  it("fails on chart appVersion or console bundle.tag mismatch", async () => {
    const lock = makeLock();
    const files = bundleFiles();
    files["charts/inari-console/Chart.yaml"] = chart("0.5.0-rc.10", "2.8.0-rc.2");
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { files })),
      /inari-console appVersion/,
    );
    files["charts/inari-console/Chart.yaml"] = chart("0.5.0-rc.10", "2.8.0-rc.1");
    files["charts/inari-console/values.yaml"] = "bundle:\n  tag: edge\n";
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { files })),
      /bundle.tag/,
    );
  });

  it("rejects mixed chart channels before publishing a candidate", async () => {
    const lock = makeLock();
    const files = bundleFiles();
    files["charts/inari-server/Chart.yaml"] = chart("1.0.0", "4.2.0-rc.1");
    await assert.rejects(
      resolveCandidate({ channel: "rc", lock, bundleRef: SHA.bundle }, makeIo(lock, { files })),
      /chart version/,
    );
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

  it("fails instead of selecting an older mismatched RC or stable", async () => {
    const lock = makeLock();
    const files = bundleFiles("rc", "1.0.0-rc.10");
    files["charts/inari-console/values.yaml"] = "bundle:\n  tag: edge\n";
    const io = makeIo(lock, { files, bundleTags: ["inari-server-v1.0.0-rc.2", "inari-server-v2.0.0"] });
    await assert.rejects(resolveCandidate({ channel: "rc", lock }, io), /selected bundle RC not published/);
  });

  it("keeps explicit stable mode exact and independent of the RC lock", async () => {
    const stable = makeLock("stable");
    const result = await resolveCandidate({ channel: "stable", bundleRef: SHA.bundle }, makeIo(stable));
    assert.equal(result.channel, "stable");
    assert.equal(result.server.version, "4.2.0");
    assert.equal(result.agent.version, "0.7.0");
    assert.equal(result.console.version, "2.8.0");
  });

  it("does not allow scheduled stable fallback", async () => {
    await assert.rejects(resolveCandidate({ channel: "stable" }, makeIo(makeLock("stable"))), /explicit bundleRef/);
  });
});
