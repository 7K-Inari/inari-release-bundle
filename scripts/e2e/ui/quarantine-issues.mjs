#!/usr/bin/env node
// GitHub-only quarantine policy automation (nightly, non-blocking).
//
// Maintainers open/dedupe `e2e-flake` issues with the test identity and Argo/S3
// evidence links. This script deliberately does not mine a replacement analytics
// backend. It retains the two portable policy duties:
//   1. EXPIRY: 14 days without human activity warns; 30 days escalates and adds
//      `quarantine-overdue`. Bot/sweep comments never reset the clock.
//   2. BUDGET: source-scanned quarantined-test counts update a pinned tracking
//      issue; the default budget is 10.
//
// Env: GITHUB_REPOSITORY + GH_TOKEN|GITHUB_TOKEN (issues:write), optional
// QUARANTINE_BUDGET and DRY_RUN=1. Section failures degrade to warnings so the
// nightly remains non-blocking. Pure decisions are exported for node:test.

import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

export const FLAKE_LABEL = "e2e-flake";
export const OVERDUE_LABEL = "quarantine-overdue";
export const BUDGET_LABEL = "quarantine-budget";
export const BUDGET_ISSUE_TITLE = "[quarantine-budget] Quarantined-test count";
export const WARN_AFTER_DAYS = 14;
export const ESCALATE_AFTER_DAYS = 30;
export const WARN_MARKER = "<!-- quarantine-sweep:warn-14d -->";
export const ESCALATION_MARKER = "<!-- quarantine-sweep:escalate-30d -->";
export const BUDGET_MARKER = "<!-- quarantine-sweep:budget -->";
export const BOT_AUTHOR = "github-actions[bot]";
export const DEFAULT_BUDGET = 10;

export function lastHumanActivity(issue, { botAuthor = BOT_AUTHOR } = {}) {
  let ts = Date.parse(issue.createdAt ?? "") || 0;
  for (const comment of issue.comments ?? []) {
    if (comment.author === botAuthor) continue;
    if ((comment.body ?? "").includes("quarantine-sweep:")) continue;
    const created = Date.parse(comment.createdAt ?? "");
    if (Number.isFinite(created) && created > ts) ts = created;
  }
  return ts;
}

export function planExpiryActions(
  issues,
  { now = new Date(), warnAfterDays = WARN_AFTER_DAYS, escalateAfterDays = ESCALATE_AFTER_DAYS, botAuthor = BOT_AUTHOR } = {},
) {
  const actions = [];
  for (const issue of issues) {
    if (issue.state !== "open") continue;
    const last = lastHumanActivity(issue, { botAuthor });
    const ageDays = Math.floor((now.getTime() - last) / 86400_000);
    const botComments = (issue.comments ?? []).filter((comment) => comment.author === botAuthor);
    const seenSince = (marker) =>
      botComments.some((comment) => (comment.body ?? "").includes(marker) && Date.parse(comment.createdAt ?? "") >= last);
    if (ageDays >= escalateAfterDays && !seenSince(ESCALATION_MARKER)) {
      actions.push({ action: "escalate", issueNumber: issue.number, ageDays, body: escalationComment(ageDays) });
    } else if (ageDays >= warnAfterDays && !seenSince(WARN_MARKER)) {
      actions.push({ action: "warn", issueNumber: issue.number, ageDays, body: warningComment(ageDays) });
    }
  }
  return actions;
}

function warningComment(ageDays) {
  return [
    WARN_MARKER,
    `⏰ Quarantined ${ageDays} days with no fix activity. At **30 days** this issue is escalated and the test must be fixed, re-scoped, or deleted. Any human comment here resets the clock.`,
  ].join("\n");
}

function escalationComment(ageDays) {
  return [
    ESCALATION_MARKER,
    `🚨 Quarantined ${ageDays} days with no fix activity — over the 30-day limit. **The test must now be fixed, re-scoped, or deleted**. Labeling \`quarantine-overdue\`. Any human comment resets the clock; remove the label when fixed or deleted.`,
  ].join("\n");
}

