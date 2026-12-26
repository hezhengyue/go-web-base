// confirm.js —— 为带 data-confirm 的表单提供二次确认弹框。
//
// 页面 CSP 是 script-src 'self'，内联 onsubmit="return confirm(...)" 会被浏览器
// 直接拦掉（点击即提交，确认框永不出现）。这里用外部脚本 + data 属性，
// 并用 <dialog> 替代 window.confirm，和全站提示框保持同一套样式。
(function () {
	"use strict";

	function ask(message, danger) {
		return new Promise(function (resolve) {
			var dialog = document.createElement("dialog");
			dialog.className = "ui-dialog " + (danger ? "danger" : "warn");
			dialog.setAttribute("aria-labelledby", "confirm-dialog-title");
			dialog.innerHTML =
				'<div class="modal-card">' +
				'<div class="modal-head"><span class="modal-icon" aria-hidden="true">!</span><strong id="confirm-dialog-title">请确认</strong></div>' +
				'<p class="modal-body"></p>' +
				'<div class="modal-acts">' +
				'<button type="button" class="ui-btn ui-btn--secondary" data-act="cancel">取消</button>' +
				'<button type="button" class="ui-btn ui-btn--primary" data-act="ok">确定</button>' +
				"</div></div>";
			dialog.querySelector(".modal-body").textContent = message;
			if (danger) {
				dialog.querySelector('button[data-act="ok"]').className = "ui-btn ui-btn--danger";
			}

			function finish(ok) {
				if (dialog.open) {
					dialog.close();
				}
				dialog.remove();
				resolve(ok);
			}

			dialog.addEventListener("click", function (event) {
				if (event.target === dialog) {
					finish(false);
					return;
				}
				var button = event.target.closest("button[data-act]");
				if (button) {
					finish(button.getAttribute("data-act") === "ok");
				}
			});
			dialog.addEventListener("cancel", function (event) {
				event.preventDefault();
				finish(false);
			});

			document.body.appendChild(dialog);
			if (typeof dialog.showModal === "function") {
				dialog.showModal();
			} else {
				dialog.setAttribute("open", "");
			}
			var ok = dialog.querySelector('button[data-act="ok"]');
			if (ok) {
				ok.focus();
			}
		});
	}

	// 必须用捕获阶段：htmx 在表单自身的 submit 监听器里就会发请求，
	// 冒泡到 document 再拦截时请求已经发出去了，页面看起来就是“没确认就删除”。
	// 捕获阶段先拦住事件，等用户点「确定」后再 requestSubmit 重新触发。
	document.addEventListener("submit", function (event) {
		var form = event.target;
		if (!form || form.tagName !== "FORM") {
			return;
		}
		var message = form.getAttribute("data-confirm");
		if (!message) {
			return;
		}
		// 已经确认过（重新提交）就放行，避免弹两次。
		if (form.dataset.confirmed === "1") {
			delete form.dataset.confirmed;
			return;
		}
		// 先拦住这次提交（htmx 看到 defaultPrevented 也不会发请求），
		// 等用户点「确定」再重新触发一次。
		event.preventDefault();
		event.stopImmediatePropagation();
		var danger = form.getAttribute("data-confirm-tone") === "danger";
		var submitter = event.submitter || null;
		ask(message, danger).then(function (ok) {
			if (!ok) {
				return;
			}
			form.dataset.confirmed = "1";
			if (typeof form.requestSubmit === "function") {
				form.requestSubmit(submitter);
			} else {
				form.submit();
			}
		});
	}, true);
})();
