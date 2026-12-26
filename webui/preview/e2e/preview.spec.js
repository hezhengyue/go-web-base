const fs = require("fs");
const path = require("path");
const { test, expect } = require("@playwright/test");

async function captureIfRequested(page, name) {
  const dir = process.env.FORM_FOOTER_SCREENSHOT_DIR;
  if (!dir) return;
  fs.mkdirSync(dir, { recursive: true });
  await page.screenshot({ path: path.join(dir, name) });
}

async function standardFormMetrics(page) {
  return page.evaluate(() => {
    const footer = document.querySelector(".ui-form-footer");
    const card = document.querySelector("[data-ui-standard-form-page] .ui-card");
    const copy = footer.querySelector(".ui-form-footer-copy");
    const actions = footer.querySelector(".ui-form-footer-actions");
    const buttons = Array.from(actions.querySelectorAll("a, button"));
    const f = footer.getBoundingClientRect();
    const c = card.getBoundingClientRect();
    const cp = copy.getBoundingClientRect();
    const a = actions.getBoundingClientRect();
    return {
      innerHeight: window.innerHeight,
      innerWidth: window.innerWidth,
      scrollHeight: document.documentElement.scrollHeight,
      pageOverflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      footerInsideCard: Boolean(footer.closest(".ui-card")),
      cardBottom: c.bottom,
      footerTop: f.top,
      footerBottom: f.bottom,
      footerLeft: f.left,
      footerRight: f.right,
      copyTop: cp.top,
      copyBottom: cp.bottom,
      copyRight: cp.right,
      actionsTop: a.top,
      actionsLeft: a.left,
      actionsRight: a.right,
      actionsBottom: a.bottom,
      buttons: buttons.map((b) => {
        const r = b.getBoundingClientRect();
        return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, height: r.height };
      }),
    };
  });
}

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

    // Zero match: shared empty state appears with correct colspan and batch controls are disabled.
    await search.fill("不存在的设备名称");
    await expect(rows.nth(0)).toBeHidden();
    await expect(rows.nth(1)).toBeHidden();
    await expect(rows.nth(2)).toBeHidden();
    const emptyRow = page.locator('#preview-table tbody tr[data-ui-filter-empty]');
    await expect(emptyRow).toBeVisible();
    await expect(emptyRow).toContainText("没有找到匹配的数据");
    await expect(emptyRow).toContainText("请检查搜索内容，或清空搜索条件。");
    await expect(emptyRow.locator("td")).toHaveAttribute("colspan", "8");
    const emptyState = emptyRow.locator(".ui-empty-state.ui-empty-state--compact");
    await expect(emptyState).toBeVisible();
    await expect(emptyState).toHaveAttribute("role", "status");
    await expect(emptyState).toHaveAttribute("aria-live", "polite");
    await expect(page.locator("[data-ui-batch-count]")).toHaveText("已选 0 条");
    await expect(page.locator('#preview-table thead [data-ui-batch-all="preview-batch"]')).toBeDisabled();
    await expect(page.locator('[data-ui-batch-submit][value="delete"]')).toBeDisabled();

    // Clearing restores rows, hides the empty state and re-enables batch selection.
    await search.fill("");
    await expect(rows.nth(0)).toBeVisible();
    await expect(rows.nth(1)).toBeVisible();
    await expect(rows.nth(2)).toBeVisible();
    await expect(emptyRow).toBeHidden();
    await expect(page.locator('#preview-table thead [data-ui-batch-all="preview-batch"]')).toBeEnabled();
    await rows.nth(1).locator('[data-ui-batch-row="preview-batch"]').check();
    await expect(page.locator("[data-ui-batch-count]")).toHaveText("已选 1 条");
    await expect(page.locator('[data-ui-batch-submit][value="delete"]')).toBeEnabled();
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

