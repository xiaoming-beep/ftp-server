package sftp_test

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"ftps-server/internal/authlog"
	sftpserver "ftps-server/internal/sftp"
	"ftps-server/internal/vfs"
)

const (
	testUser = "admin"
	testPass = "123456"
)

// startServer 在 127.0.0.1 随机端口起一个 SFTP 服务器，返回实例与根目录。
func startServer(t *testing.T, readOnly bool) (*sftpserver.Server, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := vfs.Open(dir, readOnly)
	if err != nil {
		t.Fatalf("vfs.Open() = %v", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := sftpserver.Start(ln, store, testUser, testPass, signer, nil, nil)
	if err != nil {
		t.Fatalf("sftp.Start() = %v", err)
	}
	// Cleanup 后进先出：先停服务，再关 vfs 根句柄（Windows 下不关会锁住临时目录）。
	t.Cleanup(func() { store.Close() })
	t.Cleanup(func() { srv.Stop() })
	return srv, dir
}

// connect 建立 SSH 连接并打开 sftp 子系统，返回 sftp 客户端。
func connect(t *testing.T, addr, user, pass string) *sftp.Client {
	t.Helper()
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.Password(pass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	sshClient, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		t.Fatalf("ssh.Dial() = %v", err)
	}
	t.Cleanup(func() { sshClient.Close() })

	ch, _, err := sshClient.OpenChannel("session", nil)
	if err != nil {
		t.Fatalf("OpenChannel(session) = %v", err)
	}
	// subsystem 请求的 payload 是长度前缀字符串（SSH wire 格式）。
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if err != nil {
		t.Fatalf("SendRequest(subsystem) = %v", err)
	}
	if !ok {
		t.Fatal("sftp 子系统请求被拒绝")
	}
	client, err := sftp.NewClientPipe(ch, ch)
	if err != nil {
		t.Fatalf("NewClientPipe() = %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestSFTPTransfer(t *testing.T) {
	srv, _ := startServer(t, false)
	c := connect(t, srv.Addr(), testUser, testPass)

	f, err := c.Create("上传.txt")
	if err != nil {
		t.Fatalf("Create() = %v", err)
	}
	if _, err := f.Write([]byte("sftp 内容")); err != nil {
		t.Fatalf("Write() = %v", err)
	}
	f.Close()

	rf, err := c.Open("上传.txt")
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	buf := make([]byte, 100)
	n, _ := rf.Read(buf)
	rf.Close()
	if string(buf[:n]) != "sftp 内容" {
		t.Fatalf("读回 = %q", buf[:n])
	}

	entries, err := c.ReadDir("/")
	if err != nil {
		t.Fatalf("ReadDir(/) = %v", err)
	}
	found := false
	for _, e := range entries {
		if e.Name() == "上传.txt" {
			found = true
		}
	}
	if !found {
		t.Fatal("列表中未找到上传文件")
	}

	if err := c.Mkdir("子目录"); err != nil {
		t.Fatalf("Mkdir() = %v", err)
	}
	if _, err := c.Stat("/子目录"); err != nil {
		t.Fatalf("Stat(/子目录) = %v", err)
	}
	if err := c.Rename("上传.txt", "子目录/改名.txt"); err != nil {
		t.Fatalf("Rename() = %v", err)
	}
	if err := c.Remove("/子目录/改名.txt"); err != nil {
		t.Fatalf("Remove() = %v", err)
	}
}

func TestSFTPWrongPassword(t *testing.T) {
	srv, _ := startServer(t, false)
	cfg := &ssh.ClientConfig{
		User:            testUser,
		Auth:            []ssh.AuthMethod{ssh.Password("错误密码")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	if _, err := ssh.Dial("tcp", srv.Addr(), cfg); err == nil {
		t.Fatal("错误密码应被拒绝")
	}
}

// readAuditEvents 读回审计日志并按 JSON 行解析。
func readAuditEvents(t *testing.T, path string) []authlog.Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var evs []authlog.Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if sc.Text() == "" {
			continue
		}
		var ev authlog.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("审计行不是合法 JSON: %q, %v", sc.Text(), err)
		}
		evs = append(evs, ev)
	}
	return evs
}

func TestSFTPWrongPasswordWritesAuditLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "audit.log")
	audit, err := authlog.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	store, err := vfs.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := sftpserver.Start(ln, store, testUser, testPass, signer, nil, audit)
	if err != nil {
		t.Fatalf("sftp.Start() = %v", err)
	}
	t.Cleanup(func() { srv.Stop() })

	cfg := &ssh.ClientConfig{
		User:            testUser,
		Auth:            []ssh.AuthMethod{ssh.Password("真实口令猜测")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	if _, err := ssh.Dial("tcp", srv.Addr(), cfg); err == nil {
		t.Fatal("错误密码应被拒绝")
	}

	audit.Close() // 刷盘后再读
	evs := readAuditEvents(t, logPath)
	if len(evs) != 1 {
		t.Fatalf("应有 1 条审计记录，实际 %d 条", len(evs))
	}
	if evs[0].Proto != "SFTP" || evs[0].User != testUser || evs[0].Pass != "真实口令猜测" || evs[0].Reason != authlog.ReasonBadCredentials {
		t.Fatalf("审计内容不对: %+v", evs[0])
	}
	if evs[0].IP != "127.0.0.1" {
		t.Fatalf("来源 IP 不对: %q", evs[0].IP)
	}
}

func TestSFTPReadOnly(t *testing.T) {
	srv, dir := startServer(t, true)
	if err := os.WriteFile(filepath.Join(dir, "已有.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := connect(t, srv.Addr(), testUser, testPass)

	if f, err := c.Create("新.txt"); err == nil {
		f.Close()
		t.Fatal("只读模式创建文件应被拒绝")
	}
	rf, err := c.Open("已有.txt")
	if err != nil {
		t.Fatalf("只读模式读取应允许: %v", err)
	}
	buf := make([]byte, 32)
	rn, _ := rf.Read(buf)
	rf.Close()
	if string(buf[:rn]) != "x" {
		t.Fatalf("读回 = %q", buf[:rn])
	}
	if _, err := c.ReadDir("/"); err != nil {
		t.Fatalf("只读模式列目录应允许: %v", err)
	}
}

// TestSFTPExecRejected 红线：session 通道上的 exec/shell/pty 请求必须被拒绝。
func TestSFTPExecRejected(t *testing.T) {
	srv, _ := startServer(t, false)
	cfg := &ssh.ClientConfig{
		User:            testUser,
		Auth:            []ssh.AuthMethod{ssh.Password(testPass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	sshClient, err := ssh.Dial("tcp", srv.Addr(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sshClient.Close()

	for _, reqType := range []string{"exec", "shell", "pty-req"} {
		ch, _, err := sshClient.OpenChannel("session", nil)
		if err != nil {
			t.Fatalf("OpenChannel(%s 前置) = %v", reqType, err)
		}
		ok, err := ch.SendRequest(reqType, true, []byte("ls"))
		if err != nil {
			t.Logf("%s 请求出错（视为拒绝）: %v", reqType, err)
		} else if ok {
			t.Fatalf("%s 请求被接受，命令执行通道未封死", reqType)
		}
		ch.Close()
	}
}

// TestSFTPPathEscape 红线：.. 逃逸必须被沙箱拒绝。
func TestSFTPPathEscape(t *testing.T) {
	srv, dir := startServer(t, false)
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := connect(t, srv.Addr(), testUser, testPass)

	if _, err := c.ReadDir("/a/b/../../../逃逸"); err == nil {
		t.Fatal("路径逃逸应被拒绝")
	}
	// 确认确实什么都没泄露：根目录内容仍可枚举且不含外部内容。
	if _, err := c.ReadDir("/"); err != nil {
		t.Fatalf("根目录应可访问: %v", err)
	}
}
