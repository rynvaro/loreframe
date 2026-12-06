import { defineConfig } from "@playwright/test";

// Browser-level editor checks against the real Go service serving
// the real built web app (see tests-editor/serve.sh): loopback only,
// throwaway database, offline mode (no model). Run with
// `npm run test:e2e:editor` after `npm install`.
export default defineConfig({
  testDir: "./tests-editor",
  // The creator spec needs the fake provider backend; it runs under
  // the creator config (test:e2e:editor:creator), not this offline
  // one.
  testIgnore: ["creator.spec.ts", "player.spec.ts", "asset-choice.spec.ts", "generation.spec.ts", "studio-workspace.spec.ts", "story-draft-ai.spec.ts"],
  timeout: 30_000,
  expect: {
    timeout: 5_000,
  },
  use: {
    baseURL: "http://127.0.0.1:8080",
    trace: "retain-on-failure",
  },
  webServer: {
    command: "sh tests-editor/serve.sh",
    url: "http://127.0.0.1:8080/healthz",
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
  },
});