test.describe("standard pages", () => {
  test("standard list demonstrates search, actions-only toolbar, row actions, batch and pagination", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/standards/list");
    await expect(page.locator("[data-ui-standard-list-page]")).toBeVisible();
    // 真实 Base 列表页直接挂在 Shell 主内容区；标准列表示例同样不额外包 .page-mid。
    await expect(page.locator("[data-ui-standard-list-page]")).not.toHaveClass(/page-mid/);
    await expect(page.locator('[data-ui-standard-list="search"] [data-ui-list-toolbar]')).toBeVisible();
    await expect(page.locator("#standards-list-table thead th")).toHaveCount(8);
    await expect(page.locator("#standards-list-table tbody tr[data-ui-row]")).toHaveCount(3);
    await expect(page.locator("#standards-list-table .ui-link-btn")).toHaveCount(6);
    await expect(page.locator('[data-ui-batch-form="standards-list-batch"]')).toBeVisible();
    await expect(page.locator(".ui-pagination-total")).toContainText("共 25 条");
    await expect(page.locator(".ui-pagination-size")).toBeVisible();

    const rows = page.locator("#standards-list-table tbody tr[data-ui-row]");
    await rows.nth(0).locator("[data-ui-batch-row]").check();
    await expect(page.locator('[data-ui-batch-form="standards-list-batch"] [data-ui-batch-count]')).toHaveText("已选 1 条");
    await expect(page.locator('[data-ui-batch-submit][value="delete"]')).toBeEnabled();
    await page.locator('[data-ui-list-search="standards-list-table"]').fill("存储");
    await expect(rows.nth(0)).toBeHidden();
    await expect(rows.nth(1)).toBeHidden();
    await expect(rows.nth(2)).toBeVisible();
    await expect(page.locator('[data-ui-batch-count]')).toHaveText("已选 0 条");
    const listSearch = page.locator('[data-ui-list-search="standards-list-table"]');
    await listSearch.fill("完全没有匹配");
    await expect(rows.nth(0)).toBeHidden();
    await expect(rows.nth(1)).toBeHidden();
    await expect(rows.nth(2)).toBeHidden();
    const listEmpty = page.locator('#standards-list-table tbody tr[data-ui-filter-empty]');
    await expect(listEmpty).toBeVisible();
    await expect(listEmpty).toContainText("没有找到匹配的数据");
    await expect(listEmpty.locator("td")).toHaveAttribute("colspan", "8");
    await expect(page.locator('#standards-list-table thead [data-ui-batch-all="standards-list-batch"]')).toBeDisabled();
    await listSearch.fill("");
    await expect(rows.nth(0)).toBeVisible();
    await expect(rows.nth(1)).toBeVisible();
    await expect(rows.nth(2)).toBeVisible();
    await expect(listEmpty).toBeHidden();
    await expect(page.locator('#standards-list-table thead [data-ui-batch-all="standards-list-batch"]')).toBeEnabled();

    const actionToolbar = page.locator("[data-ui-standard-action-toolbar]");
    await expect(actionToolbar).toBeVisible();
    await expect(actionToolbar.locator("input")).toHaveCount(0);
    await expect(actionToolbar.getByRole("link", { name: "新建角色" })).toBeVisible();
    await expect(actionToolbar.getByRole("link", { name: "导出" })).toBeVisible();
    await expect(page.locator("#standards-action-table tbody tr[data-ui-row]")).toHaveCount(2);
    await expect(page.locator("#standards-action-table .ui-link-btn")).toHaveCount(2);
  });

  test("standard detail shows header, info card, status, related records and return footer", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/standards/detail");
    await expect(page.locator("[data-ui-standard-detail-page]")).toBeVisible();
    await expect(page.locator("table.kv")).toContainText("核心交换机");
    await expect(page.locator("table.kv .ui-status-inline")).toContainText("启用中");
    await expect(page.locator("#standards-detail-records tbody tr[data-ui-row]")).toHaveCount(3);
    const footer = page.locator(".ui-form-footer");
    await expect(footer).toBeVisible();
    await expect(footer.locator('a[href="/standards/list"]')).toHaveText("返回列表");
    await expect(footer.locator('button[type="submit"]')).toHaveCount(0);
    await expect(footer.locator(".ui-form-footer-copy")).toContainText("设备详情");
  });

  test("standard dialog uses FormField, Actions slot and submits Body form via form attribute", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/standards/dialog");
    const dialog = page.locator("#standard-dialog");
    await expect(dialog).not.toBeVisible();
    await expect(dialog).toHaveAttribute("aria-labelledby", "standard-dialog-title");
    await expect(dialog.locator("#standard-dialog-title")).toHaveText("编辑设备信息");
    const field = dialog.locator(".field.ui-field");
    await expect(field).toHaveCount(1);
    await expect(field.locator('label[for="standard-dialog-name"]')).toContainText("设备名称");
    await expect(field.locator(".ui-field-hint")).toContainText("通过 form 属性提交");
    await expect(dialog.locator("#standard-dialog-name")).toHaveAttribute("required", "");
    const actions = dialog.locator(".modal-acts");
    await expect(actions.locator('[data-dialog-close]')).toHaveText("取消");
    const save = actions.locator('button[type="submit"][form="standard-dialog-form"]');
    await expect(save).toHaveText("保存");
    await expect(dialog.locator("#standard-dialog-form")).toHaveCount(1);

    await page.locator('[data-dialog-open="standard-dialog"]').click();
    await expect(dialog).toBeVisible();
    await expect(page.getByRole("dialog", { name: "编辑设备信息" })).toBeVisible();
    const focused = await page.evaluate(() => !!document.activeElement.closest("dialog"));
    expect(focused).toBe(true);
    await page.locator("#standard-dialog-name").fill("弹窗核心交换机");
    const [request] = await Promise.all([
      page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/standards/dialog")),
      save.click(),
    ]);
    const body = request.postData() || "";
    expect(body).toContain("name=");
    expect(body).toContain("_csrf=preview-csrf");
    await page.waitForURL(/\/standards\/dialog\?submitted=1/);
    await expect(page.locator(".toast-stack .ui-toast")).toContainText("标准弹窗已提交");
  });

  test("standard dialog traps keyboard focus and closes with Escape", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/standards/dialog");
    const dialog = page.locator("#standard-dialog");
    await page.locator('[data-dialog-open="standard-dialog"]').click();
    await expect(dialog).toBeVisible();
    const activeState = () => page.evaluate(() => {
      const el = document.activeElement;
      return {
        tag: el ? el.tagName : "",
        id: el ? el.id : "",
        inDialog: !!(el && el.closest("dialog")),
        isOpener: !!(el && el.matches('[data-dialog-open="standard-dialog"]')),
      };
    });
    expect((await activeState()).inDialog).toBe(true);
    let inDialogSteps = 0;
    for (let i = 0; i < 4; i++) {
      await page.keyboard.press("Tab");
      const state = await activeState();
      expect(state.isOpener, `Tab ${i + 1} should not move focus to background opener`).toBe(false);
      expect(state.inDialog || state.tag === "BODY", `Tab ${i + 1} should stay within modal dialog controls`).toBe(true);
      if (state.inDialog) inDialogSteps++;
    }
    expect(inDialogSteps).toBeGreaterThanOrEqual(3);
    await expect(dialog.locator(".modal-acts button")).toHaveCount(2);
    await expect(dialog.locator(".modal-acts button").first()).toBeVisible();
    await expect(dialog.locator(".modal-acts button").last()).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();
  });

  test("standard list, detail and dialog stay within narrow viewports", async ({ page }) => {
    test.setTimeout(60000);
    for (const width of [1440, 1024, 390, 375, 320]) {
      await page.setViewportSize({ width, height: 844 });
      for (const path of ["/standards/list", "/standards/detail", "/standards/dialog"]) {
        await page.goto(path);
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
        expect(overflow, `${width}px ${path} page overflow`).toBeLessThanOrEqual(1);
      }
      await page.goto("/standards/dialog");
      await page.locator('[data-dialog-open="standard-dialog"]').click();
      const box = await page.locator("#standard-dialog .modal-card").boundingBox();
      expect(box, `${width}px dialog visible box`).not.toBeNull();
      if (box) {
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(width + 1);
      }
      const actionButtons = page.locator("#standard-dialog .modal-acts button");
      await expect(actionButtons).toHaveCount(2);
      for (let i = 0; i < 2; i++) {
        const btn = await actionButtons.nth(i).boundingBox();
        expect(btn, `${width}px dialog action ${i} box`).not.toBeNull();
        if (btn) {
          expect(btn.x).toBeGreaterThanOrEqual(0);
          expect(btn.x + btn.width).toBeLessThanOrEqual(width + 1);
          expect(btn.y + btn.height).toBeLessThanOrEqual(844 + 1);
        }
      }
    }
  });

  test("cards and list cards share the same radius token on desktop and mobile", async ({ page }) => {
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      const expected = width > 760 ? "9px" : "10px";
      await page.goto("/standards/list");
      const listRadius = await page.locator(".ui-card.ui-list-card").first().evaluate((el) => getComputedStyle(el).borderRadius);
      expect(listRadius, `${width}px list card radius`).toBe(expected);
      await page.goto("/standards/detail");
      const plainRadius = await page.locator(".ui-card").first().evaluate((el) => getComputedStyle(el).borderRadius);
      expect(plainRadius, `${width}px plain card radius`).toBe(expected);
      expect(listRadius, `${width}px list card matches plain card`).toBe(plainRadius);
      await page.goto("/standards/form?variant=short");
      expect(await page.locator(".ui-card").first().evaluate((el) => getComputedStyle(el).borderRadius)).toBe(expected);
    }
  });

  test("short pages do not add extra document scroll and list footer adds no extra mobile padding", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    for (const path of ["/standards/detail", "/standards/form?variant=short"]) {
      await page.goto(path);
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
    await page.setViewportSize({ width: 390, height: 844 });
    for (const path of ["/standards/list", "/standards/detail"]) {
      await page.goto(path);
      expect(await page.locator(".wrap").evaluate((el) => getComputedStyle(el).paddingBottom), `${path} mobile wrap padding-bottom`).toBe("28px");
    }
  });
});

