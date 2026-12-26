// Playwright configuration for the webui preview gallery and Base UI pages.
// Defaults to the bundled Chromium; set PLAYWRIGHT_CHANNEL (e.g. msedge) to
// use a locally installed browser instead of downloading one.
const { defineConfig } = require("@playwright/test");
const path = require("path");

const repoRoot = path.resolve(__dirname, "../..");
const webServers = [];
if (!process.env.PREVIEW_URL) {
  webServers.push({
    command: "go run ./webui/preview",
    cwd: repoRoot,
    url: "http://127.0.0.1:8099/",
    reuseExistingServer: !process.env.CI,
    timeout: 120000,
    env: { ...process.env, PREVIEW_ADDR: "127.0.0.1:8099" },
  });
}
if (!process.env.BASE_APP_URL) {
  webServers.push({
    command: "go run ./tests/uitestserver",
    cwd: repoRoot,
    url: "http://127.0.0.1:18099/login",
    reuseExistingServer: !process.env.CI,
    timeout: 180000,
    env: { ...process.env, GOWEB_UITEST_ADDR: "127.0.0.1:18099" },
  });
}

module.exports = defineConfig({
  testDir: "./e2e",
  outputDir: path.join(__dirname, "test-results"),
  timeout: 30000,
  expect: { timeout: 8000 },
  reporter: [
    ["list"],
    ["html", { outputFolder: path.join(__dirname, "playwright-report"), open: "never" }],
  ],
  use: {
    baseURL: process.env.PREVIEW_URL || "http://127.0.0.1:8099",
    channel: process.env.PLAYWRIGHT_CHANNEL,
    headless: true,
    screenshot: "only-on-failure",
    trace: "retain-on-failure",
  },
  webServer: webServers.length ? webServers : undefined,
});