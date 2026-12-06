package csvx

import "bytes"

// WorkbookKind 按文件头判断上传物是不是 Excel 工作簿，返回 "xlsx" / "xls"
// 或空串（不像工作簿）。xlsx / xlsm 是 zip 容器，以 PK\x03\x04 开头；
// xls（BIFF8 复合文档）以 D0 CF 11 E0 A1 B1 1A E1 开头。
//
// 它不做任何解析，只用于把"上传错了文件"变成一句能看懂的话。CSV 导入入口
// 应在解析前调用，避免把二进制工作簿当文本 CSV 读出乱码。
func WorkbookKind(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0x50, 0x4B, 0x03, 0x04}):
		return "xlsx"
	case bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}):
		return "xls"
	}
	return ""
}
