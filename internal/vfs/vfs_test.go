package vfs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// newFS 在临时目录里建好沙箱，返回文件系统与根目录路径。
func newFS(t *testing.T, readOnly bool) (*FS, string) {
	t.Helper()
	dir := t.TempDir()
	fs, err := Open(dir, readOnly)
	if err != nil {
		t.Fatalf("Open(%q) = %v", dir, err)
	}
	t.Cleanup(func() { fs.Close() })
	return fs, dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
}

func TestReadWriteRoundTrip(t *testing.T) {
	fs, _ := newFS(t, false)
	f, err := fs.Create("hello.txt")
	if err != nil {
		t.Fatalf("Create() = %v", err)
	}
	if _, err := f.WriteString("你好，FTP"); err != nil {
		t.Fatalf("WriteString() = %v", err)
	}
	f.Close()

	got, err := os.ReadFile(filepath.Join(fs.root.Name(), "hello.txt"))
	if err != nil || string(got) != "你好，FTP" {
		t.Fatalf("落盘内容 = %q, %v", got, err)
	}

	r, err := fs.Open("hello.txt")
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	defer r.Close()
	buf := make([]byte, 100)
	n, _ := r.Read(buf)
	if string(buf[:n]) != "你好，FTP" {
		t.Fatalf("读回 = %q", buf[:n])
	}
}

func TestStatAndReadDir(t *testing.T) {
	fs, _ := newFS(t, false)
	writeFile(t, filepath.Join(fs.root.Name(), "a.txt"), "a")
	writeFile(t, filepath.Join(fs.root.Name(), "b.txt"), "b")

	info, err := fs.Stat("a.txt")
	if err != nil || info.Name() != "a.txt" || info.IsDir() {
		t.Fatalf("Stat() = %v, %v", info, err)
	}
	if _, err := fs.Stat("."); err != nil {
		t.Fatalf("Stat(\"\") 应能取到根目录: %v", err)
	}

	entries, err := fs.ReadDir(".")
	if err != nil || len(entries) != 2 {
		t.Fatalf("ReadDir(.) = %d 项, %v", len(entries), err)
	}
}

func TestMkdirRenameRemove(t *testing.T) {
	fs, dir := newFS(t, false)
	if err := fs.MkdirAll("子/目录", 0o755); err != nil {
		t.Fatalf("MkdirAll() = %v", err)
	}
	writeFile(t, filepath.Join(dir, "旧.txt"), "x")
	if err := fs.Rename("旧.txt", "子/目录/新.txt"); err != nil {
		t.Fatalf("Rename() = %v", err)
	}
	if _, err := fs.Stat("子/目录/新.txt"); err != nil {
		t.Fatalf("重命名后文件不存在: %v", err)
	}
	if err := fs.Remove("子/目录/新.txt"); err != nil {
		t.Fatalf("Remove() = %v", err)
	}
	if err := fs.RemoveAll("子"); err != nil {
		t.Fatalf("RemoveAll() = %v", err)
	}
	// Mkdir（单级创建，FTP 的 MKD 用）
	if err := fs.Mkdir("单级", 0o755); err != nil {
		t.Fatalf("Mkdir() = %v", err)
	}
	if _, err := fs.Stat("单级"); err != nil {
		t.Fatalf("Mkdir 后 Stat 失败: %v", err)
	}
}

func TestChmodAndChtimes(t *testing.T) {
	fs, dir := newFS(t, false)
	p := filepath.Join(dir, "f.txt")
	writeFile(t, p, "x")

	if err := fs.Chmod("f.txt", 0o600); err != nil {
		t.Fatalf("Chmod() = %v", err)
	}
	now := time.Now()
	if err := fs.Chtimes("f.txt", now, now); err != nil {
		t.Fatalf("Chtimes() = %v", err)
	}
	info, err := fs.Stat("f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		// Windows 没有完整权限位模型（只有只读属性），不校验具体值。
		t.Fatalf("权限 = %v，期望 0600", info.Mode().Perm())
	}
	if time.Since(info.ModTime()) > time.Minute {
		t.Fatalf("修改时间未更新: %v", info.ModTime())
	}
}

