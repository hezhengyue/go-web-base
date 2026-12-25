package csvschema

import (
	"fmt"
	"strings"
)

// Mapping 是一份具体文件的表头到字段的映射结果。
//
// 它同时记录"用了哪些字段"和"忽略了哪些列"：后者不是错误，但必须让操作者
// 知道——把导出文件改一改传回来时，ID、状态、创建时间不会生效。
type Mapping struct {
	schema  Schema
	index   map[string]int    // Key → 列下标
	headers map[string]string // Key → 文件里出现的原始表头
	columns int               // 表头总列数，用来校验每条记录的字段数
	// emptyColumns 是末尾允许保留的空表头列下标。这些列本身没有名字，
	// 但数据单元格必须为空——有内容同样属于"静默丢数据"。
	emptyColumns []int

	// Recognized 是被采用的导入字段 Key，按字段定义顺序。
	Recognized []string
	// IgnoredExportOnly 是"只导出"字段在文件里出现的列（原始表头）。
	IgnoredExportOnly []string
	// Unknown 是不属于任何字段的列（原始表头）。
	Unknown []string
}

// MapHeaders 把文件表头映射到字段。列顺序可以任意；表头的大小写与首尾空白
// 不影响匹配；中文表头与英文别名等价。
//
// 拒绝的情况：表头重复、同一字段出现两次（中文表头与英文别名各写一遍）、
// 缺少必需列、中间列的表头为空。忽略的情况：只导出字段、未知列。
// 末尾的空表头列（可以连续多个）是常见现象（Excel 另存多出分隔符），允许忽略；但中间
// 出现空表头意味着那一列的数据没人认领，必须报错而不是悄悄丢掉。末尾空表头
// 对应单元格如果写了值，同样按"没有表头但有数据"拒绝。
func (s Schema) MapHeaders(header []string) (*Mapping, error) {
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("字段定义有误: %w", err)
	}
	if len(header) == 0 {
		return nil, fmt.Errorf("表头为空，无法识别列")
	}
	lastNonEmpty := -1
	for i, h := range header {
		if strings.TrimSpace(h) != "" {
			lastNonEmpty = i
		}
	}
	if lastNonEmpty < 0 {
		return nil, fmt.Errorf("表头为空，无法识别列")
	}
	lookup := map[string]Field{}
	for _, f := range s.Fields {
		for _, h := range append([]string{f.Header}, f.Aliases...) {
			lookup[normaliseKey(h)] = f
		}
	}

	m := &Mapping{
		schema:  s,
		index:   map[string]int{},
		headers: map[string]string{},
		columns: len(header),
	}
	seenCol := map[string]string{} // 规范化表头 → 原始表头
	for i, raw := range header {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			if i < lastNonEmpty {
				return nil, fmt.Errorf("表头第 %d 列为空，无法识别列（只允许末尾出现空表头列）", i+1)
			}
			// 末尾空表头允许存在，但那一列的数据必须为空；有值就是没人认领的数据。
			m.emptyColumns = append(m.emptyColumns, i)
			continue
		}
		norm := normaliseKey(raw)
		if prev, ok := seenCol[norm]; ok {
			return nil, fmt.Errorf("表头「%s」重复出现，请只保留一列", prev)
		}
		seenCol[norm] = raw

		f, ok := lookup[norm]
		if !ok {
			m.Unknown = append(m.Unknown, raw)
			continue
		}
		if prev, dup := m.headers[f.Key]; dup {
			return nil, fmt.Errorf("字段「%s」在表头里出现了两次（「%s」与「%s」），请只保留一个", f.Header, prev, raw)
		}
		m.headers[f.Key] = raw
		if !f.Import {
			m.IgnoredExportOnly = append(m.IgnoredExportOnly, raw)
			continue
		}
		m.index[f.Key] = i
		m.Recognized = append(m.Recognized, f.Key)
	}
	// 识别结果按字段定义顺序输出，与实际列顺序无关：调用方遍历 Recognized
	// 时拿到的永远是稳定的顺序。
	recognized := m.Recognized[:0]
	for _, f := range s.Fields {
		if _, ok := m.index[f.Key]; ok {
			recognized = append(recognized, f.Key)
		}
	}
	m.Recognized = recognized

	var missing []string
	for _, f := range s.Fields {
		if f.Required {
			if _, ok := m.index[f.Key]; !ok {
				missing = append(missing, f.Header)
			}
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("表头缺少必需列：%s", strings.Join(missing, "、"))
	}
	return m, nil
}

// Template 生成导入模板：表头 + 一行示例。返回二维表而不是字符串，
// 由调用方用 csvx.Writer 写出——BOM、转义、公式注入防护都在那一层，
// csvschema 不重复实现写文件。
func (s Schema) Template() [][]string {
	fields := s.ImportFields()
	header := make([]string, len(fields))
	example := make([]string, len(fields))
	for i, f := range fields {
		header[i] = f.Header
		example[i] = f.Example
	}
	return [][]string{header, example}
}

// Index 返回字段在记录里的列下标。
func (m *Mapping) Index(key string) (int, bool) {
	i, ok := m.index[key]
	return i, ok
}

// Row 把一条记录里"被采用的导入字段"取出来，套用 Normalize，按 Key 返回。
// 表头里没有的可选字段不会出现在结果里；但每条记录的字段数必须与表头一致，
// 少一列说明文件本身坏了，不能把缺的那列当成空值继续导入。
func (m *Mapping) Row(rec []string) (map[string]string, error) {
	if len(rec) != m.columns {
		return nil, fmt.Errorf("记录有 %d 列，与表头的 %d 列不一致", len(rec), m.columns)
	}
	// 末尾空表头只是为了兼容多余分隔符；如果那一列真的写了数据，必须报错，
	// 不能因为"表头没名字"就把数据丢掉。
	for _, i := range m.emptyColumns {
		if v := strings.TrimSpace(rec[i]); v != "" {
			return nil, fmt.Errorf("第 %d 列没有表头，但包含数据 %q；请检查该行分隔符数量：字段内含逗号、引号或换行时，需用英文双引号整体包裹", i+1, clipCell(v))
		}
	}
	out := make(map[string]string, len(m.index))
	for _, key := range m.Recognized {
		f, ok := m.field(key)
		if !ok {
			continue
		}
		v := rec[m.index[key]]
		if f.Normalize != nil {
			nv, err := f.Normalize(v)
			if err != nil {
				return nil, fmt.Errorf("「%s」列取值有误：%w", f.Header, err)
			}
			v = nv
		}
		out[key] = v
	}
	return out, nil
}

// clipCell 把错误里展示的单元格值限制在 20 个字符以内，避免整段备注或
// 超长 URL 把报错行撑爆；截断点落在 rune 边界，不会切坏 UTF-8。
func clipCell(s string) string {
	const max = 20
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// field 按 Key 找字段定义。
func (m *Mapping) field(key string) (Field, bool) {
	for _, f := range m.schema.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}
