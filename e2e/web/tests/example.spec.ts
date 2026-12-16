import { expect, test } from "./fixtures";

test("should show console when already authenticated", async ({ page }) => {
  await page.goto("/app/");

  await expect(page.getByRole("link", { name: "Clusters" }), {
    message: "Expected 'Clusters' to be visible without hitting the login page",
  }).toBeVisible();
});

test("opens the OCM plugin from the Hubs navigation link", async ({ page }) => {
  await page.goto("/app/");
  await page.getByRole("link", { name: "Hubs", exact: true }).click();
  await expect(
    page.getByRole("heading", { level: 1, name: "Hubs" }),
  ).toBeVisible();
  await expect(
    page.getByRole("heading", { name: "No hub is connected" }),
  ).toBeVisible();
});
