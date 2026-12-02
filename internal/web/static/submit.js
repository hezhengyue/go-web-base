// submit.js —— 提交中的按钮反馈：防止重复提交，并把按钮文案换成「保存中…」。
//
// 必须晚于 confirm.js 加载：用户在确认框里点「取消」时 confirm.js 会
// preventDefault，这里检测 defaultPrevented 就不再进入加载态。
(function () {
	"use strict";

	function button(form) {
		return form.querySelector('button[type="submit"]');
	}

	function setLoading(form, loading) {
		var btn = button(form);
		if (!btn) {
			return;
		}
		if (loading) {
			if (btn.disabled) {
				return;
			}
			btn.dataset.idleLabel = btn.textContent;
			btn.textContent = "保存中…";
			btn.disabled = true;
		} else if (btn.dataset.idleLabel) {
			btn.textContent = btn.dataset.idleLabel;
			delete btn.dataset.idleLabel;
			btn.disabled = false;
		}
	}

	document.addEventListener("submit", function (event) {
		var form = event.target;
		if (!form || form.tagName !== "FORM" || event.defaultPrevented) {
			return;
		}
		var method = (form.getAttribute("method") || "get").toLowerCase();
		if (method === "get") {
			return;
		}
		setLoading(form, true);
	});

	// htmx 失败（4xx/5xx）不会跳转，需要把按钮恢复可点。
	document.addEventListener("htmx:afterRequest", function (event) {
		var form = event.target.closest ? event.target.closest("form") : null;
		if (form && form.tagName === "FORM") {
			setLoading(form, false);
		}
	});

	window.addEventListener("pageshow", function () {
		var buttons = document.querySelectorAll("button[data-idle-label]");
		for (var i = 0; i < buttons.length; i++) {
			var form = buttons[i].form;
			if (form) {
				setLoading(form, false);
			}
		}
	});
})();
