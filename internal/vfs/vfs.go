// Package vfs 提供限定在根目录内的文件系统访问与只读强制。
// FTP 与 SFTP 两个协议层对文件的任何访问都必须经过本包，禁止直接使用 os 包。
package vfs

import (
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"strings"
	"time"
)

// ErrReadOnly 是只读模式下所有写操作返回的错误。
var ErrReadOnly = errors.New("服务器为只读模式")

// writeFlags 是会改动文件系统的打开标志，只读模式下一律拒绝。
const writeFlags = os.O_WRONLY | os.O_RDWR | os.O_CREATE | os.O_TRUNC | os.O_APPEND

// rel 把协议层路径（以 / 开头表示根）转换为 os.Root 接受的根相对路径。
func rel(name string) string {
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		return "."
	}
	return name
}

// FS 是根目录沙箱内的文件系统。
type FS struct {
	root     *os.Root
	readOnly bool
}

// Open 打开根目录对应的沙箱文件系统，readOnly 为 true 时拒绝一切写操作。
func Open(dir string, readOnly bool) (*FS, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("打开根目录 %s 失败: %w", dir, err)
	}
	return &FS{root: root, readOnly: readOnly}, nil
}

// Close 释放根目录句柄。
func (fs *FS) Close() error {
	return fs.root.Close()
}

// Root 返回根目录的真实路径，仅用于日志展示。
func (fs *FS) Root() string {
	return fs.root.Name()
}

// ReadOnly 报告当前是否为只读模式。
func (fs *FS) ReadOnly() bool {
	return fs.readOnly
}

// OpenFile 以指定标志打开文件，写标志在只读模式下被拒绝。
func (fs *FS) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	if fs.readOnly && flag&writeFlags != 0 {
		return nil, ErrReadOnly
	}
	return fs.root.OpenFile(rel(name), flag, perm)
}

// Open 以只读方式打开文件。
func (fs *FS) Open(name string) (*os.File, error) {
	return fs.root.Open(rel(name))
}

// Create 创建或截断文件。
func (fs *FS) Create(name string) (*os.File, error) {
	return fs.OpenFile(rel(name), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

// Stat 返回文件信息。
func (fs *FS) Stat(name string) (os.FileInfo, error) {
	return fs.root.Stat(rel(name))
}

// ReadDir 列出目录内容。os.Root 未直接提供该方法，走 fs.FS 接口。
func (fs *FS) ReadDir(name string) ([]iofs.DirEntry, error) {
	return iofs.ReadDir(fs.root.FS(), rel(name))
}

// Mkdir 创建单级目录（FTP 的 MKD 命令用）。
func (fs *FS) Mkdir(name string, perm os.FileMode) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.Mkdir(rel(name), perm)
}

// MkdirAll 递归创建目录。
func (fs *FS) MkdirAll(name string, perm os.FileMode) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.MkdirAll(rel(name), perm)
}

// Remove 删除文件或空目录。
func (fs *FS) Remove(name string) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.Remove(rel(name))
}

// RemoveAll 递归删除目录及其内容。
func (fs *FS) RemoveAll(name string) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.RemoveAll(rel(name))
}

// Rename 重命名（移动）文件或目录。
func (fs *FS) Rename(oldName, newName string) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.Rename(rel(oldName), rel(newName))
}

// Chmod 修改文件权限（只读模式拒绝）。
func (fs *FS) Chmod(name string, mode os.FileMode) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.Chmod(rel(name), mode)
}

// Chown 修改文件属主（Unix 语义，Windows 上由系统层报不支持；只读模式拒绝）。
func (fs *FS) Chown(name string, uid, gid int) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.Chown(rel(name), uid, gid)
}

// Chtimes 修改访问/修改时间（只读模式拒绝，FTP 的 MFMT 命令用）。
func (fs *FS) Chtimes(name string, atime, mtime time.Time) error {
	if fs.readOnly {
		return ErrReadOnly
	}
	return fs.root.Chtimes(rel(name), atime, mtime)
}
