// 通用任务进度：轮询状态接口，就地更新进度条、计数、统计项与错误列表。
// 组件只认 status / total / done / stats / errors 这套通用字段，
// 不认识 created、updated、skipped 之类的业务含义。
(() => {
  const STATUS_TEXT = { running: "进行中", succeeded: "已完成", failed: "失败" };
  const MAX_ERROR_ROWS = 20;

  const roots = Array.from(document.querySelectorAll("[data-task-progress]"));
  if (!roots.length) return;

  const runtimes = [];

  const renderStats = (root, stats) => {
    const list = root.querySelector("[data-task-stats]");
    if (!list) return;
    if (!Array.isArray(stats) || !stats.length) {
      list.hidden = true;
      return;
    }
    list.hidden = false;
    list.replaceChildren(
      ...stats.map((stat) => {
        const li = document.createElement("li");
        const label = document.createElement("span");
        label.className = "task-stat-label";
        label.textContent = stat.label || stat.key || "";
        const value = document.createElement("strong");
        value.textContent = String(stat.value ?? 0);
        li.append(label, value);
        return li;
      })
    );
  };

  const renderErrors = (root, data) => {
    const box = root.querySelector("[data-task-errors]");
    const title = root.querySelector("[data-task-errors-title]");
    const list = root.querySelector("[data-task-error-list]");
    if (!box || !title || !list) return;
    const errors = Array.isArray(data.errors) ? data.errors : [];
    const total = Number(data.error_total || errors.length || 0);
    if (!total) {
      box.hidden = true;
      list.replaceChildren();
      return;
    }
    box.hidden = false;
    title.textContent =
      total > errors.length ? `错误明细（共 ${total} 条，仅显示前 ${errors.length} 条）` : `错误明细（${total} 条）`;
    list.replaceChildren(
      ...errors.slice(0, MAX_ERROR_ROWS).map((entry) => {
        const li = document.createElement("li");
        li.textContent = entry.line ? `第 ${entry.line} 行：${entry.message}` : entry.message;
        return li;
      })
    );
    if (errors.length > MAX_ERROR_ROWS) {
      const li = document.createElement("li");
      li.className = "muted";
      li.textContent = `另有 ${errors.length - MAX_ERROR_ROWS} 条未展开，请在导入结果里查看完整记录。`;
      list.append(li);
    }
  };

  const render = (root, data) => {
    const total = Number(data.total || 0);
    const handled = Number(data.done || 0);
    const percent =
      total > 0 ? Math.min(100, Math.round((handled / total) * 100)) : data.status === "succeeded" ? 100 : 0;

    const fill = root.querySelector("[data-task-fill]");
    if (fill) fill.style.width = percent + "%";
    const bar = root.querySelector("[data-task-bar]");
    if (bar) bar.setAttribute("aria-valuenow", String(percent));

    const count = root.querySelector("[data-task-count]");
    if (count) count.textContent = total > 0 ? `${handled} / ${total}` : String(handled);
    const pct = root.querySelector("[data-task-percent]");
    if (pct) pct.textContent = percent + "%";

    const badge = root.querySelector("[data-task-status]");
    if (badge) {
      badge.textContent = STATUS_TEXT[data.status] || data.status || "";
      badge.classList.remove("task-status-running", "task-status-succeeded", "task-status-failed");
      if (data.status) badge.classList.add("task-status-" + data.status);
    }
    root.dataset.taskStatus = data.status || "";
    renderStats(root, data.stats);
    renderErrors(root, data);
  };

  const expire = (root) => {
    const hint = root.querySelector("[data-task-expired]");
    if (hint) hint.hidden = false;
  };

  const start = (root) => {
    const url = root.dataset.stateUrl;
    if (!url) return;
    const state = { timer: null, delay: 1000, finished: false, inflight: false };

    const schedule = (ms) => {
      if (state.finished) return;
      state.timer = window.setTimeout(tick, ms);
    };

    const tick = async () => {
      // inflight 防止切回前台时 resume() 与正在进行的请求叠成两条轮询链。
      if (state.finished || state.inflight) return;
      if (document.hidden) {
        // 页面在后台时放慢，回到前台立刻补一次，避免无意义的请求。
        schedule(2000);
        return;
      }
      state.inflight = true;
      try {
        const res = await fetch(url, {
          headers: { Accept: "application/json" },
          credentials: "same-origin",
          cache: "no-store",
        });
        // 404 与 403 都按"看不到这个任务"处理，不区分是过期还是无权查看。
        if (res.status === 404 || res.status === 403) {
          expire(root);
          state.finished = true;
          return;
        }
        if (!res.ok) throw new Error("HTTP " + res.status);
        const data = await res.json();
        render(root, data);
        if (data.status && data.status !== "running") {
          state.finished = true;
          return;
        }
        state.delay = 1000;
      } catch (err) {
        // 网络抖动按指数退避重试，最长 10 秒一次，不打扰用户。
        state.delay = Math.min(state.delay * 2, 10000);
      } finally {
        state.inflight = false;
        // 统一在 finally 里续期，避免成功/失败两条路径各自 schedule 出双链。
        if (!state.finished) schedule(state.delay);
      }
    };

    runtimes.push({
      resume() {
        if (state.finished) return;
        if (state.timer) window.clearTimeout(state.timer);
        tick();
      },
    });
    tick();
  };

  roots.forEach(start);

  // 只绑一次：多个任务同时挂在页面上时不会重复注册监听。
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) return;
    runtimes.forEach((rt) => rt.resume());
  });
})();
