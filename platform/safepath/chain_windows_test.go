//go:build windows

package safepath

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// requireJunction 先确认这台机器允许普通进程建目录联接。有的机器（装了
// EDR 或被策略限制）会直接拒绝，且每次尝试要卡几十秒，所以只探测一次，
// 后面两个用例都能立刻跳过。
func requireJunction(t *testing.T) {
	t.Helper()
	junctionProbe.Do(func() {
		root, err := os.MkdirTemp("", "junction-probe")
		if err != nil {
			junctionProbeErr = err
			return
		}
		defer os.RemoveAll(root)
		target := filepath.Join(root, "target")
		if err := os.MkdirAll(target, 0o700); err != nil {
			junctionProbeErr = err
			return
		}
		junctionProbeErr = createJunction(filepath.Join(root, "link"), target)
	})
	if junctionProbeErr != nil {
		t.Skipf("junction creation not permitted here: %v", junctionProbeErr)
	}
}

var (
	junctionProbe    sync.Once
	junctionProbeErr error
)

// Windows 上的目录联接普通用户就能建，而且在 Lstat 里既不是目录也不是
// 符号链接，必须按 Reparse Point 拒绝。这里覆盖"中间某一级是联接"的情况。
func TestDirRejectsJunctionAsParent(t *testing.T) {
	requireJunction(t)
	root := t.TempDir()
	outside := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(data, "media")
	if err := createJunction(media, outside); err != nil {
		t.Fatalf("create junction: %v", err)
	}

	if _, err := Dir(filepath.Join(media, "branding"), "品牌目录"); err == nil {
		t.Fatal("Dir accepted a junction parent directory")
	}
	if _, err := File(filepath.Join(media, "branding", "logo.png"), "品牌图片"); err == nil {
		t.Fatal("File accepted a path below a junction parent")
	}
	if _, err := OpenFile(filepath.Join(media, "branding", "logo.png"), os.O_CREATE|os.O_RDWR, 0o600, "品牌图片"); err == nil {
		t.Fatal("OpenFile accepted a path below a junction parent")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("nothing should be created outside, got %v (err=%v)", entries, err)
	}
}

// OpenFile 拒绝"父目录是目录联接"的路径。注意这条走的是 File() 的逐级检查，
// 不是句柄级检查；句柄级由下面直接调 openFile 的用例覆盖。
func TestOpenFileRejectsJunctionParent(t *testing.T) {
	requireJunction(t)
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linkdir")
	if err := createJunction(link, outside); err != nil {
		t.Fatalf("create junction: %v", err)
	}

	if f, err := OpenFile(filepath.Join(link, "secret.txt"), os.O_RDONLY, 0, "日志文件"); err == nil {
		f.Close()
		t.Fatal("OpenFile read through a junction parent")
	}
}

// 直接调底层 openFile，绕过 File() 的预检查：这条才真正验证 CreateFile +
// GetFileInformationByHandle。硬链接不需要任何特权，所以它在所有机器上都能跑，
// 也正好覆盖句柄属性里 NumberOfLinks 这个分支。
func TestOpenFileHandleRejectsHardlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "shared.log")
	if err := os.WriteFile(target, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "app.log")
	if err := os.Link(target, link); err != nil {
		t.Skipf("hardlink not supported here: %v", err)
	}
	f, err := openFile(link, os.O_RDONLY, 0)
	if err == nil {
		f.Close()
		t.Fatal("openFile accepted a hardlinked file (handle check missing)")
	}
	if !strings.Contains(err.Error(), "硬链接") {
		t.Fatalf("want a hardlink rejection from the handle check, got %v", err)
	}
}

// 直接调 openFile 打开最终文件本身是符号链接的路径：FILE_FLAG_OPEN_REPARSE_POINT
// 会把链接本身交出来，句柄属性里带 Reparse Point，必须拒绝。
// 建符号链接需要开发者模式或相应特权，没有就跳过。
func TestOpenFileHandleRejectsSymlink(t *testing.T) {
	requireSymlink(t)
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "app.log")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	f, err := openFile(link, os.O_RDONLY, 0)
	if err == nil {
		f.Close()
		t.Fatal("openFile followed a symlink (handle check missing)")
	}
	if !strings.Contains(err.Error(), "Reparse Point") {
		t.Fatalf("want a Reparse Point rejection, got %v", err)
	}
}

// 普通文件走同一套句柄检查必须照常打开，且 O_APPEND 要真的追加：
// CreateFile 用 GENERIC_WRITE 打开时文件指针从 0 开始，会把日志开头覆盖掉。
func TestOpenFileHandleAcceptsRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	f, err := openFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("create log: %v", err)
	}
	if _, err := f.WriteString("first\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	f, err = openFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("reopen log: %v", err)
	}
	if _, err := f.WriteString("second\n"); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "first\nsecond\n" {
		t.Fatalf("append overwrote the file: %q", got)
	}
}

