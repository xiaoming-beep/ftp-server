package sftp

import (
	"io"
	"os"

	"github.com/pkg/sftp"

	"ftps-server/internal/vfs"
)

// handlers 把 vfs.FS 适配为 pkg/sftp 请求服务器的四个处理器接口。
// 路径沙箱与只读强制全部由 vfs 保证，这里不做任何绕过 os.Root 的操作。
type handlers struct {
	store *vfs.FS
}

var (
	_ sftp.FileReader = (*handlers)(nil)
	_ sftp.FileWriter = (*handlers)(nil)
	_ sftp.FileCmder  = (*handlers)(nil)
	_ sftp.FileLister = (*handlers)(nil)
)

// Fileread 处理 Get：返回可随机读的文件句柄。
func (h *handlers) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	if r.Method != "Get" {
		return nil, sftp.ErrSSHFxOpUnsupported
	}
	return h.store.Open(r.Filepath)
}

// Filewrite 处理 Put：按客户端给出的标志打开可写句柄。
func (h *handlers) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if r.Method != "Put" {
		return nil, sftp.ErrSSHFxOpUnsupported
	}
	flags := r.Pflags()
	mode := os.O_WRONLY | os.O_CREATE
	if flags.Append {
		// WriteAt 与 O_APPEND 冲突，Append 语义由 pkg/sftp 在偏移量层面处理。
	} else {
		mode |= os.O_TRUNC
	}
	if flags.Excl {
		mode |= os.O_EXCL
	}
	return h.store.OpenFile(r.Filepath, mode, 0o666)
}

// Filecmd 处理文件操作类请求。
func (h *handlers) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Setstat":
		attrs := r.AttrFlags()
		if attrs.Permissions {
			if err := h.store.Chmod(r.Filepath, r.Attributes().FileMode().Perm()); err != nil {
				return err
			}
		}
		if attrs.Acmodtime {
			return h.store.Chtimes(r.Filepath, r.Attributes().AccessTime(), r.Attributes().ModTime())
		}
		return nil
	case "Rename":
		return h.store.Rename(r.Filepath, r.Target)
	case "Rmdir":
		return h.store.Remove(r.Filepath)
	case "Mkdir":
		return h.store.Mkdir(r.Filepath, 0o755)
	case "Remove":
		return h.store.Remove(r.Filepath)
	case "Link", "Symlink":
		// 硬链接/符号链接不在 v1 范围（沙箱工具保持最简）。
		return sftp.ErrSSHFxOpUnsupported
	default:
		return sftp.ErrSSHFxOpUnsupported
	}
}

// Filelist 处理 List 与 Stat。
func (h *handlers) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	switch r.Method {
	case "List":
		entries, err := h.store.ReadDir(r.Filepath)
		if err != nil {
			return nil, err
		}
		infos := make([]os.FileInfo, 0, len(entries))
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				continue
			}
			infos = append(infos, info)
		}
		return listerAt(infos), nil
	case "Stat":
		info, err := h.store.Stat(r.Filepath)
		if err != nil {
			return nil, err
		}
		return listerAt([]os.FileInfo{info}), nil
	case "Readlink":
		return nil, sftp.ErrSSHFxOpUnsupported
	default:
		return nil, sftp.ErrSSHFxOpUnsupported
	}
}

// listerAt 让 pkg/sftp 按 ReaderAt 的方式分批拉取目录项。
type listerAt []os.FileInfo

func (l listerAt) ListAt(ls []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(ls, l[offset:])
	return n, nil
}
