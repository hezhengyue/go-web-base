package csvschema

import "fmt"

// ExportHeaders 按定义顺序生成导出表头。只导出字段参与，导入标记不影响顺序。
func (s Schema) ExportHeaders() []string {
	fields := s.ExportFields()
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = f.Header
	}
	return out
}

// ExportRow 按导出字段顺序把业务值排成一行，并套用 Format。
// values 的键是 Field.Key；缺任何一个导出字段都返回错误，避免静默写出空列。
func (s Schema) ExportRow(values map[string]string) ([]string, error) {
	fields := s.ExportFields()
	out := make([]string, len(fields))
	for i, f := range fields {
		v, ok := values[f.Key]
		if !ok {
			return nil, fmt.Errorf("导出缺少字段 %q 的值", f.Key)
		}
		if f.Format != nil {
			v = f.Format(v)
		}
		out[i] = v
	}
	return out, nil
}

// ExportOnlyHeaders 返回"只导出、不能导入"的表头。上传页用它提前说明：
// 从导出文件直接导入时，这些列会被忽略。
func (s Schema) ExportOnlyHeaders() []string {
	var out []string
	for _, f := range s.Fields {
		if f.Export && !f.Import {
			out = append(out, f.Header)
		}
	}
	return out
}