export function renderBudgetIssue({ counts, budget = DEFAULT_BUDGET, now = new Date() }) {
  const total = counts.playwright + counts.ginkgo;
  const over = total > budget;
  const lines = (counts.tests ?? []).map((test) => `- \`${test.location}\` — ${test.text}`);
  const body = [
    BUDGET_MARKER,
    `**Quarantined-test count: ${total} / budget ${budget}** — ${over ? "🔴 OVER BUDGET" : "🟢 within budget"}`,
    `_Updated ${now.toISOString()} by the nightly quarantine-sweep (docs/e2e/test-taxonomy.md §4.5)._`,
    "",
    "| Suite | Quarantined tests | Counting rule |",
    "|---|---|---|",
    `| Playwright (scripts/e2e/ui/specs) | ${counts.playwright} | \`@quarantine\` tags in spec titles |`,
    `| Ginkgo (scripts/e2e/stack) | ${counts.ginkgo} | \`LabelQuarantine\`/\`Label("quarantine")\` in specs |`,
    "",
    "Run history lives in Argo Workflows. Portable JUnit and raw evidence live in S3 at `e2e/<workflow-uid>/`; quarantine action and expiry live in GitHub Issues.",
    ...(lines.length ? ["", "**Currently quarantined:**", ...lines] : ["", "No quarantined tests. 🎉"]),
  ].join("\n");
  return { title: BUDGET_ISSUE_TITLE, body, over, total };
}

function gh(args) {
  return execFileSync("gh", args, { encoding: "utf8" });
}

function ghJson(args) {
  return JSON.parse(gh(args));
}

function listFlakeIssues(repo, state) {
  return ghJson([
    "issue", "list", "--repo", repo,
    "--label", FLAKE_LABEL, "--state", state, "--limit", "200",
    "--json", "number,title,state,createdAt",
  ]).map((issue) => ({
    number: issue.number,
    title: issue.title,
    state: issue.state.toLowerCase(),
    createdAt: issue.createdAt,
  }));
}

function listIssueComments(repo, issueNumber) {
  return ghJson(["api", `repos/${repo}/issues/${issueNumber}/comments`, "--paginate"]).map((comment) => ({
    author: comment.user?.login ?? "",
    createdAt: comment.created_at,
    body: comment.body ?? "",
  }));
}

function ensureLabels(repo, dryRun) {
  for (const [name, color, description] of [
    [FLAKE_LABEL, "d4c5f9", "Flaky/unstable e2e test with Argo/S3 evidence"],
    [OVERDUE_LABEL, "b60205", "Quarantined e2e test past the 30-day fix-or-delete limit"],
    [BUDGET_LABEL, "0e8a16", "Quarantined-test budget tracking"],
  ]) {
    if (dryRun) {
      console.log(`DRY_RUN: would ensure label ${name}`);
      continue;
    }
    gh(["label", "create", name, "--repo", repo, "--color", color, "--description", description, "--force"]);
  }
}

function applyExpiryActions(repo, actions, dryRun) {
  for (const action of actions) {
    if (dryRun) {
      console.log(`DRY_RUN: would ${action.action} #${action.issueNumber} (age ${action.ageDays}d)`);
      continue;
    }
    gh(["issue", "comment", String(action.issueNumber), "--repo", repo, "--body", action.body]);
    if (action.action === "escalate") {
      gh(["issue", "edit", String(action.issueNumber), "--repo", repo, "--add-label", OVERDUE_LABEL]);
    }
    console.log(`${action.action}d #${action.issueNumber} (age ${action.ageDays}d)`);
  }
}

function scanQuarantined(repoRoot) {
  const tests = [];
  let playwright = 0;
  let ginkgo = 0;
  const walk = function* (dir) {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const path = join(dir, entry.name);
      if (entry.isDirectory()) yield* walk(path);
      else yield path;
    }
  };
  const scan = (dir, fileRe, lineRe, suite) => {
    let base;
    try {
      base = join(repoRoot, dir);
      readdirSync(base);
    } catch {
      return;
    }
    for (const file of walk(base)) {
      if (!fileRe.test(file)) continue;
      const rel = file.slice(repoRoot.length + 1);
      readFileSync(file, "utf8").split("\n").forEach((text, index) => {
        if (!lineRe.test(text)) return;
        if (suite === "ginkgo") ginkgo += 1;
        else playwright += 1;
        tests.push({ suite, location: `${rel}:${index + 1}`, text: text.trim().slice(0, 120) });
      });
    }
  };
  scan("scripts/e2e/ui/specs", /\.spec\.ts$/, /@quarantine\b/, "playwright");
  scan("scripts/e2e/stack", /_test\.go$/, /LabelQuarantine\b|Label\("quarantine"\)/, "ginkgo");
  return { playwright, ginkgo, tests };
}

