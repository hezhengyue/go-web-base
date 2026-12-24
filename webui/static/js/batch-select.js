// batch-select.js —— 公共全选、半选、已选数量与批量操作提交控制。
//
// 所有批量列表通过 data-ui-batch-* 属性作用域工作，不依赖固定 ID：
//   form[data-ui-batch-form="scope"]       批量操作表单
//   input[data-ui-batch-all="scope"]       表头/表尾全选框
//   input[data-ui-batch-row="scope"]       行复选框（form 属性指向批量表单）
(() => {
  "use strict";

  const scopes = () => {
    const set = new Set();
    document.querySelectorAll("[data-ui-batch-form]").forEach((form) => set.add(form.getAttribute("data-ui-batch-form")));
    document.querySelectorAll("[data-ui-batch-all]").forEach((el) => set.add(el.getAttribute("data-ui-batch-all")));
    document.querySelectorAll("[data-ui-batch-row]").forEach((el) => set.add(el.getAttribute("data-ui-batch-row")));
    return set;
  };

  const rows = (scope) => Array.from(document.querySelectorAll('[data-ui-batch-row="' + CSS.escape(scope) + '"]'));

  const eligible = (row) => {
    if (row.disabled) return false;
    const tr = row.closest("tr");
    return !tr || !tr.hidden;
  };

  const sync = (scope) => {
    const items = rows(scope);
    const usable = items.filter(eligible);
    const checked = usable.filter((el) => el.checked);
    const count = checked.length;

    document.querySelectorAll('[data-ui-batch-all="' + CSS.escape(scope) + '"]').forEach((all) => {
      const total = usable.length;
      all.disabled = total === 0;
      all.checked = total > 0 && count === total;
      all.indeterminate = count > 0 && count < total;
      all.setAttribute("aria-checked", all.indeterminate ? "mixed" : String(all.checked));
    });

    const form = document.querySelector('[data-ui-batch-form="' + CSS.escape(scope) + '"]');
    if (!form) return;
    const forbidden = checked.filter((row) => {
      const tr = row.closest("tr");
      return tr && tr.hasAttribute("data-ui-batch-forbidden");
    });
    const forbiddenMessage = form.getAttribute("data-ui-batch-forbidden-message") || "";
    const forbiddenError = form.querySelector("[data-ui-batch-error]");
    if (forbiddenError) {
      const showError = forbidden.length > 0 && forbiddenMessage !== "";
      forbiddenError.hidden = !showError;
      forbiddenError.textContent = showError ? forbiddenMessage : "";
    }
    const unit = form.getAttribute("data-ui-batch-unit") || "项";
    const label = form.querySelector("[data-ui-batch-count]");
    if (label) label.textContent = "已选 " + count + " " + unit;
    form.querySelectorAll("[data-ui-batch-submit]").forEach((button) => {
      button.disabled = count === 0 || (forbidden.length > 0 && forbiddenMessage !== "");
    });

    const template = form.getAttribute("data-ui-batch-confirm") || "";
    if (template) {
      form.setAttribute("data-confirm", template.replaceAll("{count}", String(count)));
      if (form.getAttribute("data-ui-batch-tone") === "danger") {
        form.setAttribute("data-confirm-tone", "danger");
      } else {
        form.removeAttribute("data-confirm-tone");
      }
    }
  };

  const actionConfirm = (form, button) => {
    if (!form || !button) return;
    const scope = form.getAttribute("data-ui-batch-form");
    const count = rows(scope).filter((row) => eligible(row) && row.checked).length;
    const template = button.getAttribute("data-ui-batch-action-confirm") || form.getAttribute("data-ui-batch-confirm") || "";
    if (template) {
      form.setAttribute("data-confirm", template.replaceAll("{count}", String(count)));
    } else {
      form.removeAttribute("data-confirm");
    }
    const tone = button.getAttribute("data-ui-batch-action-tone") || form.getAttribute("data-ui-batch-tone") || "";
    if (tone === "danger") {
      form.setAttribute("data-confirm-tone", "danger");
    } else {
      form.removeAttribute("data-confirm-tone");
    }
  };

  const syncAll = () => scopes().forEach(sync);

  document.addEventListener("click", (event) => {
    const button = event.target && event.target.closest ? event.target.closest("[data-ui-batch-submit]") : null;
    if (!button) return;
    actionConfirm(button.closest("[data-ui-batch-form]"), button);
  });

  document.addEventListener("change", (event) => {
    const el = event.target;
    if (!el || !el.matches) return;
    if (el.matches("[data-ui-batch-all]")) {
      const scope = el.getAttribute("data-ui-batch-all");
      rows(scope).forEach((row) => {
        if (eligible(row)) row.checked = el.checked;
      });
      sync(scope);
      return;
    }
    if (el.matches("[data-ui-batch-row]")) {
      sync(el.getAttribute("data-ui-batch-row"));
    }
  });

  // 行复选框可能通过 form 属性提交；批量表单禁用后不得依赖浏览器默认状态。
  document.addEventListener("submit", (event) => {
    const form = event.target;
    if (!form || !form.matches || !form.matches("[data-ui-batch-form]")) return;
    const scope = form.getAttribute("data-ui-batch-form");
    const selected = rows(scope).filter((row) => eligible(row) && row.checked);
    if (selected.length === 0) {
      event.preventDefault();
      event.stopImmediatePropagation();
      sync(scope);
    }
  }, true);

  document.addEventListener("ui:list-filter", syncAll);
  document.addEventListener("htmx:afterSwap", syncAll);
  syncAll();
  window.BatchSelect = { sync, syncAll };
})();