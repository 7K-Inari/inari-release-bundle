// CI overrides for the console UI e2e suite (release-e2e.yaml / Argo
// e2e-stack template). Serial workers + retries, full failure artifacts,
// portable JUnit + HTML + JSON reports archived to S3.

import { defineConfig } from "@playwright/test";

import base from "./playwright.config";

// M1W9: opt-in only from the chaos driver. Normal release/nightly/weekly UI
// runs have neither variable and retain the standard reporter set.
const CHAOS_REPORTER_ENABLED = Boolean(
  process.env.E2E_CHAOS_REPORTER && process.env.E2E_CHAOS_MARKER_FILE,
);

export default defineConfig({
  ...base,
  retries: 2,
  workers: 1,
  forbidOnly: true,
  reporter: [
    ["junit", { outputFile: "test-results/junit.xml" }],
    ["html", { outputFolder: "playwright-report", open: "never" }],
    ["json", { outputFile: "test-results/report.json" }],
    ...(CHAOS_REPORTER_ENABLED
      ? ([
          ["../chaos/reporter.mjs", { markerFile: process.env.E2E_CHAOS_MARKER_FILE }],
        ] as [string, Record<string, unknown>][])
      : []),
  ],
  use: {
    ...base.use,
    screenshot: "only-on-failure",
    video: "retain-on-failure",
    trace: "on-first-retry",
  },
});
