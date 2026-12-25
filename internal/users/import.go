package users

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/csvx"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/mail"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/web/httpx"
	"github.com/hezhengyue/go-web-base/platform/web/taskview"
)

// ImportMaxRows 是一次批量导入的行数上限。上限的作用是保护内存和 SMTP：
// 2000 行按每行一次 bcrypt + 一次发信估算，也要跑十几分钟。
const ImportMaxRows = 2000

// ImportMaxBytes 是单个上传文件的字节上限。2000 行正常远小于这个值，
// 这里防的是畸形文件把内存吃满；整体读出内存是为了先做编码探测。
const ImportMaxBytes = 16 << 20

// importModule 是任务模块名，状态接口要用它挡住跨模块串用任务 ID。
const importModule = "users-import"

// importTokenMaxLen 限制幂等键的长度。token 来自表单，不设上限时一个畸形请求
// 就能用超长字符串撑大 jobs 的幂等键；正常值是 32 个十六进制字符。
const importTokenMaxLen = 64

// rollbackTimeout 是回滚账号的独立时限。回滚不能继承已经取消的任务 context
// （服务停止时它已 cancel，BeginTx 会立刻失败），但也不能无限等下去。
const rollbackTimeout = 5 * time.Second

// importEncodingChoice 解析上传页「文件编码」的选择：空串与 "auto" 表示
// 自动识别，合法编码返回对应常量，其它值返回错误而不是悄悄降级成自动识别。
func importEncodingChoice(v string) (csvx.Encoding, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "auto":
		return "", nil
	case "utf-8", "utf8":
		return csvx.UTF8, nil
	case "gbk":
		return csvx.GBK, nil
	case "utf-16le", "utf16le":
		return csvx.UTF16LE, nil
	case "utf-16be", "utf16be":
		return csvx.UTF16BE, nil
	default:
		return "", errors.New("文件编码选择不合法，请刷新页面后重试")
	}
}

// Invite 是发给新账号的开通通知。密码只在这里出现一次，不写日志、不写审计。
type Invite struct {
	To          string
	DisplayName string
	Username    string
	Password    string
}

// Notifier 负责投递开通邮件。导入使用快照后的 InviteSender，测试可以用假实现。
type Notifier interface {
	SendInvite(ctx context.Context, in Invite) error
}

type importRow struct {
	line     int
	username string
	display  string
	email    string
	role     string
}

// importForm 渲染上传表单。GET /admin/users/import
// 带 ?job= 时渲染进度页：任务 ID 走查询参数，避免 /admin/users/{id}/edit
// 与 /admin/users/import/{id} 这类通配符互相冲突。
func (h *Handler) importForm(w http.ResponseWriter, r *http.Request) {
	csrf := ctxutil.Session(r.Context()).CSRF
	if id := r.URL.Query().Get("job"); id != "" {
		h.renderImportJob(w, r, id, csrf)
		return
	}
	token, err := newImportToken()
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	h.page(w, r, "导入用户", ImportUsers(csrf, "", h.mailReady(), token))
}

func (h *Handler) renderImportJob(w http.ResponseWriter, r *http.Request, id, csrf string) {
	snap, err := h.tasks.Get(r.Context(), id, h.actor(r).ID)
	if err != nil || snap.Module != importModule {
		http.NotFound(w, r)
		return
	}
	s := ctxutil.Session(r.Context())
	h.page(w, r, "导入进度", ImportJob(csrf, id, importNote(r), taskview.ToSnapshot(snap), s.HasPermission(rbac.PermTasksWrite)))
}

// importNote 把"忽略了几列"翻译成一句提示。计数来自 importJobURL 写进去的
// 整数参数；解析失败或越界一律当作没有提示，不显示可疑数字。
func importNote(r *http.Request) string {
	used, ok := queryCount(r, "used")
	if !ok {
		return ""
	}
	ignored, _ := queryCount(r, "ignored")
	unknown, _ := queryCount(r, "unknown")
	if ignored == 0 && unknown == 0 {
		return ""
	}
	var skipped []string
	if ignored > 0 {
		skipped = append(skipped, fmt.Sprintf("%d 个只导出列", ignored))
	}
	if unknown > 0 {
		skipped = append(skipped, fmt.Sprintf("%d 个未知列", unknown))
	}
	return fmt.Sprintf("本次导入使用 %d 个字段，忽略 %s。", used, strings.Join(skipped, "、"))
}

