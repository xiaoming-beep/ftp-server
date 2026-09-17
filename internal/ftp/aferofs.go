package ftp

import (
	"os"
	"time"

	"github.com/spf13/afero"

	"ftps-server/internal/vfs"
)

// aferoFS 把 vfs.FS 适配为 ftpserverlib 要求的 afero.Fs 接口。
// *os.File 天然满足 afero.File，方法逐一直通 vfs。
type aferoFS struct {
	store *vfs.FS
}

func (a aferoFS) Name() string { return "vfs://" + a.store.Root() }

func (a aferoFS) Create(name string) (afero.File, error) { return a.store.Create(name) }

func (a aferoFS) Mkdir(name string, perm os.FileMode) error { return a.store.Mkdir(name, perm) }

func (a aferoFS) MkdirAll(path string, perm os.FileMode) error { return a.store.MkdirAll(path, perm) }

func (a aferoFS) Open(name string) (afero.File, error) { return a.store.Open(name) }

func (a aferoFS) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	return a.store.OpenFile(name, flag, perm)
}

func (a aferoFS) Remove(name string) error { return a.store.Remove(name) }

func (a aferoFS) RemoveAll(path string) error { return a.store.RemoveAll(path) }

func (a aferoFS) Rename(oldname, newname string) error { return a.store.Rename(oldname, newname) }

func (a aferoFS) Stat(name string) (os.FileInfo, error) { return a.store.Stat(name) }

func (a aferoFS) Chmod(name string, mode os.FileMode) error { return a.store.Chmod(name, mode) }

func (a aferoFS) Chown(name string, uid, gid int) error { return a.store.Chown(name, uid, gid) }

func (a aferoFS) Chtimes(name string, atime, mtime time.Time) error {
	return a.store.Chtimes(name, atime, mtime)
}

// 编译期确认接口满足，缺方法在这里报错而不是在库调用栈里。
var _ afero.Fs = aferoFS{}
