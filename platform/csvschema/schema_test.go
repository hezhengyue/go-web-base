package csvschema

import (
	"strings"
	"testing"
)

func testSchema() Schema {
	return Schema{Fields: []Field{
		{Key: "id", Header: "ID", Export: true},
		{
			Key: "username", Header: "用户名", Aliases: []string{"username"},
			Import: true, Export: true, Required: true, Example: "zhangsan",
			Normalize: func(v string) (string, error) { return strings.TrimSpace(v), nil },
		},
		{
			Key: "email", Header: "邮箱", Aliases: []string{"email"},
			Import: true, Export: true, Required: true, Example: "a@example.com",
			Normalize: func(v string) (string, error) { return strings.ToLower(strings.TrimSpace(v)), nil },
		},
		{Key: "status", Header: "状态", Export: true, Format: func(v string) string { return "状态:" + v }},
	}}
}

func TestValidateRejectsBrokenDefinitions(t *testing.T) {
	cases := map[string]Schema{
		"空定义":   {},
		"缺 Key": {Fields: []Field{{Header: "名字", Import: true}}},
		"缺表头":   {Fields: []Field{{Key: "name", Import: true}}},
		"没有方向":  {Fields: []Field{{Key: "name", Header: "名字"}}},
		"必需但不导入": {Fields: []Field{
			{Key: "name", Header: "名字", Export: true, Required: true},
		}},
		"Key 重复": {Fields: []Field{
			{Key: "name", Header: "名字", Import: true},
			{Key: "NAME", Header: "名称", Import: true},
		}},
		"表头重复": {Fields: []Field{
			{Key: "a", Header: "名字", Import: true},
			{Key: "b", Header: "名字", Import: true},
		}},
		"同一字段内表头撞别名": {Fields: []Field{
			{Key: "source_image_url", Header: "源图片URL", Aliases: []string{"源图片url"}, Import: true},
		}},
		"别名撞别人的表头": {Fields: []Field{
			{Key: "a", Header: "名字", Aliases: []string{"名称"}, Import: true},
			{Key: "b", Header: "名称", Import: true},
		}},
		"空别名": {Fields: []Field{
			{Key: "a", Header: "名字", Aliases: []string{"  "}, Import: true},
		}},
		"Key 含首尾空白": {Fields: []Field{
			{Key: " name ", Header: "名字", Import: true},
		}},
		"表头含首尾空白": {Fields: []Field{
			{Key: "name", Header: " 名字 ", Import: true},
		}},
	}
	for name, s := range cases {
		if err := s.Validate(); err == nil {
			t.Fatalf("%s: Validate() = nil, want error", name)
		}
	}
	if err := testSchema().Validate(); err != nil {
		t.Fatalf("testSchema.Validate() = %v, want nil", err)
	}

	// 同一字段的表头与别名重复时，不能报成"两个字段冲突"。
	sameField := Schema{Fields: []Field{
		{Key: "source_image_url", Header: "源图片URL", Aliases: []string{"源图片url"}, Import: true},
	}}
	err := sameField.Validate()
	if err == nil || !strings.Contains(err.Error(), "表头 / 别名") || !strings.Contains(err.Error(), `字段 "source_image_url"`) {
		t.Fatalf("same-field duplicate = %v, want field-level duplicate hint", err)
	}
	if strings.Contains(err.Error(), "同时属于字段") {
		t.Fatalf("same-field duplicate used the cross-field message: %v", err)
	}
}

