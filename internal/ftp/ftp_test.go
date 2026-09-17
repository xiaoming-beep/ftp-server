package ftp_test

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ftpclient "github.com/jlaffaye/ftp"

	"ftps-server/internal/ftp"
	"ftps-server/internal/tlsconf"
	"ftps-server/internal/vfs"
)

const (
	testUser = "admin"
	testPass = "123456"
)

// startServer 在 127.0.0.1 随机端口起一个 FTP 服务器（带自签 FTPS），返回实例与根目录。
func startServer(t *testing.T, readOnly bool) (*ftp.Server, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := vfs.Open(dir, readOnly)
	if err != nil {
		t.Fatalf("vfs.Open() = %v", err)
	}
	tlsCfg, err := tlsconf.LoadCert("", "")
	if err != nil {
		t.Fatalf("tlsconf.LoadCert() = %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() = %v", err)
	}
	srv, err := ftp.Start(ln, store, ftp.Auth{User: testUser, Pass: testPass}, tlsCfg)
	if err != nil {
		t.Fatalf("ftp.Start() = %v", err)
	}
	// Cleanup 后进先出：先停服务，再关 vfs 根句柄（Windows 下不关会锁住临时目录）。
	t.Cleanup(func() { store.Close() })
	t.Cleanup(func() { srv.Stop() })
	return srv, dir
}

func login(t *testing.T, addr, user, pass string) *ftpclient.ServerConn {
	t.Helper()
	c, err := ftpclient.Dial(addr, ftpclient.DialWithTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("Dial(%s) = %v", addr, err)
	}
	t.Cleanup(func() { c.Quit() })
	if err := c.Login(user, pass); err != nil {
		t.Fatalf("Login(%s) = %v", user, err)
	}
	return c
}

func TestLoginUploadDownloadList(t *testing.T) {
	srv, _ := startServer(t, false)
	c := login(t, srv.Addr(), testUser, testPass)

	content := "你好，这是上传的文件内容\r\n第二行"
	if err := c.Stor("上传.txt", strings.NewReader(content)); err != nil {
		t.Fatalf("Stor() = %v", err)
	}

	r, err := c.Retr("上传.txt")
	if err != nil {
		t.Fatalf("Retr() = %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != content {
		t.Fatalf("下载内容不一致: %q", got)
	}

	entries, err := c.List(".")
	if err != nil {
		t.Fatalf("List() = %v", err)
	}
	found := false
	for _, e := range entries {
		if e.Name == "上传.txt" && e.Type == ftpclient.EntryTypeFile {
			found = true
		}
	}
	if !found {
		t.Fatalf("列表中未找到上传文件: %+v", entries)
	}

	if err := c.MakeDir("子目录"); err != nil {
		t.Fatalf("MakeDir() = %v", err)
	}
	if err := c.ChangeDir("子目录"); err != nil {
		t.Fatalf("ChangeDir() = %v", err)
	}
}

func TestChineseFileName(t *testing.T) {
	srv, _ := startServer(t, false)
	c := login(t, srv.Addr(), testUser, testPass)

	name := "数据 备份 2026年9月.tar.gz"
	if err := c.Stor(name, strings.NewReader("x")); err != nil {
		t.Fatalf("Stor(%q) = %v", name, err)
	}
	entries, err := c.List(".")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name == name {
			found = true
		}
	}
	if !found {
		t.Fatalf("中文文件名未出现在列表中: %+v", entries)
	}
}

func TestRenameAndDelete(t *testing.T) {
	srv, _ := startServer(t, false)
	c := login(t, srv.Addr(), testUser, testPass)

	if err := c.Stor("旧名.txt", strings.NewReader("v")); err != nil {
		t.Fatal(err)
	}
	if err := c.Rename("旧名.txt", "新名.txt"); err != nil {
		t.Fatalf("Rename() = %v", err)
	}
	if err := c.Delete("新名.txt"); err != nil {
		t.Fatalf("Delete() = %v", err)
	}
	if _, err := c.Retr("新名.txt"); err == nil {
		t.Fatal("删除后 Retr 应失败")
	}
}

