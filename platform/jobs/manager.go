package jobs

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"
)

// Defaults 是没显式配置时的取值：完成的任务留半小时，同时最多跑 8 个，
// 每个任务保留最近 100 条错误。
const (
	DefaultTTL        = 30 * time.Minute
	DefaultMaxRunning = 8
	DefaultMaxErrors  = 100
	// DefaultStaleAfter 是 running 任务被判定为「卡死」的时长。业务如果
	// panic、提前 return 或忘了调 Finish，任务会永远占着 MaxRunning 名额，
	// 攒够 8 个之后所有新任务都会 ErrTooManyRunning。超过这个时长仍没有
	// 任何进度更新，就自动标记为失败并释放名额。
	DefaultStaleAfter = 2 * time.Hour
)

// StaleMessage 是自动判定卡死时写进错误列表的说明。
const StaleMessage = "任务长时间没有进展，已自动标记失败"

// MaxErrorMessageRunes 是单条任务错误消息保留的最大字符数（含截断时补的
// 省略号）。业务把整行异常 CSV 塞进 message 时，一条就能占掉几百 KB 内存；
// 截断只影响文案展示，行号和错误总数照常统计。
const MaxErrorMessageRunes = 1024

// Options 配置管理器。零值可用，缺省项按 Defaults 补齐。
type Options struct {
	// TTL 是任务结束后保留多久，过期后从内存删除。
	TTL time.Duration
	// MaxRunning 是同时处于 running 的任务数上限，防止一次导入把 CPU 和
	// 数据库连接占满。
	MaxRunning int
	// MaxErrors 是单个任务保留的错误条数上限，超出只累计 ErrorTotal，
	// 避免一个全是坏行的文件把内存吃光。
	MaxErrors int
	// StaleAfter 是 running 任务多久没有任何更新就被判定卡死。大文件导入
	// 务必在循环里持续调 Progress，否则超过这个时长会被误判；确实要跑更久
	// 的模块把它调大，设为负数则关闭该保护。
	StaleAfter time.Duration
	// Now 仅测试使用，留空取 time.Now。
	Now func() time.Time
}

type task struct {
	id      string
	module  string
	ownerID int64
	// idemKey 是 StartOnce 的幂等键（module|ownerID|key 归一化后的字符串），
	// Start 创建的任务为空。
	idemKey string
	status  Status
	total   int
	done    int
	stats   []Stat
	errors  []Entry
	errTot  int
	created time.Time
	updated time.Time
}

// Manager 是并发安全的任务表。它只保存进程内状态：进程重启或崩溃后进度、
// 结果和幂等键都会丢失，不负责断点续跑、重试或调度。需要重启恢复的业务必须
// 自建数据库任务表/Outbox，不要把它当持久化队列。
type Manager struct {
	mu         sync.RWMutex
	tasks      map[string]*task
	idem       map[string]string
	ttl        time.Duration
	maxRunning int
	maxErrors  int
	staleAfter time.Duration
	now        func() time.Time
}

// New 创建管理器。
func New(opt Options) *Manager {
	m := &Manager{
		tasks:      make(map[string]*task),
		idem:       make(map[string]string),
		ttl:        opt.TTL,
		maxRunning: opt.MaxRunning,
		maxErrors:  opt.MaxErrors,
		staleAfter: opt.StaleAfter,
		now:        opt.Now,
	}
	if m.ttl <= 0 {
		m.ttl = DefaultTTL
	}
	if m.maxRunning <= 0 {
		m.maxRunning = DefaultMaxRunning
	}
	if m.maxErrors <= 0 {
		m.maxErrors = DefaultMaxErrors
	}
	if m.staleAfter == 0 {
		m.staleAfter = DefaultStaleAfter
	}
	if m.now == nil {
		m.now = time.Now
	}
	return m
}

