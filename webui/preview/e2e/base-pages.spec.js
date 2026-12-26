// 真实 Base 页面的浏览器回归用例：备份页、系统设置页、列表页底部留白与 Shell 短页面滚动。
// 测试服务由 playwright.config.js 通过 tests/uitestserver 启动（默认 http://127.0.0.1:18099）。
const { test, expect } = require("@playwright/test");

const BASE_APP = process.env.BASE_APP_URL || "http://127.0.0.1:18099";
const ADMIN_USER = "admin";
const ADMIN_PASS = "UITest-Password-123";

async function login(page) {
  await page.goto(`${BASE_APP}/login`);
  await page.locator("#username").fill(ADMIN_USER);
  await page.locator("#password").fill(ADMIN_PASS);
  await page.locator('button[type="submit"]').click();
  await page.waitForURL((url) => !url.pathname.startsWith("/login"), { timeout: 15000 });
}

test.describe("Base pages", () => {
  test("backup page uses shared toolbar, table, footer, link actions and delete confirmation", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await login(page);
    await page.goto(`${BASE_APP}/admin/backups`);

    await expect(page.locator("[data-ui-backup-toolbar]")).toBeVisible();
    await expect(page.locator("[data-ui-backup-toolbar]")).toHaveClass(/ui-toolbar/);
    await expect(page.locator("[data-ui-backup-toolbar] .ui-toolbar-left")).toBeVisible();
    await expect(page.locator("[data-ui-backup-toolbar] .ui-card")).toHaveCount(0);
    const backupButton = page.locator("[data-ui-backup-toolbar] .ui-btn--primary");
    await expect(backupButton).toHaveText("立即备份");
    expect(await backupButton.evaluate((el) => el.getBoundingClientRect().height)).toBe(32);

    const listCard = page.locator(".ui-card.ui-list-card").first();
    await expect(listCard).toBeVisible();
    await expect(page.locator("#backups")).toBeVisible();
    await expect(page.locator("#backups tbody tr[data-ui-row]")).toHaveCount(10);
    await expect(page.locator(".ui-list-footer")).toBeVisible();
    await expect(page.locator(".ui-pagination-total")).toContainText("共 25 条");
    await expect(page.locator(".ui-batch-actions")).toBeVisible();

    const toolbarBox = await page.locator("[data-ui-backup-toolbar]").boundingBox();
    const cardBox = await listCard.boundingBox();
    expect(Math.abs(toolbarBox.x - cardBox.x)).toBeLessThanOrEqual(1);

    const firstRow = page.locator("#backups tbody tr[data-ui-row]").first();
    const download = firstRow.locator("a.ui-link-btn");
    const remove = firstRow.locator("button.ui-link-btn--danger");
    await expect(download).toHaveText("下载");
    await expect(remove).toHaveText("删除");
    expect(await download.evaluate((el) => el.getBoundingClientRect().height)).toBeLessThan(30);

    await remove.click();
    const confirm = page.locator("dialog.ui-dialog[open]");
    await expect(confirm).toBeVisible();
    await expect(confirm).toHaveAttribute("aria-labelledby", "confirm-dialog-title");
    await expect(page.getByRole("dialog", { name: "请确认" })).toBeVisible();
    await expect(confirm.locator(".modal-body")).toContainText("确认删除备份");
    await expect(confirm.locator('button[data-act="cancel"]')).toHaveText("取消");
    await expect(confirm.locator('button[data-act="ok"]')).toHaveText("确定");
    await confirm.locator('button[data-act="cancel"]').click();
    await expect(confirm).toHaveCount(0);
    await expect(page).toHaveURL(/\/admin\/backups$/);
    await expect(page.locator("#backups tbody tr[data-ui-row]")).toHaveCount(10);
  });

  test("settings page keeps frozen layout, sticky savebar and card radius", async ({ page }) => {
    await login(page);
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(`${BASE_APP}/admin/settings`);
      await expect(page.locator(".settings-shell")).toBeVisible();
      await expect(page.locator(".settings-group.ui-card").first()).toBeVisible();
      const expectedRadius = width > 760 ? "9px" : "10px";
      expect(await page.locator(".settings-group.ui-card").first().evaluate((el) => getComputedStyle(el).borderRadius)).toBe(expectedRadius);
      const savebar = page.locator(".settings-savebar");
      await expect(savebar).toBeVisible();
      await expect(savebar).toHaveCSS("position", "sticky");
      await expect(savebar).toHaveCSS("bottom", "12px");
      const savebarBox = await savebar.boundingBox();
      expect(savebarBox.y + savebarBox.height).toBeCloseTo(888, 0);
      expect(await page.locator(".settings-acts button").first().evaluate((el) => el.getBoundingClientRect().height)).toBe(38);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow).toBeLessThanOrEqual(1);
    }
  });

  test("ListFooter adds no extra mobile bottom padding and Shell short pages do not scroll", async ({ page }) => {
    await login(page);

    for (const width of [390, 375, 320]) {
      await page.setViewportSize({ width, height: 844 });
      for (const path of ["/admin/users", "/admin/tasks", "/admin/backups"]) {
        await page.goto(`${BASE_APP}${path}`);
        const m = await page.evaluate(() => {
          const wrap = document.querySelector(".wrap");
          return {
            paddingBottom: wrap ? getComputedStyle(wrap).paddingBottom : null,
            overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            innerHeight: window.innerHeight,
            docScroll: document.documentElement.scrollHeight,
          };
        });
        expect(m.paddingBottom, `${width}px ${path} wrap padding-bottom`).toBe("28px");
        expect(m.overflow, `${width}px ${path} page overflow`).toBeLessThanOrEqual(1);
        if (path !== "/admin/backups") {
          expect(m.docScroll, `${width}px ${path} short page scroll`).toBeLessThanOrEqual(m.innerHeight + 1);
        }
      }
    }

    await page.setViewportSize({ width: 1440, height: 900 });
    for (const path of ["/admin/users", "/admin/tasks"]) {
      await page.goto(`${BASE_APP}${path}`);
      const m = await page.evaluate(() => ({
        innerHeight: window.innerHeight,
        docScroll: document.documentElement.scrollHeight,
        bodyTop: document.body.getBoundingClientRect().top,
        wrapTop: document.querySelector(".wrap").getBoundingClientRect().top,
      }));
      expect(m.bodyTop, `${path} body top`).toBe(0);
      expect(m.wrapTop, `${path} wrap top`).toBe(56);
      expect(m.docScroll, `${path} short page should not add extra scroll`).toBeLessThanOrEqual(m.innerHeight + 1);
    }

    await page.goto(`${BASE_APP}/admin/users`);
    expect(await page.locator(".ui-card").first().evaluate((el) => getComputedStyle(el).borderRadius)).toBe("9px");
    await page.goto(`${BASE_APP}/admin/backups`);
    expect(await page.locator(".ui-card.ui-list-card").first().evaluate((el) => getComputedStyle(el).borderRadius)).toBe("9px");
  });
});