// queryCount 读取非负整数查询参数，上限 10000，防止有人手动构造一个巨大的数。
func queryCount(r *http.Request, key string) (int, bool) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 10000 {
		return 0, false
	}
	return n, true
}

// smtpConfig 返回当前设置里的 SMTP 配置。ok=false 时 reason 是给管理员看的
// 原因；这里会做完整的静态校验，避免"建了账号才发现 SMTP 密码没配"。
func (h *Handler) smtpConfig() (mail.Config, string, bool) {
	if h.settings == nil {
		return mail.Config{}, "邮件服务未配置", false
	}
	cfg, ok := h.settings.SMTPConfig()
	if !ok {
		return mail.Config{}, "邮件服务未配置或未启用", false
	}
	if _, err := mail.NewSMTP(cfg); err != nil {
		return mail.Config{}, "SMTP 配置不完整：" + err.Error(), false
	}
	return cfg, "", true
}

// mailReady 判断邮件是否已配置并可通过静态校验：没配置时前端先提示，
// 提交后服务端还会再拦一次。
func (h *Handler) mailReady() bool {
	_, _, ok := h.smtpConfig()
	return ok
}

// importStart 接收 CSV、登记任务并立即返回进度页。POST /admin/users/import
func (h *Handler) importStart(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseMultipartForm(w, r, 16<<20) {
		return
	}
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "任务中心未初始化")
		return
	}
	// 没有 worker 生命周期就不接单：降级成裸 goroutine 会让导入在数据库关闭
	// 之后还在写库。这个判断放在最前面，避免"读完文件才发现跑不起来"。
	if h.workers == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "后台任务管理器未初始化，无法执行导入")
		return
	}
	cfg, reason, ok := h.smtpConfig()
	if !ok {
		h.renderImportError(w, r, reason+"，请先在「系统设置 → 邮件服务」里完成配置")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		h.renderImportError(w, r, "请选择要导入的 CSV 文件")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, ImportMaxBytes+1))
	if err != nil {
		h.renderImportError(w, r, "读取上传文件失败，请重新选择文件")
		return
	}
	if len(data) > ImportMaxBytes {
		h.renderImportError(w, r, "文件超过 16MB，请拆分后再导入")
		return
	}
	if len(data) == 0 {
		h.renderImportError(w, r, "上传的文件是空的")
		return
	}
	// Excel 工作簿是二进制容器，按 CSV 读只会得到一堆乱码；这里按文件头直接
	// 拦住，并给出"另存为"的具体做法，而不是让管理员去猜为什么全是问号。
	if kind := csvx.WorkbookKind(data); kind != "" {
		h.renderImportError(w, r, "不支持 Excel 工作簿（"+kind+"），请在 Excel 里「另存为」CSV 或「Unicode 文本」后再上传")
		return
	}
	// 编码与分隔符默认自动识别，不让管理员去猜「Excel 导出的是 GBK 还是 UTF-16」。
	// 文件已经整份读进内存（≤16MiB），所以按全文判定编码；只截 64KiB 会漏掉
	// "前面全是 ASCII、后面才是 GBK 中文"的文件。分隔符仍只看表头那条记录。
	// 无 BOM 且 UTF-8/GBK 都能解释时检测会失败（避免中文姓名被静默解错），
	// 此时由上传页的「文件编码」让用户明确选择。
	var enc csvx.Encoding
	var delim rune
	choice, choiceErr := importEncodingChoice(r.FormValue("encoding"))
	if choiceErr != nil {
		h.renderImportError(w, r, choiceErr.Error())
		return
	}
	if choice != "" {
		enc = choice
		delim, err = csvx.ValidateEncoding(data, enc)
	} else {
		enc, delim, err = csvx.DetectFull(data)
	}
	if err != nil {
		h.renderImportError(w, r, err.Error())
		return
	}
	parsed, err := parseImportCSV(bytes.NewReader(data), enc, delim)
	if err != nil {
		h.renderImportError(w, r, err.Error())
		return
	}
	rows := parsed.rows
	actor := h.actor(r)
	// 幂等：导入页每次渲染生成一个随机 token，双击或浏览器重放同一表单会
	// 命中同一个任务，不会重复建号。
	token := strings.TrimSpace(r.FormValue("import_token"))
	if token == "" {
		// 没有随表单带来的令牌时现生成一个。随机源不可用就不要伪造占位：
		// 占位串过不了下面的白名单，会让用户看到"令牌不合法"这种误导性提示。
		token, err = newImportToken()
		if err != nil {
			h.backendError(w, r, err)
			return
		}
	}
	// token 直接进幂等键：只约束长度和字符集，不做归一化，否则不同表单会被
	// 静默合并成同一个任务。
	if len(token) > importTokenMaxLen || !isImportToken(token) {
		h.renderImportError(w, r, "导入令牌不合法，请刷新页面后重试")
		return
	}
	// 快照这份配置：运行期间管理员改 SMTP 设置不会影响本批用户。
	notifier := NewInviteSender(cfg, h.settings.Get("site_name"), h.settings.SiteBaseURL(), h.log)
	snap, created, err := h.tasks.Submit(r.Context(), taskcenter.StartRequest{
		Module:         importModule,
		Type:           importModule,
		Title:          "导入用户",
		OwnerID:        actor.ID,
		OwnerName:      actor.Name,
		ClientIP:       actor.IP,
		Total:          len(rows),
		IdempotencyKey: "import:" + token,
	}, func(ctx context.Context, handle *taskcenter.Handle) error {
		return h.runImport(ctx, handle, actor, rows, notifier)
	})
	if err != nil {
		switch {
		case errors.Is(err, taskcenter.ErrTooManyRunning):
			h.renderImportError(w, r, "已有导入任务在运行，请等它结束后再试")
		case errors.Is(err, taskcenter.ErrStopped):
			h.renderImportError(w, r, "服务正在停止，请稍后再试")
		default:
			h.backendError(w, r, err)
		}
		return
	}
	if !created {
		http.Redirect(w, r, "/admin/users/import?job="+url.QueryEscape(snap.ID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, importJobURL(snap.ID, parsed), http.StatusSeeOther)
}

// importJobURL 生成进度页地址。被忽略的列数通过整数查询参数带过去：
// 只放我们自己算出来的计数，不把用户文件里的表头文字塞进 URL（那等于让
// 请求方决定页面上显示什么）。
func importJobURL(id string, parsed parsedImport) string {
	u := "/admin/users/import?job=" + url.QueryEscape(id)
	if parsed.ignoredExport > 0 || parsed.unknown > 0 {
		q := url.Values{}
		q.Set("used", strconv.Itoa(parsed.used))
		q.Set("ignored", strconv.Itoa(parsed.ignoredExport))
		q.Set("unknown", strconv.Itoa(parsed.unknown))
		u += "&" + q.Encode()
	}
	return u
}

// importState 返回任务快照 JSON。轮询接口必须校验归属，否则知道 ID 就能看
// 别人导入的错误明细。GET /admin/users/import/state?job=xxx
func (h *Handler) importState(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("job")
	snap, err := h.tasks.Get(r.Context(), id, h.actor(r).ID)
	if err != nil || snap.Module != importModule {
		httpx.Error(w, r, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(taskview.ToSnapshot(snap)); err != nil {
		h.log.Error("write import state", "error", err)
	}
}

// runImport 在后台逐行建号并发信。每行独立事务；发信失败时删除刚建的账号，
// 避免留下"有账号但收不到密码"的孤儿。独立 goroutine 必须自己 recover：
// HTTP 中间件的 Recover 捕获不到这里的 panic。ctx 在服务停止时被取消，用于
// 让任务尽快退出。
//
// 这里只做最后兜底（例如建号事务内部 panic）：把已经完成的统计写进去，
// 再把错误返回给任务中心落成 failed。拿不到"当前行建的是哪个账号"，
// 逐行回滚由 importOne 负责。任务状态（cancelled/interrupted/failed/succeeded）
// 全部由任务中心根据 ctx 取消原因和返回错误统一落盘。
func (h *Handler) runImport(ctx context.Context, handle *taskcenter.Handle, actor Actor, rows []importRow, notifier Notifier) (retErr error) {
	created, failed, unknown := 0, 0, 0
	// saveStats 可以在任何退出路径安全调用（包括 panic 恢复和 ctx 取消）：
	// 管理员需要知道"停之前到底开出去多少个账号、失败多少行"。
	saveStats := func() {
		_ = handle.SetStats([]taskcenter.Stat{
			{Key: "created", Label: "已开通", Value: created},
			{Key: "failed", Label: "失败", Value: failed},
			{Key: "unknown", Label: "待确认", Value: unknown},
		})
	}
	defer func() {
		if rec := recover(); rec != nil {
			h.log.Error("users import panic", "job", handle.ID(), "panic", rec)
			saveStats()
			retErr = fmt.Errorf("导入任务异常终止：%v", rec)
		}
	}()
	for i, row := range rows {
		if ctx.Err() != nil {
			break
		}
		if err := h.importOne(ctx, actor, row, notifier); err != nil {
			if errors.Is(err, mail.ErrDeliveryUnknown) {
				unknown++
			} else {
				failed++
			}
			_ = handle.AddError(row.line, err.Error())
		} else {
			created++
		}
		_ = handle.Progress(i + 1)
	}
	saveStats()
	if ctx.Err() != nil {
		// 交给任务中心区分用户取消（cancelled）与服务停止（interrupted）。
		return ctx.Err()
	}
	if unknown > 0 {
		// 这些账号已经建好、邮件可能已经发出，不能按"失败"处理，也不能
		// 让任务显示成功——必须留下明确的人工核对入口。
		return fmt.Errorf("%d 行邮件投递结果未知，相关账号已保留，请检查收件情况并人工处理", unknown)
	}
	if created == 0 && failed > 0 {
		return errors.New("所有行都导入失败，请根据错误明细修正后重试")
	}
	return nil
}

// importOne 处理一行：校验 → 建号 → 发信 → 失败回滚。
func (h *Handler) importOne(ctx context.Context, actor Actor, row importRow, notifier Notifier) error {
	password, err := security.GenerateTemporaryPassword()
	if err != nil {
		return fmt.Errorf("生成初始密码失败: %w", err)
	}
	roleID, err := h.roleIDForImport(ctx, actor, row.role)
	if err != nil {
		return err
	}
	userID, err := CreateUserTx(ctx, h.db, h.q, h.log, CreateUserInput{
		Username: row.username, DisplayName: row.display, Email: row.email,
		Password: password, RoleID: roleID, Actor: actor,
	})
	if err != nil {
		return err
	}
	// 发信必须包一层 recover：邮件实现 panic 时要走到下面的回滚，而不是让
	// panic 直接冲到 runImport 的 recover——那条路径只标记任务失败，刚建的
	// 账号会留在库里。
	if err := sendInviteSafely(ctx, notifier, Invite{
		To: row.email, DisplayName: row.display, Username: row.username, Password: password,
	}); err != nil {
		// 投递结果未知：结束标记已经提交，邮件可能已经发出。此时删账号会让
		// 用户收到密码却登录不了，所以保留账号，交由管理员核对收件情况。
		if errors.Is(err, mail.ErrDeliveryUnknown) {
			h.log.Error("users import delivery unknown",
				"user_id", userID, "username", row.username, "error", err)
			return fmt.Errorf("邮件投递结果未知，账号已保留，请检查收件情况并人工处理该账号（用户名 %s）: %w", row.username, err)
		}
		// 回滚：邮件明确没发出去，账号对用户不可用。回滚失败必须如实告诉操作者，
		// 不能声称"已回滚"而实际留下一个收不到密码的账号。
		//
		// 回滚用独立的 context：服务停止时 ctx 已经取消，直接拿它开事务会失败，
		// 结果就是"该回滚但回滚不了"。这里只借一个 5 秒的清理窗口，不继承取消。
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		if delErr := DeleteUserTx(rollbackCtx, h.db, h.q, h.log, userID, actor); delErr != nil {
			h.log.Error("rollback imported user", "user_id", userID, "error", delErr)
			return fmt.Errorf("邮件发送失败，且回滚账号失败（%v），请手动处理该账号: %w", delErr, err)
		}
		return fmt.Errorf("邮件发送失败，已回滚该行: %w", err)
	}
	return nil
}

// sendInviteSafely 把发信调用包一层 recover，把 panic 转成普通错误，让调用方
// 继续走"回滚账号"的路径。邮件实现里的 bug 不应该以"留下孤儿账号"收场。
func sendInviteSafely(ctx context.Context, notifier Notifier, in Invite) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("邮件发送异常: %v", rec)
		}
	}()
	return notifier.SendInvite(ctx, in)
}