// requireSymlink 与 requireJunction 同理：建链接失败一次就记住，避免每个
// 用例都卡一遍。
func requireSymlink(t *testing.T) {
	t.Helper()
	symlinkProbe.Do(func() {
		root, err := os.MkdirTemp("", "symlink-probe")
		if err != nil {
			symlinkProbeErr = err
			return
		}
		defer os.RemoveAll(root)
		target := filepath.Join(root, "target.txt")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			symlinkProbeErr = err
			return
		}
		symlinkProbeErr = os.Symlink(target, filepath.Join(root, "link.txt"))
	})
	if symlinkProbeErr != nil {
		t.Skipf("symlink creation not permitted here: %v", symlinkProbeErr)
	}
}

var (
	symlinkProbe    sync.Once
	symlinkProbeErr error
)

// createJunction 用 FSCTL_SET_REPARSE_POINT 直接建目录联接，不依赖 cmd 的
// mklink：子进程在部分机器上会被安全软件拖到几十秒甚至直接失败。
func createJunction(link, target string) error {
	if err := os.MkdirAll(link, 0o700); err != nil {
		return fmt.Errorf("mkdir junction link: %w", err)
	}
	target = filepath.Clean(target)

	substitute := `\??\` + target
	sub := utf16.Encode([]rune(substitute))
	print := utf16.Encode([]rune(target))
	// PathBuffer = substitute + NUL + print + NUL
	pathBytes := (len(sub) + 1 + len(print) + 1) * 2

	const header, dataHeader = 8, 8
	buf := make([]byte, header+dataHeader+pathBytes)
	binary.LittleEndian.PutUint32(buf[0:], 0xA0000003) // IO_REPARSE_TAG_MOUNT_POINT
	binary.LittleEndian.PutUint16(buf[4:], uint16(dataHeader+pathBytes))
	binary.LittleEndian.PutUint16(buf[8:], 0)                     // SubstituteNameOffset
	binary.LittleEndian.PutUint16(buf[10:], uint16(len(sub)*2))   // SubstituteNameLength
	binary.LittleEndian.PutUint16(buf[12:], uint16(len(sub)*2+2)) // PrintNameOffset
	binary.LittleEndian.PutUint16(buf[14:], uint16(len(print)*2)) // PrintNameLength

	off := header + dataHeader
	for _, u := range sub {
		binary.LittleEndian.PutUint16(buf[off:], u)
		off += 2
	}
	off += 2
	for _, u := range print {
		binary.LittleEndian.PutUint16(buf[off:], u)
		off += 2
	}

	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return fmt.Errorf("encode junction path: %w", err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fmt.Errorf("open junction dir: %w", err)
	}
	defer windows.CloseHandle(h)

	const fsctlSetReparsePoint = 0x000900A4
	var returned uint32
	if err := windows.DeviceIoControl(h, fsctlSetReparsePoint, &buf[0], uint32(len(buf)), nil, 0, &returned, nil); err != nil {
		return fmt.Errorf("set reparse point: %w", err)
	}
	return nil
}

// 有些机器（含 EDR 拦截）不允许普通进程建联接，上面的用例会跳过。这里直接
// 构造带 Reparse Point 属性的 FileInfo，保证"按属性拒绝"这条分支始终有覆盖。
func TestRejectLinkedDirByAttributes(t *testing.T) {
	fi := fakeInfo{attrs: syscall.FILE_ATTRIBUTE_DIRECTORY | syscall.FILE_ATTRIBUTE_REPARSE_POINT}
	if err := rejectLinkedDir(fi, `C:\data\media`); err == nil {
		t.Fatal("rejectLinkedDir accepted a reparse point directory")
	}
	plain := fakeInfo{attrs: syscall.FILE_ATTRIBUTE_DIRECTORY}
	if err := rejectLinkedDir(plain, `C:\data\media`); err != nil {
		t.Fatalf("rejectLinkedDir rejected a plain directory: %v", err)
	}
}

// fakeInfo 只实现 rejectLinkedDir 用到的 IsDir 与 Sys。
type fakeInfo struct{ attrs uint32 }

func (fakeInfo) Name() string       { return "media" }
func (fakeInfo) Size() int64        { return 0 }
func (fakeInfo) Mode() os.FileMode  { return os.ModeDir }
func (fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool      { return f.attrs&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 }

func (f fakeInfo) Sys() any {
	return &syscall.Win32FileAttributeData{FileAttributes: f.attrs}
}
