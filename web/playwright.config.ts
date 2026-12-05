import { defineConfig } from "@playwright/test";

// Browser-level renderer checks (real layout, real image loading,
// pointer hit testing). The webServer builds the demo harness and
// serves it with vite preview; the Chromium binaries come from the
// standard Playwright install. Run with `npm run test:e2e` after
// `npm install`.
export default defineConfig({
  testDir: "./tests",
  timeout: 30_000,
  expect: {
    timeout: 5_000,
  },
  use: {
    baseURL: "http://127.0.0.1:4173",
    trace: "retain-on-failure",
  },
  webServer: {
    // Bind IPv4 explicitly: vite preview defaults to the IPv6
    // localhost, which the 127.0.0.1 readiness probe never reaches.
    command:
      "npm run build && npm run preview -- --port 4173 --strictPort --host 127.0.0.1",
    url: "http://127.0.0.1:4173/",
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
  },
});
