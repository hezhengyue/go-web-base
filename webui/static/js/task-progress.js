// 通用任务进度：轮询状态接口，就地更新进度条、计数、统计项与错误列表。
// 组件只认 status / total / done / stats / errors 这套通用字段，
// 不认识 created、updated、skipped 之类的业务含义。
//
// 支持 htmx 局部替换：脚本暴露 window.TaskProgress.init(root)，
// 首次加载自动初始化整页，htmx:afterSwap 后自动初始化新插入的卡片，
// htmx:beforeCleanupElement 时停掉被移除卡片的轮询。
(() => {
  const STATUS_TEXT = {
    queued: "排队中",
    running: "进行中",
    succeeded: "已完成",
    failed: "失败",
    cancel_requested: "正在取消",
    cancelled: "已取消",
    interrupted: "已中断",
  };
  const STATUS_CLASS = {
    queued: "task-status-queued",
    running: "task-status-running",
    succeeded: "task-status-succeeded",
    failed: "task-status-failed",
    cancel_requested: "task-status-cancelling",
    cancelled: "task-status-cancelled",
    interrupted: "task-status-interrupted",
  };
  const TERMINAL = new Set(["succeeded", "failed", "cancelled", "interrupted"]);
  const PARTIAL_TEXT = "已完成 · 部分失败";
  const MAX_ERROR_ROWS = 20;
  const HOOK = "[data-task-progress]";

  // root 元素 -> runtime。用一个 Map 记录存活实例：
  // 既用于防重复初始化，也用于 htmx 清理和页面回到前台时的 resume。
  const runtimes = new Map();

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
    // 三个数字含义不同：
    //   total 后端统计的错误总数（可能大于已保存明细数）；
    //   saved 接口实际返回的明细条数（受 jobs.MaxErrors 限制）；
    //   shown 页面真正渲染的条数（受 MAX_ERROR_ROWS 限制）。
    const total = Number(data.error_total || errors.length || 0);
    const saved = errors.length;
    const shown = Math.min(saved, MAX_ERROR_ROWS);
    if (!total) {
      box.hidden = true;
      list.replaceChildren();
      return;
    }
    box.hidden = false;
    title.textContent =
      total > shown ? `错误明细（共 ${total} 条，显示前 ${shown} 条）` : `错误明细（${total} 条）`;
    list.replaceChildren(
      ...errors.slice(0, shown).map((entry) => {
        const li = document.createElement("li");
        li.textContent = entry.line ? `第 ${entry.line} 行：${entry.message}` : entry.message;
        return li;
      })
    );
    if (saved > shown || total > saved) {
      const li = document.createElement("li");
      li.className = "muted";
      const notes = [];
      if (saved > shown) notes.push(`另有 ${saved - shown} 条已保存明细未展示`);
      // 后端超过 MaxErrors 后只累计条数、不再保留明细，这里如实说明，
      // 不引导用户去一个并不存在的"完整记录"页面。
      if (total > saved) notes.push(`其余 ${total - saved} 条仅计数、未保留明细`);
      li.textContent = notes.join("；") + "。";
      list.append(li);
    }
  };

  const render = (root, data) => {
    const total = Number(data.total || 0);
    const handled = Number(data.done || 0);
    // total<=0 表示总量未知：进度条与百分比没有意义，只显示已处理数量。
    const known = total > 0;
    const percent = known ? Math.min(100, Math.round((handled / total) * 100)) : data.status === "succeeded" ? 100 : 0;

    const bar = root.querySelector("[data-task-bar]");
    if (bar) {
      bar.hidden = !known;
      bar.setAttribute("aria-valuenow", String(percent));
    }
    const fill = root.querySelector("[data-task-fill]");
    if (fill) fill.style.width = percent + "%";

    const count = root.querySelector("[data-task-count]");
    if (count) count.textContent = known ? `${handled} / ${total}` : `已处理 ${handled}`;
    const pct = root.querySelector("[data-task-percent]");
    if (pct) {
      pct.hidden = !known;
      pct.textContent = percent + "%";
    }

    const badge = root.querySelector("[data-task-status]");
    const partial = data.status === "succeeded" && Number(data.error_total || 0) > 0;
    if (badge) {
      badge.textContent = partial ? PARTIAL_TEXT : (STATUS_TEXT[data.status] || data.status || "");
      badge.classList.remove(
        "task-status-queued",
        "task-status-running",
        "task-status-cancelling",
        "task-status-succeeded",
        "task-status-partial",
        "task-status-failed",
        "task-status-cancelled",
        "task-status-interrupted"
      );
      if (partial) {
        badge.classList.add("task-status-partial");
      } else if (data.status) {
        badge.classList.add(STATUS_CLASS[data.status] || "task-status-" + data.status);
      }
    }
    const message = root.querySelector("[data-task-message]");
    if (message) {
      const text = typeof data.message === "string" ? data.message : "";
      message.textContent = text;
      message.hidden = !text;
    }
    const cancel = root.querySelector("[data-task-cancel]");
    if (cancel) {
      cancel.hidden = !(data.status === "queued" || data.status === "running");
    }
    root.dataset.taskStatus = data.status || "";
    renderStats(root, data.stats);
    renderErrors(root, data);
  };

  const expire = (root, message) => {
    const hint = root.querySelector("[data-task-expired]");
    if (!hint) return;
    if (message) hint.textContent = message;
    hint.hidden = false;
  };

  // fetch 默认跟随重定向：会话过期时状态接口可能 302 到登录页，
  // 最终拿到 200 + HTML。不能把它当 JSON 解析，更不能继续轮询。
  const redirectedToLogin = (res) => {
    if (!res.redirected || !res.url) return false;
    try {
      return /\/login\/?$/.test(new URL(res.url, window.location.href).pathname);
    } catch (err) {
      return false;
    }
  };

  const start = (root) => {
    // 同一张卡片只允许一条轮询链：htmx 多次 swap、手动 init 都不会叠加请求。
    if (runtimes.has(root)) return;
    const url = root.dataset.stateUrl;
    if (!url) return;
    const initialStatus = root.dataset.taskInitialStatus || "running";

    const state = { timer: null, delay: 1000, finished: false, inflight: false, controller: null };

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
      state.controller = typeof AbortController === "function" ? new AbortController() : null;
      try {
        const res = await fetch(url, {
          headers: { Accept: "application/json" },
          credentials: "same-origin",
          cache: "no-store",
          signal: state.controller ? state.controller.signal : undefined,
        });
        // 401 / 403 / 404 都按"看不到这个任务"处理：401 是会话过期，
        // 403/404 不区分任务过期还是无权查看。
        if (res.status === 401 || res.status === 403 || res.status === 404) {
          expire(
            root,
            res.status === 401 ? "登录状态已失效，请重新登录并刷新页面后查看任务结果。" : undefined
          );
          state.finished = true;
          return;
        }
        if (redirectedToLogin(res)) {
          expire(root, "登录状态已失效，请重新登录并刷新页面后查看任务结果。");
          state.finished = true;
          return;
        }
        if (!res.ok) throw new Error("HTTP " + res.status);
        const contentType = res.headers.get("Content-Type") || "";
        if (!contentType.toLowerCase().includes("application/json")) {
          // 200 但不是 JSON：多半是被反向代理或登录页接管了，继续轮询没有意义。
          expire(root, "任务状态无法获取（登录可能已失效），请刷新页面后重试。");
          state.finished = true;
          return;
        }
        const data = await res.json();
        if (state.finished) return; // 渲染前已被清理，丢弃这次结果。
        render(root, data);
        if (data.status && TERMINAL.has(data.status)) {
          state.finished = true;
          // 首屏就是终态时不刷新，避免刷新循环；只有本次真正从非终态
          // 跑到终态、且业务声明需要重新读取列表时才整页刷新。
          if (
            !TERMINAL.has(initialStatus) &&
            root.hasAttribute("data-task-reload-on-finish")
          ) {
            window.location.reload();
          }
          return;
        }
        state.delay = 1000;
      } catch (err) {
        if (state.finished || (err && err.name === "AbortError")) return;
        // 网络抖动按指数退避重试，最长 10 秒一次，不打扰用户。
        state.delay = Math.min(state.delay * 2, 10000);
      } finally {
        state.inflight = false;
        // 统一在 finally 里续期，避免成功/失败两条路径各自 schedule 出双链。
        if (!state.finished) schedule(state.delay);
      }
    };

    runtimes.set(root, {
      resume() {
        if (state.finished) return;
        if (state.timer) window.clearTimeout(state.timer);
        tick();
      },
      stop() {
        state.finished = true;
        if (state.timer) window.clearTimeout(state.timer);
        if (state.controller) state.controller.abort();
      },
    });

    tick();
  };

  const stop = (root) => {
    const runtime = runtimes.get(root);
    if (!runtime) return;
    runtime.stop();
    runtimes.delete(root);
  };

  // init 同时处理 root 本身与它的子元素：
  // htmx 可能替换卡片自身，也可能替换外层容器。
  const init = (root) => {
    if (!root) return;
    if (root.nodeType === 1) {
      if (root.matches(HOOK)) start(root);
      root.querySelectorAll(HOOK).forEach(start);
      return;
    }
    // document / document fragment：整片扫描。
    if (root.nodeType === 9 || root.nodeType === 11) {
      root.querySelectorAll(HOOK).forEach(start);
    }
  };

  window.TaskProgress = { init };

  init(document);

  // htmx 换入新内容后自动接管；同一元素重复触发时由 runtimes 去重。
  document.addEventListener("htmx:afterSwap", (evt) => init(evt.target));
  // htmx 移除元素前停掉轮询，避免定时器持有已脱离文档的节点。
  document.addEventListener("htmx:beforeCleanupElement", (evt) => {
    const el = evt.target;
    if (!el || el.nodeType !== 1) return;
    if (el.matches(HOOK)) stop(el);
    el.querySelectorAll(HOOK).forEach(stop);
  });

  // 只绑一次：多个任务同时挂在页面上时不会重复注册监听。
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) return;
    runtimes.forEach((rt) => rt.resume());
  });
})();
