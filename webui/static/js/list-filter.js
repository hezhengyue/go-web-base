// list-filter.js —— 客户端即时过滤当前页已加载的列表行，并通知批量选择组件重新计算。
// 即时过滤只在浏览器内隐藏当前页不匹配的行；提交筛选表单才执行服务端查询。
(() => {
  "use strict";

  const rowsFor = (tableId) => {
    const table = document.getElementById(tableId);
    if (!table) return [];
    return Array.from(table.querySelectorAll("tbody tr[data-ui-row]"));
  };

  // 公共无匹配状态：沿用 EmptyState 紧凑结构，由当前表的表头列数决定 colspan。
  // 插入 tbody 首位，避免影响最后一行数据的 :last-child 边框规则。
  const emptyRowFor = (table) => {
    let row = table.querySelector("tbody tr[data-ui-filter-empty]");
    if (row) return row;
    const tbody = table.querySelector("tbody");
    if (!tbody) return null;
    row = document.createElement("tr");
    row.className = "ui-empty-row";
    row.setAttribute("data-ui-filter-empty", "");
    row.hidden = true;
    const cell = document.createElement("td");
    cell.colSpan = Math.max(1, table.querySelectorAll("thead th").length);
    const box = document.createElement("div");
    box.className = "ui-empty-state ui-empty-state--compact";
    // 动态显示时让读屏器播报零匹配状态；结构与类名保持与公共 EmptyState 紧凑态一致。
    box.setAttribute("role", "status");
    box.setAttribute("aria-live", "polite");
    const icon = document.createElement("div");
    icon.className = "ui-empty-icon";
    icon.setAttribute("aria-hidden", "true");
    icon.textContent = "∅";
    const title = document.createElement("strong");
    title.className = "ui-empty-title";
    title.textContent = "没有找到匹配的数据";
    const desc = document.createElement("p");
    desc.className = "ui-empty-desc";
    desc.textContent = "请检查搜索内容，或清空搜索条件。";
    box.append(icon, title, desc);
    cell.appendChild(box);
    row.appendChild(cell);
    tbody.insertBefore(row, tbody.firstChild);
    return row;
  };

  const syncEmptyRow = (table, rows, query, visible) => {
    if (!table || rows.length === 0) return;
    if (query && visible === 0) {
      const row = emptyRowFor(table);
      if (row) row.hidden = false;
      return;
    }
    const row = table.querySelector("tbody tr[data-ui-filter-empty]");
    if (row) row.hidden = true;
  };

  const apply = (input) => {
    const tableId = input.getAttribute("data-ui-list-search");
    const table = document.getElementById(tableId);
    const query = input.value.trim().toLowerCase();
    const rows = rowsFor(tableId);
    let visible = 0;

    rows.forEach((row) => {
      const text = (row.getAttribute("data-ui-filter-text") || row.textContent || "").toLowerCase();
      const match = !query || text.includes(query);
      row.hidden = !match;
      if (match) {
        visible += 1;
      } else {
        const checkbox = row.querySelector("[data-ui-batch-row]");
        if (checkbox) checkbox.checked = false;
      }
    });

    syncEmptyRow(table, rows, query, visible);

    const counter = document.querySelector('[data-ui-list-visible="' + CSS.escape(tableId) + '"]');
    if (counter) counter.textContent = String(visible);

    document.dispatchEvent(new CustomEvent("ui:list-filter", { detail: { tableId, visible, query } }));
  };

  const init = (root) => {
    const scope = root && root.querySelectorAll ? root : document;
    scope.querySelectorAll("[data-ui-list-search]").forEach((input) => {
      if (input.dataset.uiListInit === "1") return;
      input.dataset.uiListInit = "1";
      input.addEventListener("input", () => apply(input));
      if (input.value) apply(input);
    });
  };

  init(document);
  document.addEventListener("htmx:afterSwap", (event) => init(event.target));
})();