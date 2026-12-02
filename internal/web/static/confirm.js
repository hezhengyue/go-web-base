// confirm.js —— 为带 data-confirm 的表单提供二次确认。
//
// 页面 CSP 是 script-src 'self'，内联 onsubmit="return confirm(...)" 会被浏览器
// 直接拦掉（点击即提交，确认框永不出现）。因此统一用外部脚本 + data 属性。
(function () {
	"use strict";
	document.addEventListener("submit", function (event) {
		var form = event.target;
		if (!form || form.tagName !== "FORM") {
			return;
		}
		var message = form.getAttribute("data-confirm");
		if (!message) {
			return;
		}
		// 已经确认过（htmx 或重复派发）就放行，避免弹两次。
		if (form.dataset.confirmed === "1") {
			delete form.dataset.confirmed;
			return;
		}
		if (!window.confirm(message)) {
			event.preventDefault();
			event.stopImmediatePropagation();
			return;
		}
	});
})();
