// dialog.js —— 打开服务端渲染的提示框（flash / 整页错误）。
//
// 页面 CSP 是 script-src 'self'，不能用内联脚本；所以模板只输出
// <dialog data-auto-open>，由这里统一 showModal()，顺带处理点遮罩关闭。
(function () {
	"use strict";

	function openAll() {
		var dialogs = document.querySelectorAll("dialog[data-auto-open]");
		for (var i = 0; i < dialogs.length; i++) {
			var dialog = dialogs[i];
			if (dialog.open) {
				continue;
			}
			if (typeof dialog.showModal === "function") {
				dialog.showModal();
			} else {
				dialog.setAttribute("open", "");
			}
		}
	}

	if (document.readyState === "loading") {
		document.addEventListener("DOMContentLoaded", openAll);
	} else {
		openAll();
	}

	// htmx 换进来的错误片段也带 data-auto-open，替换完成后补一次打开。
	document.addEventListener("htmx:afterSwap", openAll);

	// 点击遮罩（dialog 自身，而不是里面的卡片）就关闭。
	document.addEventListener("click", function (event) {
		var opener = event.target.closest("[data-dialog-open]");
		if (opener) {
			var target = document.getElementById(opener.getAttribute("data-dialog-open"));
			if (target && typeof target.showModal === "function") {
				target.showModal();
			} else if (target) {
				target.setAttribute("open", "");
			}
			return;
		}
		var closer = event.target.closest("[data-dialog-close]");
		if (closer) {
			var host = closer.closest("dialog");
			if (host) {
				host.close();
				host.remove();
			}
			return;
		}
		var dialog = event.target;
		if (!dialog || dialog.tagName !== "DIALOG" || !(dialog.classList.contains("ui-dialog") || dialog.classList.contains("modal"))) {
			return;
		}
		dialog.close();
	});
})();
