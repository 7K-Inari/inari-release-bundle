// Unit tests for GitHub-only quarantine expiry and budget policy.
import assert from "node:assert/strict";
import { describe, it } from "node:test";

import {
  BOT_AUTHOR,
  ESCALATION_MARKER,
  WARN_AFTER_DAYS,
  WARN_MARKER,
  lastHumanActivity,
  planExpiryActions,
  renderBudgetIssue,
} from "./quarantine-issues.mjs";

const NOW = new Date("2026-11-07T00:00:00Z");
const daysAgo = (n) => new Date(NOW.getTime() - n * 86400_000).toISOString();

describe("lastHumanActivity", () => {
  it("uses the issue creation date when there are no comments", () => {
    const issue = { createdAt: daysAgo(20), comments: [] };
    assert.equal(lastHumanActivity(issue), Date.parse(daysAgo(20)));
  });

  it("ignores bot comments and sweep markers", () => {
    const issue = {
      createdAt: daysAgo(20),
      comments: [
        { author: BOT_AUTHOR, createdAt: daysAgo(1), body: "automated expiry notice" },
        { author: "alice", createdAt: daysAgo(2), body: `${WARN_MARKER}\nhuman quoting the marker` },
      ],
    };
    assert.equal(lastHumanActivity(issue), Date.parse(daysAgo(20)));
  });

  it("a human comment resets the clock", () => {
    const issue = {
      createdAt: daysAgo(20),
      comments: [{ author: "alice", createdAt: daysAgo(3), body: "looking into it" }],
    };
    assert.equal(lastHumanActivity(issue), Date.parse(daysAgo(3)));
  });
});

describe("planExpiryActions", () => {
  const openIssue = (createdDaysAgo, comments = []) => ({
    number: 10,
    title: "[flake] x — y",
    state: "open",
    createdAt: daysAgo(createdDaysAgo),
    comments,
  });
  const botComment = (daysAgoN, body) => ({ author: BOT_AUTHOR, createdAt: daysAgo(daysAgoN), body });

  it("warns once at 14 days of human silence", () => {
    const actions = planExpiryActions([openIssue(15)], { now: NOW });
    assert.equal(actions.length, 1);
    assert.equal(actions[0].action, "warn");
    assert.ok(actions[0].body.includes(WARN_MARKER));
  });

  it("does not warn twice for the same human-activity epoch", () => {
    const issue = openIssue(20, [botComment(4, `${WARN_MARKER}\n…`)]);
    assert.deepEqual(planExpiryActions([issue], { now: NOW }), []);
  });

  it("escalates at 30 days and adds the overdue label action", () => {
    const actions = planExpiryActions([openIssue(31, [botComment(10, `${WARN_MARKER}\n…`)])], { now: NOW });
    assert.equal(actions.length, 1);
    assert.equal(actions[0].action, "escalate");
    assert.ok(actions[0].body.includes(ESCALATION_MARKER));
    assert.ok(actions[0].body.includes("quarantine-overdue"));
  });

  it("a human comment resets both warning and escalation", () => {
    const issue = openIssue(40, [
      botComment(20, `${WARN_MARKER}\n…`),
      botComment(9, `${ESCALATION_MARKER}\n…`),
      { author: "alice", createdAt: daysAgo(5), body: "fix in progress" },
    ]);
    assert.deepEqual(planExpiryActions([issue], { now: NOW }), []);
  });

  it("re-warns when the issue goes quiet again after a human comment", () => {
    const issue = openIssue(40, [
      botComment(25, `${WARN_MARKER}\n…`),
      { author: "alice", createdAt: daysAgo(16), body: "fix in progress" },
    ]);
    const actions = planExpiryActions([issue], { now: NOW });
    assert.equal(actions.length, 1);
    assert.equal(actions[0].action, "warn");
  });

  it("ignores closed issues", () => {
    const issue = { ...openIssue(40), state: "closed" };
    assert.deepEqual(planExpiryActions([issue], { now: NOW }), []);
  });

  it("exports the documented warning threshold", () => {
    assert.equal(WARN_AFTER_DAYS, 14);
  });
});

describe("renderBudgetIssue", () => {
  it("renders counts, budget status, per-test list, and portable evidence locations", () => {
    const r = renderBudgetIssue({
      counts: {
        playwright: 3,
        ginkgo: 1,
        tests: [{ suite: "playwright", location: "specs/a.spec.ts:10", text: "test(… @quarantine …)" }],
      },
      budget: 10,
      now: NOW,
    });
    assert.equal(r.total, 4);
    assert.equal(r.over, false);
    assert.ok(r.body.includes("4 / budget 10"));
    assert.ok(r.body.includes("specs/a.spec.ts:10"));
    assert.ok(r.body.includes("Argo Workflows"));
    assert.ok(r.body.includes("e2e/<workflow-uid>/"));
    assert.ok(!r.body.toLowerCase().includes("reportportal"));
  });

  it("flags over-budget", () => {
    const r = renderBudgetIssue({ counts: { playwright: 9, ginkgo: 2, tests: [] }, budget: 10, now: NOW });
    assert.equal(r.over, true);
    assert.ok(r.body.includes("OVER BUDGET"));
  });
});
