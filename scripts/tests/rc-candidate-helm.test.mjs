import assert from "node:assert/strict";
import { execFile as execFileCallback } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFile, mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { before, describe, it } from "node:test";

import * as candidateTools from "../rc-candidate.mjs";

const execFile = promisify(execFileCallback);
const HELM_VERSION = /^v4\.3\.1(?:\+|$)/;

async function run(command, args, options = {}) {
  const { stdout } = await execFile(command, args, { maxBuffer: 16 * 1024 * 1024, ...options });
  return stdout.trim();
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
  await execFile("git", ["-C", directory, "commit", "--quiet", "-m", "test: chart fixture"], {
    env: {
      ...process.env,
      GIT_AUTHOR_DATE: "2000-01-01T00:00:00Z",
      GIT_COMMITTER_DATE: "2000-01-01T00:00:00Z",
    },
  });
  return { directory, ref: await run("git", ["-C", directory, "rev-parse", "HEAD"]) };
}

describe("real Helm candidate packaging test seam", () => {
  before(async () => {
    assert.match(await run("helm", ["version", "--short"]), HELM_VERSION, "the real-Helm regression requires Helm v4.3.1");
  });

  it("exposes the production IO factory to the regression harness", () => {
    assert.equal(typeof candidateTools.makeIo, "function");
  });

  it("observes the exact hashed package after hashing and still cleans its checkout", async () => {
    assert.equal(typeof candidateTools.makeIo, "function");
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