func TestExportHeadersAndRow(t *testing.T) {
	s := testSchema()
	if got := strings.Join(s.ExportHeaders(), "|"); got != "ID|用户名|邮箱|状态" {
		t.Fatalf("ExportHeaders = %q", got)
	}
	row, err := s.ExportRow(map[string]string{
		"id": "7", "username": "zhangsan", "email": "a@example.com", "status": "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(row, "|") != "7|zhangsan|a@example.com|状态:active" {
		t.Fatalf("ExportRow = %q", row)
	}
	// 少一个导出字段必须报错，不能静默输出空列。
	if _, err := s.ExportRow(map[string]string{"id": "7"}); err == nil {
		t.Fatal("ExportRow with missing key = nil error")
	}
}

func TestTemplateUsesImportFieldsOnly(t *testing.T) {
	rows := testSchema().Template()
	if len(rows) != 2 {
		t.Fatalf("Template rows = %d, want header + 1 example", len(rows))
	}
	if strings.Join(rows[0], "|") != "用户名|邮箱" {
		t.Fatalf("template header = %v", rows[0])
	}
	if strings.Join(rows[1], "|") != "zhangsan|a@example.com" {
		t.Fatalf("template example = %v", rows[1])
	}
}

func TestExportOnlyHeaders(t *testing.T) {
	if got := strings.Join(testSchema().ExportOnlyHeaders(), "|"); got != "ID|状态" {
		t.Fatalf("ExportOnlyHeaders = %q", got)
	}
}

// MapHeaders 是导入侧的核心：列序无关、大小写与首尾空白无关、中英文等价，
// 只导出列与未知列忽略并计数。
func TestMapHeadersMapsByName(t *testing.T) {
	m, err := testSchema().MapHeaders([]string{" 邮箱 ", "备注", "状态", "USERNAME"})
	if err != nil {
		t.Fatalf("MapHeaders = %v", err)
	}
	if strings.Join(m.Recognized, "|") != "username|email" {
		t.Fatalf("Recognized = %v", m.Recognized)
	}
	if strings.Join(m.IgnoredExportOnly, "|") != "状态" {
		t.Fatalf("IgnoredExportOnly = %v", m.IgnoredExportOnly)
	}
	if strings.Join(m.Unknown, "|") != "备注" {
		t.Fatalf("Unknown = %v", m.Unknown)
	}
	if i, ok := m.Index("email"); !ok || i != 0 {
		t.Fatalf("Index(email) = %d, %v; want 0", i, ok)
	}
}

func TestMapHeadersRejectsDuplicatesAndMissingRequired(t *testing.T) {
	cases := map[string]struct {
		header []string
		want   string
	}{
		"同名表头出现两次":    {[]string{"用户名", "用户名", "邮箱"}, "重复出现"},
		"中文与英文别名各写一遍": {[]string{"用户名", "username", "邮箱"}, "出现了两次"},
		"缺少邮箱":        {[]string{"用户名"}, "缺少必需列：邮箱"},
		"空表头":         {nil, "表头为空"},
		"全空白表头":       {[]string{" ", "\t"}, "表头为空"},
		"中间出现空表头":     {[]string{"用户名", "", "邮箱"}, "第 2 列为空"},
	}
	for name, tc := range cases {
		if _, err := testSchema().MapHeaders(tc.header); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// 末尾多写的逗号（Excel 导出常见）会读出一列空表头，允许忽略；但中间的空
// 表头意味着那一列的数据无人认领，必须拒绝，不能"看不见就丢掉"。
func TestMapHeadersAllowsOnlyTrailingEmptyHeaders(t *testing.T) {
	for _, header := range [][]string{
		{"用户名", "邮箱", ""},
		{"用户名", "邮箱", "", ""},
		{"用户名", "邮箱", "  "},
	} {
		m, err := testSchema().MapHeaders(header)
		if err != nil {
			t.Fatalf("MapHeaders(%v) = %v, want nil", header, err)
		}
		if strings.Join(m.Recognized, "|") != "username|email" {
			t.Fatalf("MapHeaders(%v).Recognized = %v", header, m.Recognized)
		}
		if len(m.Unknown) != 0 || len(m.IgnoredExportOnly) != 0 {
			t.Fatalf("trailing empties must not be counted: %+v", m)
		}
	}
}

func TestMappingRowRejectsShortOrLongRecord(t *testing.T) {
	m, err := testSchema().MapHeaders([]string{"用户名", "邮箱", ""})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range [][]string{
		{"zhangsan"},                               // 少列
		{"zhangsan", "a@example.com"},              // 少末尾那一列
		{"zhangsan", "a@example.com", "", "extra"}, // 多列
	} {
		if _, err := m.Row(rec); err == nil || !strings.Contains(err.Error(), "与表头") {
			t.Fatalf("Row(%v) = %v, want column-count error", rec, err)
		}
	}
}

// 末尾空表头可以存在，但那一列不能有数据：有值就是没人认领的数据，必须拒绝。
func TestMappingRowRejectsDataInEmptyHeaderColumn(t *testing.T) {
	m, err := testSchema().MapHeaders([]string{"用户名", "邮箱", ""})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Row([]string{"zhangsan", "a@example.com", "IMPORTANT"}); err == nil ||
		!strings.Contains(err.Error(), "第 3 列没有表头，但包含数据") ||
		!strings.Contains(err.Error(), `"IMPORTANT"`) ||
		!strings.Contains(err.Error(), "英文双引号整体包裹") {
		t.Fatalf("Row with data under empty header = %v, want rejection with value and hint", err)
	}
	// 超长单元格只展示前 20 个字符，不能把整段备注塞进报错。
	long := strings.Repeat("冗", 30)
	if _, err := m.Row([]string{"zhangsan", "a@example.com", long}); err == nil ||
		!strings.Contains(err.Error(), strings.Repeat("冗", 20)+"…") ||
		strings.Contains(err.Error(), strings.Repeat("冗", 21)) {
		t.Fatalf("Row with long empty-header value = %v, want clipped value", err)
	}
	for _, blank := range []string{"", "   "} {
		if _, err := m.Row([]string{"zhangsan", "a@example.com", blank}); err != nil {
			t.Fatalf("Row with blank empty-header cell = %v, want ok", err)
		}
	}
}

func TestMappingRowAppliesNormalize(t *testing.T) {
	m, err := testSchema().MapHeaders([]string{"用户名", "邮箱"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Row([]string{" zhangsan ", " A@Example.COM "})
	if err != nil {
		t.Fatal(err)
	}
	if got["username"] != "zhangsan" || got["email"] != "a@example.com" {
		t.Fatalf("Row = %v, want trimmed + lowercased values", got)
	}
	// 表头里没有的可选字段不会出现在结果里；字段数仍须与表头一致。
	m2, err := testSchema().MapHeaders([]string{"用户名", "邮箱"})
	if err != nil {
		t.Fatal(err)
	}
	got2, err := m2.Row([]string{"zhangsan", ""})
	if err != nil {
		t.Fatal(err)
	}
	if got2["email"] != "" {
		t.Fatalf("Row = %v, want empty email", got2)
	}
}