// roleIDForImport 把 CSV 里的角色名称解析成角色主键。空值表示不分配。
//
// 填的是**角色名称**（「角色与权限」页面上显示的那个），不是内部 code：
// 自定义角色的 code 是随机串（role_3f9a1c0b7d），界面上从不出现，写给人看的
// 表格里不可能让管理员去填它。比较规则与角色名称唯一约束一致
// （rbac.RoleNameKey：去首尾空白、忽略大小写）。
//
// 超级管理员不在导入范围内：它受 DeleteUserTx 保护，发信失败时无法回滚。
// 一个用户只挂一个角色（user_roles.user_id 是主键），所以一行只接受一个名称，
// 名称里的逗号、分号都是合法字符，不做任何拆分。
func (h *Handler) roleIDForImport(ctx context.Context, actor Actor, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, nil
	}
	roles, err := h.q.ListRoles(ctx)
	if err != nil {
		return 0, fmt.Errorf("查询角色失败: %w", err)
	}
	key := rbac.RoleNameKey(name)
	var role store.Role
	found := 0
	for _, r := range roles {
		if rbac.RoleNameKey(r.Name) == key {
			role = r
			found++
		}
	}
	switch found {
	case 0:
		return 0, fmt.Errorf("角色 %q 不存在，请填「角色与权限」页面里的角色名称", name)
	case 1:
	default:
		return 0, fmt.Errorf("角色名称 %q 不唯一，请到「角色与权限」页面确认", name)
	}
	if role.Code == rbac.SystemAdminCode {
		return 0, errors.New("批量导入不能分配「超级管理员」角色，请使用「新建用户」单独创建")
	}
	// 非超级管理员不能通过导入绕过权限范围，这里先拦一次，CreateUserTx 还会再校验。
	if !actor.IsAdmin() {
		rows, err := h.q.ListRolePermissions(ctx, role.ID)
		if err != nil {
			return 0, fmt.Errorf("查询角色权限失败: %w", err)
		}
		perms := make([]string, 0, len(rows))
		for _, p := range rows {
			perms = append(perms, p.Permission)
		}
		if !rbac.Covers(actor.Permissions, perms) {
			return 0, fmt.Errorf("不能授予超出自己权限范围的角色 %q", role.Name)
		}
	}
	return role.ID, nil
}

