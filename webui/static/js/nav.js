// 侧栏折叠：状态保存在 localStorage，刷新/跳转后保持；移动端由 CSS 忽略。
(() => {
  const KEY = "gw.nav.collapsed";
  const body = document.body;
  const toggles = document.querySelectorAll("[data-nav-toggle]");
  const nav = document.getElementById("main-nav");

  if (!nav || !toggles.length) return;

  const sync = () => {
    const collapsed = body.classList.contains("nav-collapsed");
    toggles.forEach((btn) => {
      btn.setAttribute("aria-expanded", String(!collapsed));
      btn.title = collapsed ? "展开导航" : "收起导航";
    });
  };

  try {
    if (localStorage.getItem(KEY) === "1") body.classList.add("nav-collapsed");
  } catch (_) {
    // 隐私模式可能禁用 localStorage；保持默认展开即可。
  }
  sync();

  toggles.forEach((btn) => {
    btn.addEventListener("click", () => {
      const collapsed = body.classList.toggle("nav-collapsed");
      try {
        localStorage.setItem(KEY, collapsed ? "1" : "0");
      } catch (_) {
        // 忽略存储失败，折叠仍在当前页面生效。
      }
      sync();
    });
  });
})();