function findBudgetIssue(repo) {
  return ghJson([
    "issue", "list", "--repo", repo,
    "--label", BUDGET_LABEL, "--state", "open", "--limit", "20",
    "--json", "number,title,body",
  ]).find((issue) => issue.title === BUDGET_ISSUE_TITLE);
}

function applyBudgetIssue(repo, rendered, dryRun) {
  const existing = findBudgetIssue(repo);
  if (dryRun) {
    console.log(`DRY_RUN: would ${existing ? `update budget issue #${existing.number}` : "create+pin the budget issue"} (total ${rendered.total}${rendered.over ? " OVER BUDGET" : ""})`);
    return;
  }
  if (!existing) {
    const url = gh(["issue", "create", "--repo", repo, "--title", rendered.title, "--label", BUDGET_LABEL, "--body", rendered.body]).trim();
    const number = url.split("/").pop();
    try {
      gh(["api", `repos/${repo}/issues/${number}/pin`, "-X", "PUT"]);
    } catch {
      console.log(`note: could not pin issue #${number} (pin limit?) — leaving unpinned`);
    }
    console.log(`created budget issue: ${url}`);
    return undefined;
  }
  const normalize = (body) => (body ?? "").replace(/^_Updated .*$/m, "").trim();
  if (normalize(existing.body) !== normalize(rendered.body)) {
    gh(["issue", "edit", String(existing.number), "--repo", repo, "--body", rendered.body]);
    console.log(`updated budget issue #${existing.number} (total ${rendered.total})`);
  } else {
    console.log(`budget issue #${existing.number} unchanged (total ${rendered.total})`);
  }
  return existing.number;
}

async function main() {
  const repo = process.env.GITHUB_REPOSITORY;
  if (!repo || !(process.env.GITHUB_TOKEN || process.env.GH_TOKEN)) {
    console.error("quarantine-issues: GITHUB_REPOSITORY and GH_TOKEN (or GITHUB_TOKEN) are required");
    process.exit(1);
  }
  const dryRun = process.env.DRY_RUN === "1";
  const budget = Number.parseInt(process.env.QUARANTINE_BUDGET ?? "", 10) || DEFAULT_BUDGET;
  if (dryRun) console.log("DRY_RUN=1 — planning only, no GitHub mutations");

  const section = async (name, fn) => {
    try {
      await fn();
    } catch (error) {
      console.warn(`::warning::quarantine-sweep ${name} failed: ${error.message}`);
    }
  };

  await section("setup", async () => ensureLabels(repo, dryRun));
  await section("expiry", async () => {
    const issues = listFlakeIssues(repo, "open").map((issue) => ({
      ...issue,
      comments: listIssueComments(repo, issue.number),
    }));
    const actions = planExpiryActions(issues);
    if (actions.length === 0) {
      console.log(`no e2e-flake issue past the ${WARN_AFTER_DAYS}d mark (${issues.length} open)`);
      return;
    }
    applyExpiryActions(repo, actions, dryRun);
  });
  await section("budget", async () => {
    const repoRoot = fileURLToPath(new URL("../../..", import.meta.url));
    const counts = scanQuarantined(repoRoot);
    const rendered = renderBudgetIssue({ counts, budget });
    console.log(`quarantined tests: ${rendered.total} / budget ${budget}${rendered.over ? " — OVER BUDGET" : ""}`);
    const number = applyBudgetIssue(repo, rendered, dryRun);
    if (rendered.over && !dryRun && number) {
      gh([
        "issue", "comment", String(number), "--repo", repo,
        "--body",
        `🔴 Quarantined-test count is ${rendered.total}, over the budget of ${budget}. Fix or delete quarantined tests before adding new ones (docs/e2e/test-taxonomy.md §4.5).`,
      ]);
    }
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((error) => {
    console.warn(`::warning::quarantine-sweep failed: ${error.message}`);
    process.exit(0);
  });
}