// parsedImport 是一次解析的结果：行数据 + 表头识别情况。
// 后三个计数只用于给管理员一句提示——"这次用了几个字段、忽略了哪些列"。
type parsedImport struct {
	rows          []importRow
	used          int
	ignoredExport int
	unknown       int
}

// parseImportCSV 把上传文件解析成行。表头按 userSchema 映射：列顺序可以不同，
// 中文表头与英文别名等价，"只导出"列（ID、状态、创建时间）和未知列被忽略并计数。
// 缺少必需列（用户名、邮箱）整体拒绝；邮箱为空的行也整体拒绝，避免无意义的
// 建号再回滚。
//
// 只有表头、没有数据行是合法的：返回空切片，调用方登记一个 total=0 的任务，
// 进度页显示"已完成 / 0 行"，与 jobs 对 total=0 的约定一致。
func parseImportCSV(src io.Reader, enc csvx.Encoding, delim rune) (parsedImport, error) {
	var out parsedImport
	rd, err := csvx.NewReader(src, csvx.ReaderOptions{
		Encoding:  enc,
		Delimiter: delim,
		// 保持 encoding/csv 的严格引号模式：这里会建号、发密码邮件，宁可让
		// 格式错误的文件明确报"引号不合法"，也不要宽松解析把多行拼进一列。
		LazyQuotes:           false,
		NormalizeLineEndings: true,
	})
	if err != nil {
		return out, fmt.Errorf("读取 CSV 失败: %v", err)
	}
	header, err := rd.Header()
	if err != nil {
		return out, fmt.Errorf("读取表头失败: %v", err)
	}
	m, err := userSchema.MapHeaders(header)
	if err != nil {
		return out, err
	}
	out.used = len(m.Recognized)
	out.ignoredExport = len(m.IgnoredExportOnly)
	out.unknown = len(m.Unknown)

	rows := make([]importRow, 0, 64)
	seenUser := map[string]bool{}
	seenEmail := map[string]bool{}
	for {
		rec, err := rd.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, importReadError(err)
		}
		line := rd.Line()
		values, err := m.Row(rec)
		if err != nil {
			return out, fmt.Errorf("第 %d 行：%w", line, err)
		}
		row := importRow{
			line:     line,
			username: values["username"],
			display:  values["display_name"],
			email:    values["email"],
			role:     values["role"],
		}
		if row.username == "" && row.display == "" && row.email == "" && row.role == "" {
			continue // 空行
		}
		// 显示名不是必需列：留空时用用户名顶上，避免"账号能用但列表里没名字"。
		if row.display == "" {
			row.display = row.username
		}
		// 邮箱是开通邮件的投递地址，导入场景下必须填；手动建号仍允许留空。
		if row.email == "" {
			return out, fmt.Errorf("第 %d 行：邮箱不能为空", line)
		}
		if len(rows) >= ImportMaxRows {
			return out, fmt.Errorf("单次最多导入 %d 行，请拆分文件", ImportMaxRows)
		}
		// 文件内部的重复先拦掉：数据库唯一约束会报错，但错误只到第二行，
		// 用户还得自己回去找哪一行撞了。用户名大小写敏感，邮箱统一小写比较。
		if seenUser[row.username] {
			return out, fmt.Errorf("第 %d 行用户名 %q 在文件内重复", line, row.username)
		}
		seenUser[row.username] = true
		if seenEmail[row.email] {
			return out, fmt.Errorf("第 %d 行邮箱 %q 在文件内重复", line, row.email)
		}
		seenEmail[row.email] = true
		rows = append(rows, row)
	}
	out.rows = rows
	return out, nil
}

