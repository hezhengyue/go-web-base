package middleware

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"goweb/internal/web/httpx"
)

// MultipartOverhead 是 multipart 报文的固定开销预留：boundary、每个 part
// 的头部、其他表单字段都要占字节。只按文件大小设置请求体上限，真实请求
// 一定会在最后几百字节被 MaxBytesReader 截断。
const MultipartOverhead = 1 << 20

// MultipartBodyLimit 把单文件上限换算成 HTTP 请求体上限。
//
// 业务要求"单个文件不超过 15 MiB"时，应该登记
// MaxBytes: MultipartBodyLimit(15<<20)，而不是直接写 15 MiB。
func MultipartBodyLimit(fileBytes int64) int64 {
	if fileBytes <= 0 {
		return 0
	}
	return fileBytes + MultipartOverhead
}

// UploadRoute 描述一条路由的体积 / 执行预算。
type UploadRoute struct {
	// Pattern 是 Go 1.22 ServeMux 风格的模式，例如：
	//   "POST /persons/{id}/photo"
	//   "POST /persons/import"
	// 不写方法前缀时按 POST 处理；只允许 POST。
	Pattern string
	// MaxBytes 是这条路由的请求体上限，0 表示用 MaxBody 的默认值。
	// 单文件上限记得先过 MultipartBodyLimit 换算。
	MaxBytes int64
	// Timeout 是这条路由的请求超时，0 表示用 RequestTimeoutWithUpload
	// 的默认上传预算。它只影响 request context，不能超过 http.Server
	// 的连接层超时，否则声明的窗口永远不会到达（见 app.go）。
	Timeout time.Duration
	// AnyBody 让登记在**非 multipart** 的 POST 上也命中，用于给同步长任务
	// （例如 SMTP 测试发信）放宽 request context，而不放大请求体。
	// 这类登记必须把 MaxBytes 留 0：体积继续走 MaxBody 的全局默认值。
	AnyBody bool
}

// UploadPolicy 是 MaxBody 与 RequestTimeoutWithUpload 共用的路由预算表。
// 两个中间件必须持有同一个实例，不允许各自维护路径集合。
type UploadPolicy struct {
	mux    *http.ServeMux
	routes map[string]UploadRoute
}

// NewUploadPolicy 编译登记表。模式非法或重复会在启动阶段返回错误，
// 而不是等到第一次上传才发现规则没生效。
func NewUploadPolicy(routes ...UploadRoute) (*UploadPolicy, error) {
	p := &UploadPolicy{
		mux:    http.NewServeMux(),
		routes: make(map[string]UploadRoute, len(routes)),
	}
	for _, route := range routes {
		pattern, err := normalizeUploadPattern(route.Pattern)
		if err != nil {
			return nil, err
		}
		// 负数不是"使用默认值"的写法，写错时必须启动期就报错，而不是悄悄
		// 退回默认限制、等用户上传时才看到 413。
		if route.MaxBytes < 0 {
			return nil, fmt.Errorf("middleware: 上传路由 %q 的请求体限制不能为负数（0 表示默认）", pattern)
		}
		if route.Timeout < 0 {
			return nil, fmt.Errorf("middleware: 上传路由 %q 的上传超时不能为负数（0 表示默认）", pattern)
		}
		// AnyBody 登记只是"延长执行窗口"，顺带放宽请求体会把普通表单
		// 的攻击面一起放大；必须在启动期拒绝这种组合。
		if route.AnyBody && route.MaxBytes != 0 {
			return nil, fmt.Errorf("middleware: 长任务路由 %q 不能同时放宽请求体上限", pattern)
		}
		if _, dup := p.routes[pattern]; dup {
			return nil, fmt.Errorf("middleware: 上传路由重复登记 %q", pattern)
		}
		if err := p.register(pattern); err != nil {
			return nil, err
		}
		route.Pattern = pattern
		p.routes[pattern] = route
	}
	return p, nil
}

// register 把模式挂到内部 mux。ServeMux.Handle 对非法或冲突模式会 panic，
// 这里转成 error，避免启动期直接崩。
func (p *UploadPolicy) register(pattern string) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("middleware: 上传路由模式 %q 无效：%v", pattern, rec)
		}
	}()
	p.mux.Handle(pattern, http.NotFoundHandler())
	return nil
}

// Match 判断请求命中了哪条路由。普通上传路由只有 POST + multipart/form-data
// 才命中；AnyBody 登记的同步长任务允许任意 Content-Type（仍是 POST）。
// GET、未登记路径一律返回 false。
func (p *UploadPolicy) Match(r *http.Request) (UploadRoute, bool) {
	if p == nil || r == nil || r.Method != http.MethodPost {
		return UploadRoute{}, false
	}
	_, pattern := p.mux.Handler(r)
	if pattern == "" {
		return UploadRoute{}, false
	}
	route, ok := p.routes[pattern]
	if !ok {
		return UploadRoute{}, false
	}
	if !route.AnyBody && !httpx.IsMultipartForm(r) {
		return UploadRoute{}, false
	}
	return route, true
}

// Routes 返回编译后的登记表，顺序不保证，供启动日志与测试使用。
func (p *UploadPolicy) Routes() []UploadRoute {
	if p == nil {
		return nil
	}
	out := make([]UploadRoute, 0, len(p.routes))
	for _, route := range p.routes {
		out = append(out, route)
	}
	return out
}

// normalizeUploadPattern 统一成 "POST <path pattern>"：只允许 POST，
// 没写方法的补上，方法写错直接报错而不是静默忽略。
func normalizeUploadPattern(pattern string) (string, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return "", fmt.Errorf("middleware: 上传路由模式不能为空")
	}
	fields := strings.Fields(pattern)
	switch len(fields) {
	case 1:
		if !strings.HasPrefix(fields[0], "/") {
			return "", fmt.Errorf("middleware: 上传路由模式 %q 必须以 / 开头", pattern)
		}
		return http.MethodPost + " " + fields[0], nil
	case 2:
		if !strings.EqualFold(fields[0], http.MethodPost) {
			return "", fmt.Errorf("middleware: 上传路由只支持 POST，收到 %q", fields[0])
		}
		if !strings.HasPrefix(fields[1], "/") {
			return "", fmt.Errorf("middleware: 上传路由模式 %q 必须以 / 开头", pattern)
		}
		return http.MethodPost + " " + fields[1], nil
	default:
		return "", fmt.Errorf("middleware: 上传路由模式 %q 格式不对，应形如 \"POST /a/{id}/b\"", pattern)
	}
}