// Start 登记一个新任务并返回 ID。module 由调用方给（例如 "persons"），
// ownerID 是发起人，二者都会在 Lookup 时校验。
func (m *Manager) Start(module string, ownerID int64, total int) (string, error) {
	id, _, err := m.start(module, ownerID, "", total)
	return id, err
}

// StartOnce 是带幂等键的 Start：同一 module、ownerID、key 在任务存活
// （含已结束但未过 TTL）期间只会有一个任务。created 表示这次是否新建，
// 业务据此决定要不要启动新的 goroutine。
//
// key 为空时退化为 Start（每次新建），方便调用方统一走一个入口。
// 幂等记录随任务一起在 TTL 过期时清理，进程重启后自然失效。
func (m *Manager) StartOnce(module string, ownerID int64, key string, total int) (string, bool, error) {
	if key == "" {
		id, err := m.Start(module, ownerID, total)
		return id, err == nil, err
	}
	return m.start(module, ownerID, key, total)
}

func (m *Manager) start(module string, ownerID int64, key string, total int) (string, bool, error) {
	if total < 0 {
		total = 0
	}
	idemKey := ""
	if key != "" {
		// \x00 不会出现在模块名和业务 key 里，用它拼接避免前缀歧义。
		idemKey = fmt.Sprintf("%s\x00%d\x00%s", module, ownerID, key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purgeLocked(m.now())
	if idemKey != "" {
		if id, ok := m.idem[idemKey]; ok {
			if _, alive := m.tasks[id]; alive {
				return id, false, nil
			}
			// 防御：幂等表指向了不存在的任务（理论上 purgeLocked 会同步清理）。
			delete(m.idem, idemKey)
		}
	}
	running := 0
	for _, t := range m.tasks {
		if t.status == StatusRunning {
			running++
		}
	}
	if running >= m.maxRunning {
		return "", false, ErrTooManyRunning
	}
	id, err := newID()
	if err != nil {
		return "", false, err
	}
	now := m.now()
	m.tasks[id] = &task{
		id: id, module: module, ownerID: ownerID, idemKey: idemKey,
		status: StatusRunning, total: total,
		stats: []Stat{}, errors: []Entry{},
		created: now, updated: now,
	}
	if idemKey != "" {
		m.idem[idemKey] = id
	}
	return id, true, nil
}

// Progress 更新已处理条数。total > 0 时 done 夹在 0..total 之间；
// total <= 0 表示总量未知，只保证不小于 0、允许一直累加，进度页
// 只显示已处理数量而不显示百分比。
func (m *Manager) Progress(id string, done int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return ErrNotFound
	}
	if t.status != StatusRunning {
		return ErrFinished
	}
	if done < 0 {
		done = 0
	}
	if t.total > 0 && done > t.total {
		done = t.total
	}
	t.done = done
	t.updated = m.now()
	return nil
}

// SetStats 整体替换统计项。业务每批处理完算一次新的统计值即可，不需要
// 递增接口，避免并发累加写出半截数据。
func (m *Manager) SetStats(id string, stats []Stat) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return ErrNotFound
	}
	if t.status != StatusRunning {
		return ErrFinished
	}
	t.stats = append([]Stat(nil), stats...)
	t.updated = m.now()
	return nil
}

// AddError 记录一条错误。超过 MaxErrors 后只累计总数，不再保存明细。
func (m *Manager) AddError(id string, line int, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return ErrNotFound
	}
	if t.status != StatusRunning {
		return ErrFinished
	}
	t.errTot++
	if len(t.errors) < m.maxErrors {
		t.errors = append(t.errors, Entry{Line: line, Message: clipMessage(message)})
	}
	t.updated = m.now()
	return nil
}

// Finish 标记任务成功结束。
func (m *Manager) Finish(id string) error {
	return m.close(id, StatusSucceeded, "")
}

// Fail 标记任务整体失败，并把原因写进错误列表。
func (m *Manager) Fail(id, message string) error {
	return m.close(id, StatusFailed, message)
}

