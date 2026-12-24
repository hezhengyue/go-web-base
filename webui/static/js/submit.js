// submit.js —— 提交中的按钮反馈：防止重复提交，并把按钮文案换成「保存中…」。
//
// 必须晚于 confirm.js 加载：用户在确认框里点「取消」时 confirm.js 会
// preventDefault，这里检测 defaultPrevented 就不再进入加载态。
(function () {
	"use strict";

	function button(form, submitter) {
		if (submitter && submitter.tagName === "BUTTON" && submitter.type === "submit" && submitter.form === form) {
			return submitter;
		}
		var btn = form.querySelector('button[type="submit"]');
		// 有些页面把输入框和按钮写在 form 之外，用 form 属性归属（例如
		// 系统设置分组卡片），这时按钮不在 form 内部，需要按 form id 找。
		if (!btn && form.id) {
			btn = document.querySelector('button[type="submit"][form="' + form.id + '"]');
		}
		return btn;
	}

	function removeProxy(form) {
		form.querySelectorAll('input[data-ui-submit-proxy="1"]').forEach(function (input) {
			input.remove();
		});
	}

	function setLoading(form, loading, submitter) {
		var btn = button(form, submitter);
		if (!btn) {
			return;
		}
		if (loading) {
			if (btn.disabled) {
				return;
			}
			// 提交按钮一旦被 disabled，浏览器就不会把它的 name/value 放进表单数据，
			// 多动作按钮（例如批量启用/停用/删除）会因此丢掉动作值。禁用前先复制一份隐藏字段。
			if (btn.name) {
				removeProxy(form);
				var proxy = document.createElement("input");
				proxy.type = "hidden";
				proxy.name = btn.name;
				proxy.value = btn.value;
				proxy.setAttribute("data-ui-submit-proxy", "1");
				form.appendChild(proxy);
			}
			btn.dataset.idleLabel = btn.textContent;
			btn.textContent = "保存中…";
			btn.disabled = true;
		} else if (btn.dataset.idleLabel) {
			btn.textContent = btn.dataset.idleLabel;
			delete btn.dataset.idleLabel;
			btn.disabled = false;
			removeProxy(form);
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
		setLoading(form, true, event.submitter || null);
	});

	// htmx 失败（4xx/5xx）不会跳转，需要把按钮恢复可点。
	document.addEventListener("htmx:afterRequest", function (event) {
		var form = event.target.closest ? event.target.closest("form") : null;
		if (form && form.tagName === "FORM") {
			setLoading(form, false, null);
		}
	});

	window.addEventListener("pageshow", function () {
		var buttons = document.querySelectorAll("button[data-idle-label]");
		for (var i = 0; i < buttons.length; i++) {
			var form = buttons[i].form;
			if (form) {
				setLoading(form, false, buttons[i]);
			}
		}
	});
})();