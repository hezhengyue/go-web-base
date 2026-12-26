// 真实 Base 页面的浏览器回归用例：备份、系统设置、角色、用户、任务中心、个人中心、审计日志，
// 以及列表页底部留白与 Shell 短页面滚动。测试服务由 playwright.config.js 启动 tests/uitestserver。
const { test, expect } = require("@playwright/test");

const BASE_APP = process.env.BASE_APP_URL || "http://127.0.0.1:18099";
const ADMIN_USER = "admin";
const ADMIN_PASS = "UITest-Password-123";
const WRITER_USER = "uiwriter";
const WRITER_PASS = "UITest-Writer-Password-123";
const NO_MATCH_QUERY = "__no_such_record_9f3c__";

async function login(page, username = ADMIN_USER, password = ADMIN_PASS) {
  await page.goto(`${BASE_APP}/login`);
  await page.locator("#username").fill(username);
  await page.locator("#password").fill(password);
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

  test("role pages use form sections, permission grid and keep delete confirmation", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await login(page);
    await page.goto(`${BASE_APP}/admin/roles`);

    await expect(page.locator(".ui-toolbar")).toBeVisible();
    await expect(page.locator(".ui-toolbar-left > .actions")).toHaveCount(0);
    await expect(page.locator(".ui-toolbar-left > a.ui-btn")).toHaveCount(2);
    await expect(page.locator("#roles tbody tr[data-ui-row]")).not.toHaveCount(0);
    expect(await page.locator(".ui-card.ui-list-card").first().evaluate((el) => getComputedStyle(el).borderRadius)).toBe("9px");

    await page.locator("#roles tbody tr", { hasText: "UI 测试角色" }).locator("a", { hasText: "编辑" }).click();
    await expect(page).toHaveURL(/\/admin\/roles\/\d+$/);
    await expect(page.locator(".page-mid")).toBeVisible();
    await expect(page.locator(".ui-form-section")).toHaveCount(2);
    await expect(page.locator("#role-form .ui-form-grid")).toBeVisible();
    await expect(page.locator('label[for="name"]')).toContainText("角色名称");
    await expect(page.locator("#name")).toBeDisabled();
    await expect(page.locator("#name")).toHaveValue("UI 测试角色");
    await expect(page.locator("#description")).toBeEnabled();
    await expect(page.locator("#description")).toHaveValue("浏览器回归测试使用的只读角色");
    await expect(page.locator("#role-permissions thead th")).toHaveCount(4);
    await expect(page.locator("#role-permissions tbody tr[data-ui-row]")).toHaveCount(4);
    const roleFooter = page.locator(".ui-form-footer");
    await expect(roleFooter).toHaveCSS("position", "sticky");
    await expect(roleFooter.locator('button[type="submit"][form="role-form"]')).toHaveText("保存");
    await expect(roleFooter.locator('button[form="role-delete-form"]')).toBeDisabled();
    await expect(roleFooter.locator('button[form="role-delete-form"]')).toHaveText("删除角色");

    // 系统角色只读，不显示删除操作。
    await page.goto(`${BASE_APP}/admin/roles/1`);
    await expect(page.locator('button[form="role-delete-form"]')).toHaveCount(0);
    await expect(page.locator("#name")).toBeDisabled();
    await expect(page.locator("#description")).toBeDisabled();

    // 新建角色：提交后走 HTMX / HX-Redirect 回到列表，验证 CSRF 与表单通道。
    await page.goto(`${BASE_APP}/admin/roles/new`);
    await expect(page.locator(".ui-form-section")).toHaveCount(2);
    await expect(page.locator("#role-permissions thead th")).toHaveCount(4);
    await expect(page.locator("#role-permissions tbody tr[data-ui-row]")).toHaveCount(4);
    const newRoleName = `浏览器角色${Date.now().toString().slice(-6)}`;
    await page.locator("#name").fill(newRoleName);
    await page.locator("#description").fill("由浏览器回归临时创建");
    await page.locator("#role-permissions tbody tr").first().locator('input[type="radio"][value="read"]').check();
    await page.locator('.ui-form-footer button[type="submit"][form="role-form"]').click();
    await expect(page).toHaveURL(/\/admin\/roles$/);
    await expect(page.locator("#roles tbody tr", { hasText: newRoleName })).toBeVisible();

    for (const width of [390, 375, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await page.goto(`${BASE_APP}/admin/roles/new`);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);
      await expect(page.locator(".ui-form-footer")).toHaveCSS("position", "sticky");
      await expect(page.locator('.ui-form-footer button[form="role-form"]')).toBeVisible();
    }
  });

  test("user pages use FormField and Dialog Actions; forms submit through HTMX", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await login(page);
    await page.goto(`${BASE_APP}/admin/users/new`);

    await expect(page.locator(".page-mid")).toBeVisible();
    await expect(page.locator(".ui-form-section")).toHaveCount(1);
    await expect(page.locator(".ui-form-grid .field.ui-field")).not.toHaveCount(0);
    for (const id of ["username", "display_name", "email", "password", "role"]) {
      await expect(page.locator(`label[for="${id}"]`)).toBeVisible();
    }
    await expect(page.locator("#username")).toHaveAttribute("required", "");
    await expect(page.locator("#password")).toHaveAttribute("maxlength", "32");
    await expect(page.locator('input[name="must_change"][value="1"]')).toBeChecked();
    await expect(page.locator('.ui-form-footer button[type="submit"][form="user-form"]')).toHaveText("创建");

    const username = `pwuser_${Date.now().toString().slice(-6)}`;
    await page.locator("#username").fill(username);
    await page.locator("#display_name").fill("浏览器回归用户");
    await page.locator("#email").fill(`${username}@example.com`);
    await page.locator("#password").fill("UI-Test-Password-123");
    await page.locator('.ui-form-footer button[type="submit"][form="user-form"]').click();
    await expect(page).toHaveURL(/\/admin\/users$/);
    const row = page.locator("#users tbody tr", { hasText: username });
    await expect(row).toBeVisible();

    // 编辑资料：disabled 用户名 + FormField 字段 + 卡片外 FormFooter。
    await row.locator("a", { hasText: "资料" }).click();
    await expect(page).toHaveURL(/\/admin\/users\/\d+\/edit$/);
    await expect(page.locator(".page-mid")).toBeVisible();
    await expect(page.locator('label[for="username"]')).toBeVisible();
    await expect(page.locator("#username")).toBeDisabled();
    await expect(page.locator("#display_name")).toHaveValue("浏览器回归用户");
    await page.locator("#display_name").fill("浏览器回归用户改");
    await page.locator('.ui-form-footer button[type="submit"][form="user-edit-form"]').click();
    await expect(page).toHaveURL(/\/admin\/users$/);
    await expect(page.locator("#users tbody tr", { hasText: username })).toContainText("浏览器回归用户改");

    // 重置密码弹框：Dialog Actions 位于 Body 外，提交按钮通过 form 属性关联。
    const rowAfterEdit = page.locator("#users tbody tr", { hasText: username });
    await rowAfterEdit.locator("button", { hasText: "重置密码" }).click();
    const pwdDialog = page.getByRole("dialog", { name: "重置密码" });
    await expect(pwdDialog).toBeVisible();
    await expect(pwdDialog).toHaveAttribute("aria-labelledby", "reset-password-dialog-title");
    await expect(page.locator(".ui-dialog-body .modal-acts")).toHaveCount(0);
    await expect(page.locator("#reset-password-dialog-form")).toHaveCount(1);
    await expect(page.locator('label[for="dialog-password"]')).toBeVisible();
    const pwdSubmit = page.locator('button[type="submit"][form="reset-password-dialog-form"]');
    await expect(pwdSubmit).toBeVisible();

    // 重置密码失败路径：422 只替换 #form-errors，弹窗与已输入内容保留，取消可关闭。
    await page.locator("#dialog-password").fill("123");
    await pwdSubmit.click();
    await expect(pwdDialog).toBeVisible();
    await expect(pwdDialog.locator("#form-errors")).toBeVisible();
    await expect(pwdDialog.locator("#form-errors")).not.toBeEmpty();
    await expect(page.locator("#dialog-password")).toHaveValue("123");
    await expect(page.locator("#reset-password-dialog-form")).toHaveCount(1);
    await expect(page).toHaveURL(/\/admin\/users$/);
    await pwdDialog.locator("[data-dialog-close]").click();
    await expect(pwdDialog).not.toBeVisible();

    // 重新打开后成功提交仍走 HTMX / HX-Redirect。
    await rowAfterEdit.locator("button", { hasText: "重置密码" }).click();
    await expect(pwdDialog).toBeVisible();
    await expect(page.locator("#dialog-password")).toHaveValue("");
    await page.locator("#dialog-password").fill("UI-New-Password-123");
    await pwdSubmit.click();
    await expect(page).toHaveURL(/\/admin\/users$/);
    await expect(pwdDialog).toHaveCount(0);

    // 角色弹框：Actions 提交并刷新列表，角色显示更新；先验证服务端校验失败路径。
    await page.locator("#users tbody tr", { hasText: username }).locator("button", { hasText: "角色" }).click();
    const roleDialog = page.getByRole("dialog", { name: "修改角色" });
    await expect(roleDialog).toBeVisible();
    await expect(roleDialog).toHaveAttribute("aria-labelledby", "role-dialog-title");
    await expect(page.locator(".ui-dialog-body .modal-acts")).toHaveCount(0);
    await expect(page.locator('label[for="dialog-role"]')).toBeVisible();
    await page.locator("#dialog-role").evaluate((select) => {
      const option = document.createElement("option");
      option.value = "999999";
      option.textContent = "不存在的测试角色";
      select.appendChild(option);
    });
    await page.locator("#dialog-role").selectOption("999999");
    const roleSubmit = page.locator('button[type="submit"][form="role-dialog-form"]');
    await roleSubmit.click();
    await expect(roleDialog).toBeVisible();
    await expect(roleDialog.locator("#form-errors")).toContainText("所选角色不存在");
    await expect(page.locator("#dialog-role")).toHaveValue("999999");
    await expect(page).toHaveURL(/\/admin\/users$/);
    await roleDialog.locator("[data-dialog-close]").click();
    await expect(roleDialog).not.toBeVisible();

    await page.locator("#users tbody tr", { hasText: username }).locator("button", { hasText: "角色" }).click();
    await expect(roleDialog).toBeVisible();
    await page.locator("#dialog-role").selectOption({ label: "UI 测试角色" });
    await roleSubmit.click();
    await expect(page).toHaveURL(/\/admin\/users$/);
    await expect(page.locator("#users tbody tr", { hasText: username })).toContainText("UI 测试角色");

    for (const width of [390, 375, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await page.goto(`${BASE_APP}/admin/users/new`);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);
      await expect(page.locator(".ui-form-footer")).toHaveCSS("position", "sticky");
      await expect(page.locator('.ui-form-footer button[form="user-form"]')).toBeVisible();
    }
  });

  test("task center list and detail use shared toolbar, table, status, empty state and footer", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await login(page);
    await page.goto(`${BASE_APP}/admin/tasks`);

    await expect(page.locator(".ui-toolbar-left")).toHaveCount(1);
    await expect(page.locator(".ui-toolbar-left .ui-toolbar-left")).toHaveCount(0);
    await expect(page.locator('input[data-ui-list-search="tasks"]')).toBeVisible();
    await expect(page.locator("#tasks tbody tr[data-ui-row]")).toHaveCount(5);
    await expect(page.locator("#tasks tbody tr[data-ui-row]").first()).toHaveAttribute("data-ui-filter-text", /\S/);
    await expect(page.locator("#tasks")).toBeVisible();
    await expect(page.locator(".ui-list-footer")).toBeVisible();

    // 即时筛选只作用于已加载行，不提交服务端。
    const search = page.locator('input[data-ui-list-search="tasks"]');
    await search.fill("等待执行");
    await expect(page.locator("#tasks tbody tr[data-ui-row]:visible")).toHaveCount(1);
    await search.fill("");
    await expect(page.locator("#tasks tbody tr[data-ui-row]:visible")).toHaveCount(5);

    await page.goto(`${BASE_APP}/admin/tasks/ui-task-backup`);
    await expect(page.locator(".task-detail-head h2", { hasText: "基本信息" })).toBeVisible();
    await expect(page.locator(".task-detail-head h2", { hasText: "阶段事件" })).toBeVisible();
    await expect(page.locator(".task-detail-head .ui-count")).toHaveText("3 条");
    await expect(page.locator("table.ui-table tbody tr[data-ui-row]")).toHaveCount(3);
    await expect(page.locator(".ui-empty-state")).toHaveCount(0);
    await expect(page.locator('.ui-form-footer a[href="/admin/tasks"]')).toHaveText("返回列表");

    await page.goto(`${BASE_APP}/admin/tasks/ui-task-empty`);
    await expect(page.locator(".ui-empty-state.ui-empty-state--compact")).toBeVisible();
    await expect(page.locator(".ui-empty-state")).toContainText("暂无事件");

    for (const width of [1440, 390, 375, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await page.goto(`${BASE_APP}/admin/tasks/ui-task-long`);
      await expect(page.locator(".task-detail-head h2").first()).toHaveText("基本信息");
      await expect(page.locator("body")).toContainText("a_very_long_unbroken_error_token");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);
      const cardOverflow = await page.evaluate(() => Math.max(0, ...[...document.querySelectorAll(".ui-card")].map((el) => el.scrollWidth - el.clientWidth)));
      expect(cardOverflow, `${width}px long task detail card overflow`).toBeLessThanOrEqual(1);
      await page.goto(`${BASE_APP}/admin/tasks`);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);
    }
  });

  test("account and audit pages use standard fields, footer and instant list search", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await login(page);
    await page.goto(`${BASE_APP}/account`);
    await expect(page.locator(".page-mid")).toBeVisible();
    await expect(page.locator(".ui-form-footer")).toHaveCSS("position", "sticky");
    for (const id of ["current_password", "new_password", "new_password_confirm"]) {
      await expect(page.locator(`label[for="${id}"]`)).toBeVisible();
      await expect(page.locator(`#${id}`)).toBeVisible();
    }
    await expect(page.locator('.ui-form-footer button[form="account-password-form"]')).toBeVisible();

    await page.goto(`${BASE_APP}/admin/audit`);
    await expect(page.locator(".ui-card.ui-list-card")).toBeVisible();
    await expect(page.locator('input[data-ui-list-search="audit-logs"]')).toBeVisible();
    await expect(page.locator("#audit-logs tbody tr[data-ui-row]")).not.toHaveCount(0);
    await expect(page.locator("#audit-logs tbody tr[data-ui-row]").first()).toHaveAttribute("data-ui-filter-text", /\S/);
    for (const width of [390, 375, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await page.goto(`${BASE_APP}/account`);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);
      await page.goto(`${BASE_APP}/admin/audit`);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1);
    }
  });

  test("instant list search shows shared zero-match state and restores rows, empty state and batch controls", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await login(page);

    // 用户列表：有数据 -> 零匹配 -> 清空恢复，并同步批量选择状态。
    await page.goto(`${BASE_APP}/admin/users`);
    const userRows = page.locator("#users tbody tr[data-ui-row]");
    await expect(userRows).not.toHaveCount(0);
    const userSearch = page.locator('input[data-ui-list-search="users"]');
    const userCount = page.locator('[data-ui-batch-count]');
    const userDelete = page.locator('[data-ui-batch-submit][value="delete"]');
    const userAll = page.locator('#users thead [data-ui-batch-all="users-batch"]');
    const selectableUserRow = userRows.filter({ hasText: "uitester" }).first();
    await selectableUserRow.locator("[data-ui-batch-row]").check();
    await expect(userCount).toHaveText("已选 1 条");

    await userSearch.fill(NO_MATCH_QUERY);
    await expect(page.locator("#users tbody tr[data-ui-row]:visible")).toHaveCount(0);
    const userEmpty = page.locator('#users tbody tr[data-ui-filter-empty]');
    await expect(userEmpty).toBeVisible();
    await expect(userEmpty).toContainText("没有找到匹配的数据");
    await expect(userEmpty).toContainText("请检查搜索内容，或清空搜索条件。");
    await expect(userEmpty.locator("td")).toHaveAttribute("colspan", "7");
    const userEmptyState = userEmpty.locator(".ui-empty-state.ui-empty-state--compact");
    await expect(userEmptyState).toBeVisible();
    await expect(userEmptyState).toHaveAttribute("role", "status");
    await expect(userEmptyState).toHaveAttribute("aria-live", "polite");
    await expect(userCount).toHaveText("已选 0 条");
    await expect(userDelete).toBeDisabled();
    await expect(userAll).toBeDisabled();

    await userSearch.fill("");
    await expect(userRows.first()).toBeVisible();
    await expect(userEmpty).toBeHidden();
    await expect(userAll).toBeEnabled();
    await selectableUserRow.locator("[data-ui-batch-row]").check();
    await expect(userCount).toHaveText("已选 1 条");
    await expect(userDelete).toBeEnabled();

    // 任务列表：零匹配提示与恢复，清空后回到全部已加载行。
    await page.goto(`${BASE_APP}/admin/tasks`);
    const taskRows = page.locator("#tasks tbody tr[data-ui-row]");
    await expect(taskRows).toHaveCount(5);
    const taskSearch = page.locator('input[data-ui-list-search="tasks"]');
    await taskSearch.fill(NO_MATCH_QUERY);
    await expect(page.locator("#tasks tbody tr[data-ui-row]:visible")).toHaveCount(0);
    const taskEmpty = page.locator('#tasks tbody tr[data-ui-filter-empty]');
    await expect(taskEmpty).toBeVisible();
    await expect(taskEmpty).toContainText("没有找到匹配的数据");
    await taskSearch.fill("");
    await expect(taskEmpty).toBeHidden();
    await expect(page.locator("#tasks tbody tr[data-ui-row]:visible")).toHaveCount(5);

    // 审计列表：零匹配提示与恢复。
    await page.goto(`${BASE_APP}/admin/audit`);
    const auditRows = page.locator("#audit-logs tbody tr[data-ui-row]");
    await expect(auditRows.first()).toBeVisible();
    const auditSearch = page.locator('input[data-ui-list-search="audit-logs"]');
    await auditSearch.fill(NO_MATCH_QUERY);
    await expect(page.locator("#audit-logs tbody tr[data-ui-row]:visible")).toHaveCount(0);
    const auditEmpty = page.locator('#audit-logs tbody tr[data-ui-filter-empty]');
    await expect(auditEmpty).toBeVisible();
    await expect(auditEmpty).toContainText("没有找到匹配的数据");
    await auditSearch.fill("");
    await expect(auditEmpty).toBeHidden();
    await expect(page.locator("#audit-logs tbody tr[data-ui-row]:visible").first()).toBeVisible();
  });

  test("user import job page shows progress, navigation actions, cancel permission and mobile sticky footer", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await login(page);

    const runningPath = "/admin/users/import?job=ui-task-running";
    await page.goto(`${BASE_APP}${runningPath}`);
    await expect(page.locator(".page-mid")).toBeVisible();
    const progress = page.locator("[data-task-progress]");
    await expect(progress).toBeVisible();
    await expect(progress.locator(".task-head h2")).toHaveText("导入用户");
    await expect(progress.locator("[data-task-status]")).toHaveText("进行中");
    await expect(progress.locator("[data-task-count]")).toHaveText("2 / 5");
    await expect(progress.locator("[data-task-percent]")).toHaveText("40%");
    await expect(progress.locator("[data-task-bar]")).toHaveAttribute("aria-valuenow", "40");
    await expect(progress.locator("[data-task-message]")).toHaveText("正在创建账号 2 / 5");
    const cancelForm = progress.locator("form[data-task-cancel]");
    await expect(cancelForm).toBeVisible();
    await expect(cancelForm.locator('button[type="submit"]')).toHaveText("取消任务");

    const footer = page.locator(".ui-form-footer");
    await expect(footer).toHaveCSS("position", "sticky");
    const extraLink = footer.locator("a.ui-form-footer-extra");
    const returnLink = footer.locator('a[href="/admin/users"]');
    await expect(extraLink).toHaveText("再导入一个文件");
    await expect(extraLink).toHaveAttribute("href", "/admin/users/import");
    await expect(returnLink).toHaveText("返回用户列表");
    await expect(returnLink).toHaveAttribute("href", "/admin/users");

    await extraLink.click();
    await expect(page).toHaveURL(/\/admin\/users\/import$/);
    await expect(page.locator('form[action="/admin/users/import"]')).toBeVisible();
    await page.goto(`${BASE_APP}${runningPath}`);
    await page.locator('.ui-form-footer a[href="/admin/users"]').click();
    await expect(page).toHaveURL(/\/admin\/users$/);
    await expect(page.locator("#users")).toBeVisible();

    // 已完成任务：显示完成态与 100%，取消入口隐藏。
    await page.goto(`${BASE_APP}/admin/users/import?job=ui-task-empty`);
    const doneProgress = page.locator("[data-task-progress]");
    await expect(doneProgress.locator("[data-task-status]")).toHaveText("已完成");
    await expect(doneProgress.locator("[data-task-count]")).toHaveText("1 / 1");
    await expect(doneProgress.locator("[data-task-percent]")).toHaveText("100%");
    await expect(doneProgress.locator("form[data-task-cancel]")).toBeHidden();
    await expect(page.locator(".ui-form-footer")).toHaveCSS("position", "sticky");

    // 手机宽度：长页面吸底不遮挡任务进度，底部两个操作不互相挤压、不横向溢出。
    for (const width of [390, 375, 320]) {
      await page.setViewportSize({ width, height: 420 });
      await page.goto(`${BASE_APP}${runningPath}`);
      await expect(progress.locator("[data-task-status]")).toHaveText("进行中");
      await expect(cancelForm).toBeVisible();
      const mobileFooter = page.locator(".ui-form-footer");
      const mobileExtra = mobileFooter.locator("a.ui-form-footer-extra");
      const mobileReturn = mobileFooter.locator('a[href="/admin/users"]');
      await expect(mobileExtra).toBeVisible();
      await expect(mobileReturn).toBeVisible();
      await expect(mobileFooter).toHaveCSS("position", "sticky");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), `${width}px horizontal overflow`).toBeLessThanOrEqual(1);
      const extraBox = await mobileExtra.boundingBox();
      const returnBox = await mobileReturn.boundingBox();
      expect(extraBox.x).toBeGreaterThanOrEqual(0);
      expect(extraBox.x + extraBox.width).toBeLessThanOrEqual(width + 1);
      expect(returnBox.x).toBeGreaterThanOrEqual(0);
      expect(returnBox.x + returnBox.width).toBeLessThanOrEqual(width + 1);
      const overlap = extraBox.y < returnBox.y + returnBox.height && returnBox.y < extraBox.y + extraBox.height &&
        extraBox.x < returnBox.x + returnBox.width && returnBox.x < extraBox.x + extraBox.width;
      expect(overlap, `${width}px footer actions overlap`).toBe(false);

      const scrollMetric = await page.evaluate(() => ({
        innerHeight: window.innerHeight,
        scrollHeight: document.documentElement.scrollHeight,
      }));
      expect(scrollMetric.scrollHeight, `${width}px page should be long enough to scroll`).toBeGreaterThan(scrollMetric.innerHeight);
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      const footerBox = await mobileFooter.boundingBox();
      const progressBox = await progress.boundingBox();
      expect(footerBox.y, `${width}px footer should not overlap task progress`).toBeGreaterThanOrEqual(progressBox.y + progressBox.height - 1);
      expect(footerBox.y + footerBox.height, `${width}px footer should stay within viewport`).toBeLessThanOrEqual(scrollMetric.innerHeight + 1);
      await expect(mobileExtra).toBeInViewport();
      await expect(mobileReturn).toBeInViewport();
    }

    // 无 tasks:write 权限的账号可以打开自己的导入进度，但没有取消任务入口。
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.context().clearCookies();
    await login(page, WRITER_USER, WRITER_PASS);
    await page.goto(`${BASE_APP}/admin/users/import?job=ui-task-writer`);
    const writerProgress = page.locator("[data-task-progress]");
    await expect(writerProgress).toBeVisible();
    await expect(writerProgress.locator("[data-task-status]")).toHaveText("进行中");
    await expect(writerProgress.locator("[data-task-count]")).toHaveText("1 / 3");
    await expect(writerProgress.locator("form[data-task-cancel]")).toHaveCount(0);
    await expect(page.locator(".ui-form-footer a.ui-form-footer-extra")).toBeVisible();
    await expect(page.locator('.ui-form-footer a[href="/admin/users"]')).toBeVisible();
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