func (m *Manager) close(id string, status Status, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return ErrNotFound
	}
	if t.status != StatusRunning {
		return ErrFinished
	}
	t.status = status
	if message != "" {
		t.errTot++
		if len(t.errors) < m.maxErrors {
			t.errors = append(t.errors, Entry{Message: clipMessage(message)})
		}
	}
	t.updated = m.now()
	return nil
}

// Lookup 返回快照。任务不存在、已过期、或被别人发起时一律返回
// ErrNotFound 语义的 false——调用方不能仅凭 ID 读别人的任务。
// 模块级权限（例如该用户能否查看 persons 模块）由 HTTP 层按快照的
// Module 再判一次。
//
// 查询前先清理过期任务，所以"刚过 TTL"的请求不会读到陈旧结果；
// 用写锁是因为顺带删除，查询频率只有每秒一次，可以接受。
func (m *Manager) Lookup(id string, ownerID int64) (Snapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purgeLocked(m.now())
	t, ok := m.tasks[id]
	if !ok || t.ownerID != ownerID {
		return Snapshot{}, false
	}
	return t.snapshot(), true
}

// Purge 删除已结束且超过 TTL 的任务，返回删除数量。可以定时调用，
// 也可以依赖 Lookup/Start 里的顺带清理。
func (m *Manager) Purge() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.purgeLocked(m.now())
}

func (m *Manager) purgeLocked(now time.Time) int {
	removed := 0
	for id, t := range m.tasks {
		if t.status == StatusRunning {
			// 卡死兜底：长时间没有任何更新就判失败，把 MaxRunning 名额让出来。
			// 先判 updated 再判 created，业务正常推进时 updated 会一直刷新。
			if m.staleAfter > 0 && now.Sub(t.updated) >= m.staleAfter {
				t.status = StatusFailed
				t.errTot++
				if len(t.errors) < m.maxErrors {
					t.errors = append(t.errors, Entry{Message: StaleMessage})
				}
				t.updated = now
			}
			continue
		}
		if now.Sub(t.updated) >= m.ttl {
			delete(m.tasks, id)
			// 幂等记录必须跟任务同生共死，否则过期后 StartOnce 永远拿到
			// 一个查不到的任务 ID。
			if t.idemKey != "" && m.idem[t.idemKey] == id {
				delete(m.idem, t.idemKey)
			}
			removed++
		}
	}
	return removed
}

// Len 返回当前内存中的任务数，供运维指标与测试使用。
func (m *Manager) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.tasks)
}

func (t *task) snapshot() Snapshot {
	// 空列表也返回 []Stat{} / []Entry{}，JSON 里是 [] 而不是 null：
	// 进度接口的契约是数组，外部前端不该为 null 单独写分支。
	stats := make([]Stat, len(t.stats))
	copy(stats, t.stats)
	entries := make([]Entry, len(t.errors))
	copy(entries, t.errors)
	return Snapshot{
		ID: t.id, Module: t.module, Status: t.status,
		Total: t.total, Done: t.done,
		Stats:      stats,
		Errors:     entries,
		ErrorTotal: t.errTot,
		CreatedAt:  t.created,
		UpdatedAt:  t.updated,
	}
}

// clipMessage 把错误消息压到 MaxErrorMessageRunes 个字符以内，截断点落在
// UTF-8 字符边界上，末尾补省略号表示还有后续内容。AddError 与 Fail 共用，
// 保证两条入口的行为一致。
func clipMessage(s string) string {
	// 快速路径：字节数不超过上限时，字符数必然也不超过。
	if len(s) <= MaxErrorMessageRunes {
		return s
	}
	if utf8.RuneCountInString(s) <= MaxErrorMessageRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == MaxErrorMessageRunes-1 {
			return s[:i] + "…"
		}
		count++
	}
	return s
}

func newID() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}
