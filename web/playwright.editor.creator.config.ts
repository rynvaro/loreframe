import { defineConfig } from "@playwright/test";

// Browser-level creator checks against the real Go service serving
// the real built web app, with the fake provider as the model
// backend (see tests-editor/serve-creator.sh): loopback only,
// throwaway database, fake provider key (no real provider). Run
// with `npm run test:e2e:editor:creator` after `npm install`.
export default defineConfig({
  testDir: "./tests-editor",
  testMatch: ["creator.spec.ts", "creator-activity.spec.ts", "generation.spec.ts", "asset-choice.spec.ts", "studio-workspace.spec.ts", "story-draft-ai.spec.ts"],
  timeout: 60_000,
  expect: {
    timeout: 10_000,
  },
  use: {
    baseURL: "http://127.0.0.1:8081",
    trace: "retain-on-failure",
  },
  webServer: {
    command: "sh tests-editor/serve-creator.sh",
    url: "http://127.0.0.1:8081/healthz",
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
  },
});
