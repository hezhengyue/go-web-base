// popover.js —— 工具栏弹出面板（筛选、显示列）。
//
//   [data-ui-popover]           面板容器
//   [data-ui-popover-trigger]   触发按钮
//   [data-ui-popover-panel]     弹出面板（hidden 切换）
//   [data-ui-columns="tableId"] 显示列配置容器，内部 checkbox 用 data-ui-column-toggle
(() => {
  "use strict";

  const popovers = () => Array.from(document.querySelectorAll("[data-ui-popover]"));

  const close = (root) => {
    if (!root) return;
    const panel = root.querySelector("[data-ui-popover-panel]");
    const trigger = root.querySelector("[data-ui-popover-trigger]");
    if (panel) panel.hidden = true;
    if (trigger) trigger.setAttribute("aria-expanded", "false");
    root.classList.remove("is-open");
  };

  const closeAll = (except) => {
    popovers().forEach((root) => {
      if (root !== except) close(root);
    });
  };

  const open = (root) => {
    const panel = root.querySelector("[data-ui-popover-panel]");
    const trigger = root.querySelector("[data-ui-popover-trigger]");
    if (!panel) return;
    closeAll(root);
    panel.hidden = false;
    if (trigger) trigger.setAttribute("aria-expanded", "true");
    root.classList.add("is-open");
  };

  const applyColumns = (config) => {
    const tableId = config.getAttribute("data-ui-columns");
    const table = tableId ? document.getElementById(tableId) : null;
    if (!table) return;
    config.querySelectorAll("[data-ui-column-toggle]").forEach((checkbox) => {
      const key = checkbox.getAttribute("data-ui-column-toggle");
      if (!key) return;
      table.querySelectorAll('[data-col="' + CSS.escape(key) + '"]').forEach((cell) => {
        cell.hidden = !checkbox.checked;
      });
    });
  };

  document.addEventListener("click", (event) => {
    const target = event.target;
    if (!target || !target.closest) return;
    const trigger = target.closest("[data-ui-popover-trigger]");
    if (trigger) {
      const root = trigger.closest("[data-ui-popover]");
      if (!root) return;
      const panel = root.querySelector("[data-ui-popover-panel]");
      if (panel && !panel.hidden) {
        close(root);
      } else {
        open(root);
      }
      return;
    }
    if (!target.closest("[data-ui-popover-panel]")) {
      closeAll(null);
    }
  });

  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") closeAll(null);
  });

  document.addEventListener("change", (event) => {
    const el = event.target;
    if (!el || !el.matches || !el.matches("[data-ui-column-toggle]")) return;
    const config = el.closest("[data-ui-columns]");
    if (config) applyColumns(config);
  });

  // syncColumns 用表格当前的隐藏状态回填列复选框，供 HTMX 局部刷新后调用：
  // 工具栏被重新渲染时复选框会回到默认勾选，必须以表格现状为准。
  const syncColumns = (config) => {
    const tableId = config.getAttribute("data-ui-columns");
    const table = tableId ? document.getElementById(tableId) : null;
    if (!table) return;
    config.querySelectorAll("[data-ui-column-toggle]").forEach((checkbox) => {
      const key = checkbox.getAttribute("data-ui-column-toggle");
      if (!key) return;
      const cell = table.querySelector('[data-col="' + CSS.escape(key) + '"]');
      if (cell) checkbox.checked = !cell.hidden;
    });
    applyColumns(config);
  };

  document.querySelectorAll("[data-ui-columns]").forEach((config) => {
    applyColumns(config);
  });

  // HTMX 局部刷新（例如分页或搜索替换列表卡片）后重放列显示状态。
  document.addEventListener("htmx:afterSwap", () => {
    document.querySelectorAll("[data-ui-columns]").forEach(syncColumns);
  });
})();