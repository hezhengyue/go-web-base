//go:build linux

package database

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	nfsSuperMagic   = 0x6969
	cifsSuperMagic  = 0xFF534D42
	smb2SuperMagic  = 0xFE534D42
	smbSuperMagic   = 0x517B
	afsSuperMagic   = 0x5346414F
	cephSuperMagic  = 0x00C36400
	codaSuperMagic  = 0x73757245
	ncpSuperMagic   = 0x564C
	fuseSuperMagic  = 0x65735546
	ninePSuperMagic = 0x01021997
)

var networkFilesystems = map[int64]string{
	nfsSuperMagic:   "NFS",
	cifsSuperMagic:  "CIFS/SMB",
	smb2SuperMagic:  "SMB2/SMB3",
	smbSuperMagic:   "SMB",
	afsSuperMagic:   "AFS",
	cephSuperMagic:  "Ceph",
	codaSuperMagic:  "Coda",
	ncpSuperMagic:   "NCP",
	fuseSuperMagic:  "FUSE（含 SSHFS/rclone）",
	ninePSuperMagic: "9P",
}

// CheckLocalFilesystem rejects SQLite data directories on filesystems that
// cannot provide reliable POSIX locks and WAL semantics. It is intentionally
// conservative: local FUSE filesystems are rejected too, because the kernel
// does not expose enough detail here to distinguish them from SSHFS reliably.
func CheckLocalFilesystem(path string) error {
	existing, err := existingDirectory(path)
	if err != nil {
		return err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(existing, &st); err != nil {
		return fmt.Errorf("statfs %s: %w", existing, err)
	}
	if name, ok := networkFilesystems[st.Type]; ok {
		return fmt.Errorf("数据目录 %s 位于 %s 文件系统；SQLite WAL 只能在本地磁盘运行，请把整个应用目录放到本地磁盘", existing, name)
	}
	return nil
}

// CheckDataMounts rejects data/ itself and every nested mount point. Keeping
// data/ on the application directory's filesystem avoids a bind mount such as
// `mount --bind /home /opt/goweb/data`, where chmod/chown would modify /home.
// For a separate data disk, put the whole application directory on that disk.
// It only reads mount metadata and must run before creating or chmod'ing data/.
func CheckDataMounts(dataRoot string) error {
	if _, err := os.Lstat(dataRoot); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat 数据目录 %s: %w", dataRoot, err)
	}
	// mountinfo records canonical paths. Resolve parent symlinks so a path such
	// as /opt/link/goweb/data cannot hide a nested mount from this check.
	resolved, err := filepath.EvalSymlinks(dataRoot)
	if err != nil {
		return fmt.Errorf("解析数据目录 %s: %w", dataRoot, err)
	}
	mounts, err := readMountPoints()
	if err != nil {
		return err
	}
	return checkMountPointsUnder(resolved, mounts)
}

func readMountPoints() ([]string, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, fmt.Errorf("读取 /proc/self/mountinfo: %w", err)
	}
	return parseMountPoints(data), nil
}

func parseMountPoints(data []byte) []string {
	var points []string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		points = append(points, unescapeMountPath(fields[4]))
	}
	return points
}

func unescapeMountPath(path string) string {
	return strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	).Replace(path)
}

func checkMountPointsUnder(root string, mounts []string) error {
	cleanRoot := filepath.Clean(root)
	prefix := cleanRoot + string(filepath.Separator)
	for _, mount := range mounts {
		cleanMount := filepath.Clean(mount)
		if cleanMount == cleanRoot {
			return fmt.Errorf("数据目录 %s 本身是挂载点；请把整个应用目录放到独立数据盘，不要把 data/ 单独 bind mount 或挂载", cleanRoot)
		}
		if strings.HasPrefix(cleanMount, prefix) {
			return fmt.Errorf("数据目录 %s 下存在挂载点 %s；拒绝递归修改外部挂载卷", cleanRoot, cleanMount)
		}
	}
	return nil
}
