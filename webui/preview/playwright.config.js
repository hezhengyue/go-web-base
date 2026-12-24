// Playwright configuration for the webui preview gallery.
// Defaults to the bundled Chromium; set PLAYWRIGHT_CHANNEL (e.g. msedge) to
// use a locally installed browser instead of downloading one.
const { defineConfig } = require("@playwright/test");
const os = require("os");
const path = require("path");

module.exports = defineConfig({
  testDir: "./e2e",
  outputDir: path.join(os.tmpdir(), "webui-preview-test-results"),
  timeout: 30000,
  expect: { timeout: 8000 },
  reporter: [["list"]],
  use: {
    baseURL: process.env.PREVIEW_URL || "http://127.0.0.1:8099",
    channel: process.env.PLAYWRIGHT_CHANNEL,
    headless: true,
    trace: "retain-on-failure",
  },
  webServer: process.env.PREVIEW_URL
    ? undefined
    : {
        command: "go run .",
        url: "http://127.0.0.1:8099/",
        reuseExistingServer: true,
        timeout: 120000,
        env: { ...process.env, PREVIEW_ADDR: "127.0.0.1:8099" },
      },
});