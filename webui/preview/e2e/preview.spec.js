const { test, expect } = require("@playwright/test");

test.describe("webui preview", () => {
  test("batch select: half state, full state, submit and toast", async ({ page }) => {
    await page.goto("/");
    await expect(page.locator("#preview-table")).toBeVisible();

    const rows = page.locator('#preview-table [data-ui-batch-row="preview-batch"]');
    await expect(rows).toHaveCount(3);
    await expect(rows.nth(2)).toBeDisabled();

    const headerAll = page.locator('#preview-table thead [data-ui-batch-all="preview-batch"]');
    const submit = page.locator('[data-ui-batch-submit][value="delete"]');
    const enable = page.locator('[data-ui-batch-submit][value="enable"]');
    const disable = page.locator('[data-ui-batch-submit][value="disable"]');
    const count = page.locator("[data-ui-batch-count]");

    await expect(page.locator(".ui-list-footer")).toBeVisible();
    await expect(submit).toBeDisabled();
    await expect(enable).toBeDisabled();
    await expect(disable).toBeDisabled();
    await expect(count).toHaveText("已选 0 条");

    await rows.nth(0).check();
    await expect(headerAll).toHaveJSProperty("indeterminate", true);
    await expect(headerAll).not.toBeChecked();
    await expect(submit).toBeEnabled();
    await expect(enable).toBeEnabled();
    await expect(disable).toBeEnabled();
    await expect(count).toHaveText("已选 1 条");

    await rows.nth(1).check();
    await expect(headerAll).toBeChecked();
    await expect(headerAll).toHaveJSProperty("indeterminate", false);
    await expect(count).toHaveText("已选 2 条");

    await rows.nth(1).uncheck();
    await expect(headerAll).toHaveJSProperty("indeterminate", true);
    await expect(count).toHaveText("已选 1 条");

    // Header "select all" must only select eligible rows (disabled row stays out).
    await headerAll.check();
    await expect(rows.nth(0)).toBeChecked();
    await expect(rows.nth(1)).toBeChecked();
    await expect(rows.nth(2)).not.toBeChecked();
    await expect(rows.nth(2)).toBeDisabled();
    await expect(count).toHaveText("已选 2 条");

    await headerAll.uncheck();
    await expect(rows.nth(0)).not.toBeChecked();
    await expect(rows.nth(1)).not.toBeChecked();
    await expect(count).toHaveText("已选 0 条");
    await expect(submit).toBeDisabled();

    await rows.nth(0).check();
    await submit.click();
    // confirm.js uses a styled native <dialog>, not window.confirm().
    const confirm = page.locator("dialog.ui-dialog", { has: page.locator('button[data-act="ok"]') });
    await expect(confirm).toBeVisible();
    await expect(confirm.locator(".modal-body")).toHaveText("确定删除选中的 1 条？");
    await confirm.locator('button[data-act="ok"]').click();
    await page.waitForURL("**/?toast=1");
    await expect(page.getByText("预览操作已提交")).toBeVisible();
  });

  test("batch action preserves submitter name and value", async ({ page }) => {
    await page.goto("/");
    const row = page.locator('#preview-table [data-ui-batch-row="preview-batch"]').nth(0);
    await row.check();
    const [request] = await Promise.all([
      page.waitForRequest((r) => r.method() === "POST" && r.url().includes("/preview/batch")),
      page.locator('[data-ui-batch-submit][value="enable"]').click(),
    ]);
    expect(request.postData() || "").toContain("batch_action=enable");
    await page.waitForURL("**/?toast=1");
  });

  test("inline list filter hides rows and keeps batch state in sync", async ({ page }) => {
    await page.goto("/");
    const rows = page.locator("#preview-table tbody tr[data-ui-row]");
    const search = page.locator('[data-ui-list-search="preview-table"]');

    await rows.nth(0).locator("[data-ui-batch-row]").check();
    await expect(page.locator("[data-ui-batch-count]")).toHaveText("已选 1 条");

    await search.fill("存储");
    await expect(rows.nth(0)).toBeHidden();
    await expect(rows.nth(1)).toBeHidden();
    await expect(rows.nth(2)).toBeVisible();
    // A row hidden by filtering must lose selection and update the count.
    await expect(page.locator("[data-ui-batch-count]")).toHaveText("已选 0 条");
    await expect(page.locator('[data-ui-batch-submit][value="delete"]')).toBeDisabled();

    await search.fill("");
    await expect(rows.nth(0)).toBeVisible();
    await expect(rows.nth(1)).toBeVisible();
    await expect(rows.nth(2)).toBeVisible();
  });

  test("page size change preserves query and updates pagination", async ({ page }) => {
    await page.goto("/?q=%E6%A0%B8%E5%BF%83");
    const pageSize = page.locator("[data-ui-page-size]");
    await expect(pageSize).toHaveValue("10");
    await Promise.all([
      page.waitForURL(/page_size=20/),
      pageSize.selectOption("20"),
    ]);
    await expect(page.locator("[data-ui-page-size]")).toHaveValue("20");
    await expect(page.locator(".ui-pagination-total")).toContainText("共 25 条");
    const url = new URL(page.url());
    expect(url.searchParams.get("page_size")).toBe("20");
    expect(url.searchParams.get("q")).toBe("核心");
    await expect(page.locator("#preview-table")).toContainText("核心交换机");
  });

  test("pagination links preserve query and move to the requested page", async ({ page }) => {
    await page.goto("/?page_size=20&q=%E6%A0%B8%E5%BF%83");
    await expect(page.locator('[aria-current="page"]')).toHaveText("1");
    await Promise.all([
      page.waitForURL(/page=2/),
      page.locator('.ui-pagination a[aria-label="下一页"]').click(),
    ]);
    const url = new URL(page.url());
    expect(url.searchParams.get("page")).toBe("2");
    expect(url.searchParams.get("page_size")).toBe("20");
    expect(url.searchParams.get("q")).toBe("核心");
    await expect(page.locator('[aria-current="page"]')).toHaveText("2");
  });

  test("dialog opens from a trigger and closes via close control", async ({ page }) => {
    await page.goto("/");
    const dialog = page.locator("#preview-dialog");
    await expect(dialog).not.toBeVisible();
    await page.locator('[data-dialog-open="preview-dialog"]').first().click();
    await expect(dialog).toBeVisible();
    await dialog.locator("[data-dialog-close]").first().click();
    await expect(dialog).not.toBeVisible();
  });

  test("task progress polls unified JSON and shows partial failure", async ({ page }) => {
    await page.goto("/");
    const card = page.locator('[data-task-progress="1"]');
    await expect(card).toBeVisible();
    await expect(card.locator("[data-task-status]")).toHaveText(/已完成 · 部分失败/, { timeout: 12000 });
    await expect(card.locator("[data-task-count]")).toHaveText("5 / 5");
    await expect(card.locator("[data-task-percent]")).toHaveText("100%");
    await expect(card.locator("[data-task-errors]")).toBeVisible();
    await expect(card.locator("[data-task-errors-title]")).toContainText("错误明细（1 条）");
    await expect(card.locator("[data-task-error-list]")).toContainText("第 3 行：地址格式不合法");
  });

  test("readonly preview has consistent 7 columns and no batch controls", async ({ page }) => {
    await page.goto("/?readonly=1");
    await expect(page.locator("#preview-table")).toBeVisible();
    await expect(page.locator('#preview-table thead th')).toHaveCount(7);
    await expect(page.locator("#preview-table tbody tr[data-ui-row]")).toHaveCount(3);
    for (let i = 0; i < 3; i++) {
      await expect(page.locator("#preview-table tbody tr[data-ui-row]").nth(i).locator("td")).toHaveCount(7);
    }
    await expect(page.locator('[data-ui-batch-row="preview-batch"]')).toHaveCount(0);
    await expect(page.locator('[data-ui-batch-form="preview-batch"]')).toHaveCount(0);
    await expect(page.getByText("只读列：7 列")).toBeVisible();
  });

  test("form submission shows a toast after redirect", async ({ page }) => {
    await page.goto("/");
    await page.locator("#preview-name").fill("预览设备");
    await Promise.all([
      page.waitForURL("**/?toast=1"),
      page.locator('button[type="submit"][form="preview-form"]').click(),
    ]);
    await expect(page.getByText("预览操作已提交")).toBeVisible();
  });

  test("toast renders three semantic tones with distinct colors", async ({ page }) => {
    const cases = [
      { tone: "success", cls: "success", color: "rgb(22, 163, 74)" },
      { tone: "error", cls: "error", color: "rgb(220, 38, 38)" },
      { tone: "warning", cls: "warn", color: "rgb(180, 83, 9)" },
    ];
    for (const c of cases) {
      await page.goto(`/?toast=${c.tone}`);
      const toast = page.locator(".toast-stack .ui-toast").first();
      await expect(toast).toBeVisible();
      await expect(toast).toHaveClass(new RegExp(c.cls));
      await expect(toast).toHaveCSS("border-left-color", c.color);
    }
  });

  test("responsive layouts keep table and shell usable", async ({ page }) => {
    const viewports = [
      { name: "desktop", width: 1280, height: 800 },
      { name: "tablet", width: 768, height: 1024 },
      { name: "mobile", width: 375, height: 667 },
    ];
    for (const vp of viewports) {
      await page.setViewportSize({ width: vp.width, height: vp.height });
      await page.goto("/");
      await expect(page.locator("#preview-table")).toBeVisible();
      await expect(page.locator("header.top")).toBeVisible();
      // 表格必须被约束在列表卡片内横向滚动，而不是撑破整页宽度。
      // 真正的横向滚动容器是卡片内的 .ui-table-wrap，卡片本身不滚动。
      const overflow = await page.evaluate(() => {
        const card = document.querySelector(".ui-list-card");
        const wrap = card ? card.querySelector(".ui-table-wrap") : null;
        return {
          pageOverflow:
            document.documentElement.scrollWidth - document.documentElement.clientWidth,
          cardScrollable: wrap ? wrap.scrollWidth > wrap.clientWidth : false,
        };
      });
      expect(overflow.pageOverflow).toBeLessThanOrEqual(1);
      if (vp.width <= 520) {
        expect(overflow.cardScrollable).toBe(true);
      }
    }
  });

  test("authed shell without nav has no top gap at tablet and mobile widths", async ({ page }) => {
    for (const width of [768, 375]) {
      await page.setViewportSize({ width, height: 800 });
      await page.goto("/?nonav=1");
      await expect(page.locator("header.top nav")).toHaveCount(0);
      // 980px 以下 AppBar 是 sticky（参与文档流），正文不应再保留 56px 固定偏移。
      await expect(page.locator("main.wrap")).toHaveCSS("margin-top", "0px");
    }
  });
});