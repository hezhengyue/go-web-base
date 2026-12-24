// 账号下拉：<details> 自己负责展开收起，这里只补"点空白处 / 按 Esc 关闭"，
// 以及同一时刻只开一个菜单。不用内联事件，页面 CSP 只允许外部脚本。
(() => {
  const menus = Array.from(document.querySelectorAll("details[data-menu]"));
  if (!menus.length) return;

  const closeAll = (except) => {
    menus.forEach((menu) => {
      if (menu !== except) menu.open = false;
    });
  };

  document.addEventListener("click", (event) => {
    menus.forEach((menu) => {
      if (!menu.contains(event.target)) menu.open = false;
    });
  });

  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") closeAll();
  });

  menus.forEach((menu) => {
    menu.addEventListener("toggle", () => {
      if (menu.open) closeAll(menu);
    });
  });
})();