test.describe("standard form footer", () => {
  test("short form stays in flow, shows copy left and actions right", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/standards/form?variant=short");
    const footer = page.locator(".ui-form-footer");
    await expect(footer).toBeVisible();
    await expect(footer.locator(".ui-form-footer-copy")).toContainText("标准表单保存栏");
    await expect(footer.locator('button[type="submit"][form="standards-form"]')).toHaveText("保存");
    await expect(footer.locator('a[href="/standards/form?variant=short"]')).toHaveText("返回");

    const m = await standardFormMetrics(page);
    expect(m.footerInsideCard).toBe(false);
    expect(m.pageOverflow).toBeLessThanOrEqual(1);
    // 短表单：保存栏自然跟在卡片之后，不贴视口底部悬空。
    // 注意：Shell 已登录布局本身带有 56px 顶部偏移 + body min-height:100vh 的全局基线，
    // 这里不把整页 scrollHeight 当作 FormFooter 的判定条件，只验证 footer 的实际位置。
    expect(m.footerTop - m.cardBottom).toBeGreaterThanOrEqual(8);
    expect(m.footerTop - m.cardBottom).toBeLessThanOrEqual(24);
    expect(m.footerBottom).toBeLessThan(m.innerHeight - 20);
    expect(m.copyRight).toBeLessThanOrEqual(m.actionsLeft);
    expect(m.actionsRight).toBeLessThanOrEqual(m.footerRight + 1);
    await captureIfRequested(page, "short-1440.png");
  });

  test("long form sticks while scrolling and does not cover the last field at the end", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/standards/form?variant=long");
    await expect(page.locator("#standards-form")).toBeVisible();
    await expect(page.locator("#standards-last-field")).toBeVisible();

    const before = await standardFormMetrics(page);
    expect(before.footerInsideCard).toBe(false);
    expect(before.scrollHeight).toBeGreaterThan(before.innerHeight + 200);

    await page.evaluate(() => {
      const max = document.documentElement.scrollHeight - window.innerHeight;
      window.scrollTo(0, Math.floor(max / 2));
    });
    await page.waitForTimeout(100);
    const mid = await standardFormMetrics(page);
    expect(mid.footerTop).toBeGreaterThan(0);
    expect(Math.abs(mid.footerBottom - (mid.innerHeight - 12))).toBeLessThanOrEqual(2);
    await captureIfRequested(page, "long-1440-mid.png");

    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    await page.waitForTimeout(100);
    const end = await page.evaluate(() => {
      const footer = document.querySelector(".ui-form-footer").getBoundingClientRect();
      const last = document.querySelector("#standards-last-field").getBoundingClientRect();
      return {
        footerTop: footer.top,
        footerBottom: footer.bottom,
        lastTop: last.top,
        lastBottom: last.bottom,
        innerHeight: window.innerHeight,
        pageOverflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      };
    });
    expect(end.pageOverflow).toBeLessThanOrEqual(1);
    expect(end.lastBottom).toBeLessThanOrEqual(end.footerTop - 1);
    expect(end.lastBottom).toBeLessThanOrEqual(end.innerHeight + 1);
    expect(end.footerBottom).toBeLessThanOrEqual(end.innerHeight + 0.5);
    await captureIfRequested(page, "long-1440-bottom.png");
  });

  test("responsive widths keep both variants usable without horizontal overflow", async ({ page }) => {
    test.setTimeout(60000);
    const viewports = [
      { width: 1440, height: 900 },
      { width: 1024, height: 768 },
      { width: 390, height: 844 },
      { width: 375, height: 667 },
      { width: 320, height: 640 },
    ];
    for (const vp of viewports) {
      await page.setViewportSize({ width: vp.width, height: vp.height });

      await page.goto("/standards/form?variant=short");
      let m = await standardFormMetrics(page);
      expect(m.pageOverflow, `${vp.width}px short page overflow`).toBeLessThanOrEqual(1);
      expect(m.footerInsideCard, `${vp.width}px short footer inside card`).toBe(false);
      expect(m.buttons.length, `${vp.width}px short action count`).toBe(2);
      for (const btn of m.buttons) {
        expect(btn.width, `${vp.width}px short button width`).toBeGreaterThan(0);
        expect(btn.left, `${vp.width}px short button left`).toBeGreaterThanOrEqual(0);
        expect(btn.right, `${vp.width}px short button right`).toBeLessThanOrEqual(vp.width + 1);
        expect(btn.height, `${vp.width}px short button height`).toBeGreaterThanOrEqual(30);
      }
      expect(m.actionsRight).toBeLessThanOrEqual(vp.width + 1);
      expect(m.footerLeft).toBeGreaterThanOrEqual(0);
      expect(m.footerRight).toBeLessThanOrEqual(vp.width + 1);
      if (vp.width <= 520) {
        expect(m.copyBottom, `${vp.width}px short copy/actions stack`).toBeLessThanOrEqual(m.actionsTop + 1);
      } else {
        expect(m.copyRight, `${vp.width}px short copy/actions side by side`).toBeLessThanOrEqual(m.actionsLeft);
      }
      if (m.scrollHeight > m.innerHeight) {
        await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
        await page.waitForTimeout(100);
        const shortEnd = await page.evaluate(() => {
          const footer = document.querySelector(".ui-form-footer").getBoundingClientRect();
          const last = document.querySelector("#standards-last-field").getBoundingClientRect();
          return { footerTop: footer.top, lastBottom: last.bottom };
        });
        expect(shortEnd.lastBottom, `${vp.width}px short last field occluded`).toBeLessThanOrEqual(shortEnd.footerTop - 1);
      }
      if (vp.width === 375) await captureIfRequested(page, "short-375.png");

      await page.goto("/standards/form?variant=long");
      m = await standardFormMetrics(page);
      expect(m.pageOverflow, `${vp.width}px long page overflow`).toBeLessThanOrEqual(1);
      expect(m.scrollHeight, `${vp.width}px long page scrollable`).toBeGreaterThan(m.innerHeight);
      await page.evaluate(() => {
        const max = document.documentElement.scrollHeight - window.innerHeight;
        window.scrollTo(0, Math.floor(max / 2));
      });
      await page.waitForTimeout(100);
      const stuck = await page.evaluate(() => {
        const footer = document.querySelector(".ui-form-footer").getBoundingClientRect();
        return { top: footer.top, bottom: footer.bottom, innerHeight: window.innerHeight };
      });
      expect(stuck.top, `${vp.width}px long footer visible`).toBeGreaterThan(0);
      expect(stuck.bottom, `${vp.width}px long footer within viewport`).toBeLessThanOrEqual(stuck.innerHeight + 0.5);
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      await page.waitForTimeout(100);
      const end = await page.evaluate(() => {
        const footer = document.querySelector(".ui-form-footer").getBoundingClientRect();
        const last = document.querySelector("#standards-last-field").getBoundingClientRect();
        return { footerTop: footer.top, lastBottom: last.bottom };
      });
      expect(end.lastBottom, `${vp.width}px long last field occluded`).toBeLessThanOrEqual(end.footerTop - 1);
      if (vp.width === 320) await captureIfRequested(page, "long-320-bottom.png");
    }
  });

  test("footer submit button submits the external form with csrf and variant", async ({ page }) => {
    await page.goto("/standards/form?variant=short");
    await page.locator("#standards-name").fill("标准表单关联提交");
    const [request] = await Promise.all([
      page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/standards/form")),
      page.locator('button[type="submit"][form="standards-form"]').click(),
    ]);
    const body = request.postData() || "";
    expect(body).toContain("name=");
    expect(body).toContain("_csrf=preview-csrf");
    expect(body).toContain("variant=short");
    await page.waitForURL(/\/standards\/form\?variant=short&submitted=1/);
    await expect(page.locator(".toast-stack .ui-toast")).toContainText("标准表单已提交");
  });
});