func TestLeadingSlashIsRootRelative(t *testing.T) {
	// FTP/SFTP 客户端的路径以 / 开头（如 /a.txt），应视为根目录相对路径。
	fs, _ := newFS(t, false)

	f, err := fs.Create("/hello.txt")
	if err != nil {
		t.Fatalf("Create(/hello.txt) = %v", err)
	}
	f.Close()

	if _, err := fs.Open("/hello.txt"); err != nil {
		t.Fatalf("Open(/hello.txt) = %v", err)
	}
	if _, err := fs.Stat("hello.txt"); err != nil {
		t.Fatalf("带与不带前导 / 应指向同一文件: %v", err)
	}
	if _, err := fs.ReadDir("/"); err != nil {
		t.Fatalf("ReadDir(/) = %v", err)
	}
}

func TestPathEscapeRejected(t *testing.T) {
	fs, dir := newFS(t, false)
	writeFile(t, filepath.Join(dir, "..", "外部.txt"), "secret")

	cases := []string{
		"../外部.txt",
		"a/../../外部.txt",
		"....//外部.txt",
	}
	for _, name := range cases {
		if _, err := fs.Open(name); err == nil {
			t.Fatalf("Open(%q) 应被沙箱拒绝", name)
		}
	}

	// 绝对路径同样不允许。
	abs := "C:/Windows/win.ini"
	if runtime.GOOS != "windows" {
		abs = "/etc/passwd"
	}
	if _, err := fs.Open(abs); err == nil {
		t.Fatalf("Open(绝对路径 %q) 应被沙箱拒绝", abs)
	}
}

func TestSymlinkEscapeRejected(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(base, "外部.txt"), "secret")

	fs, err := Open(rootDir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	// Windows 创建符号链接需要特权，失败则跳过。
	if err := os.Symlink(filepath.Join(base, "外部.txt"), filepath.Join(rootDir, "链接.txt")); err != nil {
		t.Skipf("本机无法创建符号链接: %v", err)
	}
	if _, err := fs.Open("链接.txt"); err == nil {
		t.Fatal("通过符号链接访问根目录之外应被拒绝")
	}
}

func TestReadOnlyMode(t *testing.T) {
	fs, dir := newFS(t, true)
	writeFile(t, filepath.Join(dir, "已有.txt"), "x")

	writeOps := map[string]func() error{
		"Create": func() error {
			f, err := fs.Create("新.txt")
			if err == nil {
				f.Close()
			}
			return err
		},
		"MkdirAll":  func() error { return fs.MkdirAll("新目录", 0o755) },
		"Mkdir":     func() error { return fs.Mkdir("新目录", 0o755) },
		"Chmod":     func() error { return fs.Chmod("已有.txt", 0o600) },
		"Chown":     func() error { return fs.Chown("已有.txt", 0, 0) },
		"Chtimes":   func() error { return fs.Chtimes("已有.txt", time.Now(), time.Now()) },
		"Remove":    func() error { return fs.Remove("已有.txt") },
		"RemoveAll": func() error { return fs.RemoveAll("已有.txt") },
		"Rename":    func() error { return fs.Rename("已有.txt", "改名.txt") },
		"OpenFile写标志": func() error {
			f, err := fs.OpenFile("新.txt", os.O_WRONLY|os.O_CREATE, 0o644)
			if err == nil {
				f.Close()
			}
			return err
		},
	}
	for name, op := range writeOps {
		if err := op(); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("只读模式下 %s 应返回 ErrReadOnly，得到 %v", name, err)
		}
	}

	// 读操作不受影响。
	if _, err := fs.Open("已有.txt"); err != nil {
		t.Fatalf("只读模式应允许读: %v", err)
	}
	if _, err := fs.Stat("已有.txt"); err != nil {
		t.Fatalf("只读模式应允许 Stat: %v", err)
	}
	if _, err := fs.ReadDir("."); err != nil {
		t.Fatalf("只读模式应允许 ReadDir: %v", err)
	}
}

func TestOpenNonexistentRoot(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "不存在"), false); err == nil {
		t.Fatal("根目录不存在应报错")
	}
}
