// 系统设置里的图片项：选文件和“清除当前图片”互斥，且都只标记待提交状态，
// 真正上传/清除由底部「保存设置」一并提交。
(() => {
  const form = document.getElementById("settings-form");
  if (!form) return;

  document.querySelectorAll("[data-media-setting]").forEach((box) => {
    const file = box.querySelector(".branding-file");
    const clear = box.querySelector("[data-branding-clear]");
    const preview = box.querySelector(".media-preview");
    if (!file) return;

    const sync = () => {
      const hasFile = file.files && file.files.length > 0;
      if (clear) {
        if (hasFile) {
          clear.checked = false;
          clear.disabled = true;
        } else {
          clear.disabled = false;
        }
        file.disabled = clear.checked;
        if (preview) preview.classList.toggle("is-clearing", clear.checked);
      }
    };

    file.addEventListener("change", sync);
    if (clear) clear.addEventListener("change", sync);
    sync();
  });
})();