func TestWrongPasswordRejected(t *testing.T) {
	srv, _ := startServer(t, false)

	c, err := ftpclient.Dial(srv.Addr(), ftpclient.DialWithTimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Quit()
	if err := c.Login(testUser, "错误的密码"); err == nil {
		t.Fatal("错误密码应被拒绝")
	}
}

func TestReadOnlyMode(t *testing.T) {
	srv, dir := startServer(t, true)
	content := "只读模式的既有文件"
	writeFile(t, filepath.Join(dir, "已有.txt"), content)

	c := login(t, srv.Addr(), testUser, testPass)

	if err := c.Stor("上传.txt", strings.NewReader("x")); err == nil {
		t.Fatal("只读模式上传应被拒绝")
	}
	if err := c.Delete("已有.txt"); err == nil {
		t.Fatal("只读模式删除应被拒绝")
	}
	if err := c.MakeDir("新目录"); err == nil {
		t.Fatal("只读模式建目录应被拒绝")
	}

	r, err := c.Retr("已有.txt")
	if err != nil {
		t.Fatalf("只读模式下载应允许: %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != content {
		t.Fatalf("下载内容不一致: %q", got)
	}
}

// TestSiteCommandRejected 用裸 TCP 客户端验证 SITE 系列被拒绝（红线：无命令执行）。
func TestSiteCommandRejected(t *testing.T) {
	srv, _ := startServer(t, false)

	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)

	if code := readReply(t, r); code != 220 {
		t.Fatalf("横幅码 = %d，期望 220", code)
	}
	sendLine(t, conn, "USER "+testUser)
	if code := readReply(t, r); code != 331 {
		t.Fatalf("USER 回复 = %d，期望 331", code)
	}
	sendLine(t, conn, "PASS "+testPass)
	if code := readReply(t, r); code != 230 {
		t.Fatalf("PASS 回复 = %d，期望 230", code)
	}
	for _, cmd := range []string{"SITE EXEC dir", "SITE CHMOD 777 x", "SITE CPFR /etc/passwd"} {
		sendLine(t, conn, cmd)
		if code := readReply(t, r); code < 500 {
			t.Fatalf("%s 回复码 = %d，期望 5xx 拒绝", cmd, code)
		}
	}
}

// TestExplicitFTPSWithPlainCoexist 验证同一端口上显式 FTPS 与明文 FTP 并存。
func TestExplicitFTPSWithPlainCoexist(t *testing.T) {
	srv, _ := startServer(t, false)

	// FTPS 客户端（AUTH TLS 显式升级，自签证书跳过校验）。
	tlsClient, err := ftpclient.Dial(srv.Addr(),
		ftpclient.DialWithTimeout(5*time.Second),
		ftpclient.DialWithExplicitTLS(&tls.Config{InsecureSkipVerify: true}))
	if err != nil {
		t.Fatalf("FTPS Dial() = %v", err)
	}
	defer tlsClient.Quit()
	if err := tlsClient.Login(testUser, testPass); err != nil {
		t.Fatalf("FTPS Login() = %v", err)
	}
	if err := tlsClient.Stor("加密.txt", strings.NewReader("tls 内容")); err != nil {
		t.Fatalf("FTPS Stor() = %v", err)
	}

	// 明文客户端同时使用同一端口。
	plainClient := login(t, srv.Addr(), testUser, testPass)
	if err := plainClient.Stor("明文.txt", strings.NewReader("plain 内容")); err != nil {
		t.Fatalf("明文 Stor() = %v", err)
	}

	// 两边都能看到两个文件。
	entries, err := plainClient.List(".")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = true
	}
	if !names["加密.txt"] || !names["明文.txt"] {
		t.Fatalf("列表缺失文件: %v", names)
	}
}

func readReply(t *testing.T, r *bufio.Reader) int {
	t.Helper()
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("读回复失败: %v", err)
	}
	code, err := strconv.Atoi(strings.TrimSpace(line[:3]))
	if err != nil {
		t.Fatalf("回复格式异常: %q", line)
	}
	return code
}

func sendLine(t *testing.T, conn net.Conn, line string) {
	t.Helper()
	if _, err := conn.Write([]byte(line + "\r\n")); err != nil {
		t.Fatalf("发送 %q 失败: %v", line, err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}
}
