// toast.js —— 右上角 Toast。
//
// 服务端渲染的 Toast 带 data-duration（毫秒，0 表示不自动消失）；
// htmx 动作失败时服务端通过 HX-Trigger 发 webui:toast 事件，这里补建一个。
(function () {
	"use strict";

	function stack() {
		return document.getElementById("toast-stack");
	}

	function arm(el) {
		if (el.dataset.toastInit === "1") {
			return;
		}
		el.dataset.toastInit = "1";
		var duration = parseInt(el.getAttribute("data-duration") || "3000", 10);
		if (duration > 0) {
			window.setTimeout(function () {
				remove(el);
			}, duration);
		}
	}

	function remove(el) {
		if (el && el.parentNode) {
			el.parentNode.removeChild(el);
		}
	}

	function init(root) {
		var scope = root && root.querySelectorAll ? root : document;
		var list = scope.querySelectorAll("[data-toast]");
		for (var i = 0; i < list.length; i++) {
			arm(list[i]);
		}
	}

	function show(detail) {
		var host = stack();
		if (!host || !detail || !detail.message) {
			return;
		}
		var box = document.createElement("div");
		box.className = "ui-toast " + (detail.tone || "success");
		box.setAttribute("role", "status");
		box.setAttribute("data-toast", "");
		box.setAttribute("data-duration", String(detail.duration == null ? 3000 : detail.duration));

		var text = document.createElement("span");
		text.className = "toast-text";
		text.textContent = detail.message;

		var close = document.createElement("button");
		close.type = "button";
		close.className = "toast-close";
		close.setAttribute("data-toast-close", "");
		close.setAttribute("aria-label", "关闭");
		close.textContent = "×";

		box.appendChild(text);
		box.appendChild(close);
		host.appendChild(box);
		arm(box);
	}

	document.addEventListener("click", function (event) {
		var close = event.target.closest("[data-toast-close]");
		if (close) {
			remove(close.closest("[data-toast]"));
		}
	});

	// HX-Trigger: {"webui:toast":{"message":"...","tone":"error","duration":5000}}
	document.addEventListener("webui:toast", function (event) {
		show(event.detail);
	});

	document.addEventListener("htmx:afterSwap", function (event) {
		init(event.target);
	});

	if (document.readyState === "loading") {
		document.addEventListener("DOMContentLoaded", function () {
			init(document);
		});
	} else {
		init(document);
	}
})();
