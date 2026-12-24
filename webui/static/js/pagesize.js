// pagesize.js —— 每页条数选择后自动提交所在筛选表单。
(() => {
  "use strict";

  document.addEventListener("change", (event) => {
    const select = event.target.closest ? event.target.closest("[data-ui-page-size]") : null;
    if (!select) return;
    const form = select.form || select.closest("form");
    if (!form) return;
    if (typeof form.requestSubmit === "function") {
      form.requestSubmit();
    } else {
      form.submit();
    }
  });
})();