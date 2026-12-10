import { expect, type Page, test } from "@playwright/test";
import fs from "fs";
import path from "path";

import { fillDexLogin } from "../../shared/dex-login";
import { OPERATOR } from "../../shared/personas";

// CI smoke for the developer flow that runs behind the TLS dev edge
// (`npx nx run ocm-fleet:dev`, started by playwright.dev-edge.config.mts as
// the webServer). Spec files here never run against the baked-AIO suites:
// this file edits UI source code, and the sandbox runner expects the dev
// edge's port to be free for its own AIO container.
//
// Proof covered, once, in Chromium: a real Dex login through the edge, the
// Overview setup checklist visible, the console document served over HTTP/2,
// and a source edit hot-applied into the live DOM (remote HMR via the edge's
// WebSocket) without a document reload. The edit targets the checklist card
// title, a single stable text node rendered by a separately-compiled plugin
// remote, so the update exercises the complete chain: watcher -> Rspack
// rebuild -> edge-routed WebSocket -> module federation React refresh.
//
// The spec rewrites extensions/core/client source in this checkout and
// restores the exact original bytes in a finally block. CI runs it on a
// throwaway runner checkout; locally the restore keeps the tree clean if the
// run is not force-killed mid-edit.

const workspaceRoot = path.join(__dirname, "..", "..", "..");
const checklistSource = path.join(
  workspaceRoot,
  "extensions/core/client/src/plugins/overview-plugin/SetupChecklist.tsx",
);
const sourceTitle = "<SplitItem isFilled>Getting started</SplitItem>";
const hotTitleText = "Getting started (dev-edge smoke)";

// Until the shell claim is active, AIO may return the packaged console with
// status 200. Wait for Rspack's no-store response before loading the page.
async function devConsoleIsReady(page: Page): Promise<boolean> {
  try {
    const response = await page.request.get("/app/", { timeout: 30_000 });
    try {
      return (
        response.ok() && response.headers()["cache-control"] === "no-store"
      );
    } finally {
      await response.dispose();
    }
  } catch {
    // Cold compilation can hold the request until the next poll attempt.
    return false;
  }
}

test("remote HMR updates the overview checklist without reloading the document", async ({
  page,
}) => {
  // Leave room for the console poll, login, Overview and refresh checks,
  // plus navigation and asset requests.
  test.setTimeout(600_000);
  page.setDefaultTimeout(60_000);

  const pluginAssetFailures: string[] = [];
  page.on("response", (response) => {
    const path = new URL(response.url()).pathname;
    if (path.startsWith("/app/plugins/") && response.status() >= 400) {
      pluginAssetFailures.push(`${response.status()} ${path}`);
    }
  });

  await expect
    .poll(() => devConsoleIsReady(page), {
      timeout: 120_000,
      message:
        "the dev edge never served the console document at /app/ — check [ocm-fleet:dev] output for dev server compile failures or an inactive /app/ route",
    })
    .toBe(true);

  await expect(
    await page.request.get("/api/ui/config", { timeout: 30_000 }),
    "AIO must serve UI config before the browser starts Dex login",
  ).toBeOK();
  await page.goto("/app/", { waitUntil: "domcontentloaded", timeout: 30_000 });
  await fillDexLogin(page, OPERATOR);
  await expect(
    page.getByRole("button", { name: OPERATOR.usernameLabel }),
    `expected masthead to show "${OPERATOR.usernameLabel}" after the real Dex login`,
  ).toBeVisible({ timeout: 60_000 });

  // Landing on /app/ navigates to the Overview dashboard, which renders the
  // setup checklist card this spec hot-reloads. Scope locators to the card so
  // unrelated dashboard text cannot satisfy the assertions.
  const checklist = page.locator(".ocm-fleet-overview-checklist");
  const originalTitle = checklist.getByText("Getting started", { exact: true });
  await expect(
    originalTitle,
    "expected the Overview setup checklist to be visible after login",
  ).toBeVisible({ timeout: 60_000 });

  const observed = await page.evaluate(() => {
    const navigation = performance.getEntriesByType("navigation")[0] as
      PerformanceNavigationTiming | undefined;
    return {
      nextHopProtocol: navigation?.nextHopProtocol ?? "",
      timeOrigin: performance.timeOrigin,
    };
  });
  // The dev edge terminates TLS directly (Go http.Server with h2); anything
  // else means the browser is not negotiating HTTP/2 with the edge.
  expect(
    observed.nextHopProtocol,
    "the console document must be served over HTTP/2 through the dev edge",
  ).toBe("h2");

  await expect(
    await page.request.get("/app/plugins/kind/kind-plugin-manifest.json"),
    "unselected Kind assets should still be served by AIO",
  ).toBeOK();

  for (const asset of ["/app/", "/app/main.js"]) {
    const response = await page.request.get(asset);
    await expect(response).toBeOK();
    expect(response.headers()["cache-control"], asset).toBe("no-store");
  }

  const original = fs.readFileSync(checklistSource, "utf8");
  expect(
    original.split(sourceTitle).length - 1,
    `${checklistSource} must contain the checklist title line exactly once to patch it safely`,
  ).toBe(1);

  try {
    const hotSourceTitle = sourceTitle.replace("Getting started", hotTitleText);
    fs.writeFileSync(
      checklistSource,
      original.replace(sourceTitle, hotSourceTitle),
    );

    // The edit ripples through the plugin dev server, its edge-routed WebSocket
    // connection, and the shell's module federation runtime. React Fast
    // Refresh renders the new title in place; follow-up assertions prove the
    // update was applied to the same document.
    await expect(
      checklist.getByText(hotTitleText, { exact: true }),
      "expected the edited checklist title to appear in the live DOM (remote HMR through the dev edge)",
    ).toBeVisible({ timeout: 120_000 });
    await expect(originalTitle).toHaveCount(0);

    const timeOriginAfter = await page.evaluate(() => performance.timeOrigin);
    expect(
      timeOriginAfter,
      "performance.timeOrigin changed: a source edit must hot-apply without a document reload",
    ).toBe(observed.timeOrigin);
    expect(pluginAssetFailures, "plugin asset requests must succeed").toEqual(
      [],
    );
  } finally {
    fs.writeFileSync(checklistSource, original);
  }
});
