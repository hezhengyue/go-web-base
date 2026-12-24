// list-filter.js —— 客户端即时过滤列表行，并通知批量选择组件重新计算。
(() => {
  "use strict";

  const rowsFor = (tableId) => {
    const table = document.getElementById(tableId);
    if (!table) return [];
    return Array.from(table.querySelectorAll("tbody tr[data-ui-row]"));
  };

  const apply = (input) => {
    const tableId = input.getAttribute("data-ui-list-search");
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