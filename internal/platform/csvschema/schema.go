// Package csvschema 定义"一张表的数据交换格式"：字段叫什么、表头写什么、
// 能不能进、能不能出、哪一列必需、导入时怎么归一化、导出时怎么格式化。
//
// 它只做**字段层**的通用工作，不碰业务：
//   - 不读文件、不写文件（编码、BOM、分隔符、公式注入防护都在 csvx）；
//   - 不依赖数据库、HTTP、RBAC；
//   - 不做业务校验（邮箱是否合法、用户名是否唯一、角色是否存在），
//     这些留在业务模块里。
//
// 一份 Schema 同时服务三个出口：完整导出（Export 字段）、导入（Import 字段）、
// 导入模板（Import 字段 + Example）。新增字段只需要改一处。
package csvschema

import (
	"errors"
	"fmt"
	"strings"
)

// Field 是一个字段的交换定义。
type Field struct {
	// Key 是程序内部使用的字段名，业务用它取值、填值。
	Key string
	// Header 是正式导出与模板使用的表头（约定用中文）。
	Header string
	// Aliases 兼容历史表头（多为英文），导入时与 Header 等价。
	Aliases []string
	// Import / Export 决定方向。两个都为 false 的字段没有意义。
	Import bool
	Export bool
	// Required 表示"导入时这一列必须存在"；单元格里的值是否允许为空，
	// 由业务自己判断——不同模块的必填规则差别很大。
	Required bool
	// Example 是导入模板里的示例值。留空表示该列示例为空。
	Example string
	// Description 是给操作者看的一句话说明，上传页的"需要的列"直接用它。
	// csvschema 自己不读它，只是让字段定义和页面说明共用一处来源。
	Description string
	// Normalize 在导入时把原始单元格转成标准写法（去空白、统一大小写等）。
	Normalize func(string) (string, error)
	// Format 在导出时把业务值转成展示值（状态码转中文、时间戳转时间等）。
	Format func(string) string
}

// Schema 是一张表的字段集合，顺序即导出列顺序与模板列顺序。
type Schema struct {
	Fields []Field
}

// ImportFields 返回允许导入的字段，按定义顺序。
func (s Schema) ImportFields() []Field {
	out := make([]Field, 0, len(s.Fields))
	for _, f := range s.Fields {
		if f.Import {
			out = append(out, f)
		}
	}
	return out
}

// ExportFields 返回允许导出的字段，按定义顺序。
func (s Schema) ExportFields() []Field {
	out := make([]Field, 0, len(s.Fields))
	for _, f := range s.Fields {
		if f.Export {
			out = append(out, f)
		}
	}
	return out
}

// Validate 检查字段定义本身是否自洽。它只做结构校验，不看具体数据。
func (s Schema) Validate() error {
	if len(s.Fields) == 0 {
		return errors.New("字段定义为空")
	}
	keys := map[string]string{}    // 规范化 Key → 原始 Key
	headers := map[string]string{} // 规范化表头/别名 → Key
	for _, f := range s.Fields {
		if strings.TrimSpace(f.Key) == "" {
			return fmt.Errorf("字段 %q 缺少 Key", f.Header)
		}
		// Key 是业务取值用的 map 键，带首尾空格会变成另一个键：Validate 放行
		// 的话，业务读 values["username"] 只会拿到空值，很难查。
		if f.Key != strings.TrimSpace(f.Key) {
			return fmt.Errorf("字段 Key %q 含首尾空白", f.Key)
		}
		if strings.TrimSpace(f.Header) == "" {
			return fmt.Errorf("字段 %q 缺少表头", f.Key)
		}
		if f.Header != strings.TrimSpace(f.Header) {
			return fmt.Errorf("字段 %q 的表头 %q 含首尾空白", f.Key, f.Header)
		}
		if !f.Import && !f.Export {
			return fmt.Errorf("字段 %q 既不允许导入也不允许导出", f.Key)
		}
		if f.Required && !f.Import {
			return fmt.Errorf("字段 %q 标记为必需，但不允许导入", f.Key)
		}
		if prev, ok := keys[normaliseKey(f.Key)]; ok {
			return fmt.Errorf("字段 Key %q 与 %q 重复", f.Key, prev)
		}
		keys[normaliseKey(f.Key)] = f.Key
		for _, h := range append([]string{f.Header}, f.Aliases...) {
			h = strings.TrimSpace(h)
			if h == "" {
				return fmt.Errorf("字段 %q 含空表头", f.Key)
			}
			if prev, ok := headers[normaliseKey(h)]; ok {
				if prev == f.Key {
					return fmt.Errorf("字段 %q 的表头 / 别名 %q 重复", f.Key, h)
				}
				return fmt.Errorf("表头 %q 同时属于字段 %q 与 %q", h, prev, f.Key)
			}
			headers[normaliseKey(h)] = f.Key
		}
	}
	return nil
}

// normaliseKey 是表头与 Key 的比较口径：去首尾空白 + 忽略大小写。
// 不做全角/同形字折叠——那会让"看起来一样"的表头悄悄合并，宁可报重复。
func normaliseKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
