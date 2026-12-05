// The actual local Go application with a deterministic model endpoint.
import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./tests-editor",
  testMatch: "player.spec.ts",
  timeout: 60_000,
  expect: { timeout: 10_000 },
  use: { baseURL: "http://127.0.0.1:8081", trace: "retain-on-failure" },
  webServer: {
    command: "LOREFRAME_DEBUG_TRACE=1 sh tests-editor/serve-creator.sh",
    url: "http://127.0.0.1:8081/healthz",
    reuseExistingServer: false,
    timeout: 180_000,
  },
});