// importReadError 把 csvx 的结构化解析错误原样往外传。用 %w 而不是自己拼
// "第 N 行解析失败: 原因"——ParseError 里已经带列号，重拼一遍就会把
// "第 2 行第 4 列" 退化成 "第 2 行"，用户仍然不知道是哪个单元格写坏了。
func importReadError(err error) error {
	var pe *csvx.ParseError
	if errors.As(err, &pe) {
		return fmt.Errorf("CSV 解析失败：%w", pe)
	}
	return fmt.Errorf("读取 CSV 失败: %v", err)
}

// importTemplate 下载一份示例 CSV：表头与示例值都来自 userSchema，
// 带 UTF-8 BOM，管理员照着格式填好再上传。编码与分隔符由导入端自动识别，
// 这里固定 UTF-8 + 逗号，Excel 双击打开也不会乱码。
func (h *Handler) importTemplate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="`+csvx.SanitiseFilename("users-import-template", "csv")+`"`)
	w.Header().Set("Cache-Control", "no-store")
	cw, err := csvx.NewWriter(w, csvx.WriterOptions{})
	if err != nil {
		h.log.Error("import template writer", "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	// 示例行只说明字段格式，不承诺"下载即可导入"：邮箱示例故意留空
	// （example.com 不可收信），角色示例也留空（全新实例只有超级管理员，
	// 写死任何角色名都会因角色不存在而失败）。
	for _, rec := range userSchema.Template() {
		_ = cw.Write(rec)
	}
	if err := cw.Flush(); err != nil {
		h.log.Error("import template write", "error", err)
	}
}

// importColumnHint 是上传页"需要的列"里的一行说明。
type importColumnHint struct {
	Header   string
	Required bool
	Note     string
}

// importColumnHints 从 userSchema 的导入字段生成说明。表头、方向、数值规则
// 与说明文字都在 schema 一处定义，这里不再维护第二张文案表。
func importColumnHints() []importColumnHint {
	fields := userSchema.ImportFields()
	out := make([]importColumnHint, 0, len(fields))
	for _, f := range fields {
		out = append(out, importColumnHint{Header: f.Header, Required: f.Required, Note: f.Description})
	}
	return out
}

// newImportToken 生成幂等令牌：16 字节 crypto/rand 转十六进制，必然落在
// isImportToken 的白名单内。随机源不可用时返回错误，由调用方给服务器错误——
// 不能退回"时间戳占位"：那种字符串含非十六进制字符，会被自己的白名单拒绝，
// 而且时间戳可预测，不适合做幂等键。
func newImportToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成导入令牌失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// isImportToken 只允许十六进制字符和 "-"（兼容历史令牌）。token 会进幂等键，
// 不做字符白名单就等于让请求方决定键的内容。
func isImportToken(s string) bool {
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F', r == '-':
		default:
			return false
		}
	}
	return s != ""
}

func (h *Handler) renderImportError(w http.ResponseWriter, r *http.Request, message string) {
	token, err := newImportToken()
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	h.page(w, r, "导入用户", ImportUsers(ctxutil.Session(r.Context()).CSRF, message, h.mailReady(), token))
}
