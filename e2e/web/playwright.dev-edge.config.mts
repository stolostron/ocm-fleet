import { defineConfig, devices } from "@playwright/test";

// Configuration exclusively for the CI smoke of the local dev flow
// (`e2e/web/dev-edge/` specs). Playwright launches the real developer entry
// point, `npx nx run ocm-fleet:dev`, as its webServer: that command builds the
// Go dev edge, brings up the checkout-built AIO stack on 127.0.0.1:8444 when
// it is not running already, starts every Rspack dev server, and serves the
// console at the TLS origin below. The AIO stack outlives the run (like a
// developer's local stack); everything else shuts down with the test process.
//
// Deliberately separate from playwright.config.mts and its `tests/`
// directory: the specs here edit UI source code and must never run against
// the sandbox runner, which also owns host port 8085 for its own AIO
// container and would race the dev edge for it.

const baseURL = process.env["BASE_URL"] || "https://ocm-fleet.localhost:8085";

export default defineConfig({
  testDir: "./dev-edge",
  outputDir: "./test-results",
  reporter: [
    ["list"],
    ["html", { open: "never", outputFolder: "playwright-report" }],
  ],
  use: {
    baseURL,
    // Private sandbox CA: do not update-ca-trust on the runner or host.
    ignoreHTTPSErrors: true,
    trace: "on-first-retry",
    screenshot: "only-on-failure",
    video: "retain-on-failure",
  },
  projects: [
    {
      name: "chromium",
      use: { ...devices["Desktop Chrome"] },
    },
  ],
  webServer: {
    // The shell is implicit; Kind assets must fall back to AIO.
    command: "npx nx run ocm-fleet:dev --projects plugins",
    // Resolved against this config's directory: the workspace root, where
    // the ocm-fleet:dev target runs from.
    cwd: "../..",
    name: "ocm-fleet:dev",
    url: `${baseURL}/readyz`,
    ignoreHTTPSErrors: true,
    // The smoke must own the dev edge; a server already listening means the
    // topology under test is not this run's.
    reuseExistingServer: false,
    // Cold AIO startup plus three Rspack dev server compiles on a fresh CI
    // runner. dev-edge's own waits time out earlier with a specific message,
    // which stdout below surfaces.
    timeout: 600_000,
    // dev-edge reports AIO and per-server startup progress on stdout; it is
    // the main diagnostic surface when readiness times out.
    stdout: "pipe",
    // dev-edge traps SIGTERM, stops its dev servers and the edge, and exits;
    // a graceful stop keeps the workflow lifecycle bounded without orphans.
    gracefulShutdown: { signal: "SIGTERM", timeout: 10_000 },
  },
});
