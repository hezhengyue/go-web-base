//go:build windows

package safepath

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// hasReparsePoint 判断文件属性里是否带 Reparse Point：符号链接、目录联接
// （junction）、OneDrive 与去重卷的占位文件都属于这一类，都能把读写和权限
// 变更重定向到外部路径。junction 普通用户就能创建，所以不能只靠
// ModeSymlink 判断。
func hasReparsePoint(fi os.FileInfo, path, what string) (bool, error) {
	st, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return false, fmt.Errorf("无法读取 %s %s 的文件属性", what, path)
	}
	return st.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func rejectLinkedFile(fi os.FileInfo, path, what string) error {
	reparse, err := hasReparsePoint(fi, path, what)
	if err != nil {
		return err
	}
	if reparse {
		return fmt.Errorf("%s %s 是 Reparse Point：拒绝启动，避免读写和权限变更被重定向到外部路径", what, path)
	}
	n, err := Links(path)
	if err != nil {
		return fmt.Errorf("读取 %s %s 的链接数: %w", what, path, err)
	}
	if n > 1 {
		return fmt.Errorf("%s %s 存在多个硬链接（%d）：拒绝启动，改权限会同时影响同一 inode 的其他路径", what, path, n)
	}
	return nil
}

func rejectLinkedDir(fi os.FileInfo, path string) error {
	reparse, err := hasReparsePoint(fi, path, "目录")
	if err != nil {
		return err
	}
	if reparse {
		return fmt.Errorf("目录 %s 是 Reparse Point：拒绝启动，避免数据写入和权限变更被重定向到外部路径", path)
	}
	return nil
}

// openFile 用 CreateFile 打开并用 FILE_FLAG_OPEN_REPARSE_POINT 关掉跟随：
// 拿到的是链接本身，读取句柄属性后发现 Reparse Point 就关掉并拒绝。
// 这样"检查与打开之间被换成链接"的窗口也不再有——检查的对象就是实际打开
// 的那个文件。
func openFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}

	var access uint32
	switch flag & (os.O_WRONLY | os.O_RDWR) {
	case os.O_WRONLY:
		access = windows.GENERIC_WRITE
	case os.O_RDWR:
		access = windows.GENERIC_READ | windows.GENERIC_WRITE
	default:
		access = windows.GENERIC_READ
	}
	if flag&os.O_APPEND != 0 {
		// 追加必须走 FILE_APPEND_DATA：用 GENERIC_WRITE 打开时文件指针从 0
		// 开始，写日志会把当天文件开头覆盖掉。
		access &^= windows.GENERIC_WRITE
		access |= windows.FILE_APPEND_DATA
	}

	var disposition uint32
	switch {
	case flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0:
		disposition = windows.CREATE_NEW
	case flag&os.O_CREATE != 0 && flag&os.O_TRUNC != 0:
		disposition = windows.CREATE_ALWAYS
	case flag&os.O_CREATE != 0:
		disposition = windows.OPEN_ALWAYS
	case flag&os.O_TRUNC != 0:
		disposition = windows.TRUNCATE_EXISTING
	default:
		disposition = windows.OPEN_EXISTING
	}

	h, err := windows.CreateFile(p, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, disposition,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%s 是 Reparse Point：拒绝打开，避免读写被重定向到外部路径", path)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%s 是目录", path)
	}
	if info.NumberOfLinks > 1 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%s 存在多个硬链接（%d）：拒绝打开", path, info.NumberOfLinks)
	}
	return os.NewFile(uintptr(h), path), nil
}

// Links 返回文件的硬链接数。Windows 上 os.Link 不需要特权，普通用户就能
// 建硬链接，所以前台启动也必须查；服务安装预检查直接复用这个实现，
// 避免两套逻辑各自演化。
//
// 用 FILE_FLAG_OPEN_REPARSE_POINT 打开：即使 path 是链接，读到的也是链接
// 自身的链接数，不会跳到目标上。
func Links(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0, err
	}
	return uint64(info.NumberOfLinks), nil
}
