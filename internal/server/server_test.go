package server_test

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ftpclient "github.com/jlaffaye/ftp"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"ftps-server/internal/config"
	"ftps-server/internal/server"
)

const (
	testUser = "admin"
	testPass = "123456"
)

// startServer 用一份完整配置起服务（端口由系统随机分配）。
func startServer(t *testing.T, mutate func(*config.Config)) *server.Instance {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{
		Path:   dir,
		Port:   0, // 随机端口
		RW:     true,
		User:   testUser,
		Passwd: testPass,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	ins, err := server.Start(cfg)
	if err != nil {
		t.Fatalf("server.Start() = %v", err)
	}
	t.Cleanup(func() { ins.Stop() })
	return ins
}

func ftpLogin(t *testing.T, addr, user, pass string) *ftpclient.ServerConn {
	t.Helper()
	c, err := ftpclient.Dial(addr, ftpclient.DialWithTimeout(5*time.Second))
	if err != nil {
		t.Fatalf("FTP Dial() = %v", err)
	}
	t.Cleanup(func() { c.Quit() })
	if err := c.Login(user, pass); err != nil {
		t.Fatalf("FTP Login() = %v", err)
	}
	return c
}

func sftpConnect(t *testing.T, addr, user, pass string) *sftp.Client {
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
		t.Fatalf("OpenChannel() = %v", err)
	}
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if err != nil || !ok {
		t.Fatalf("sftp 子系统请求失败: ok=%v err=%v", ok, err)
	}
	client, err := sftp.NewClientPipe(ch, ch)
	if err != nil {
		t.Fatalf("NewClientPipe() = %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

// TestThreeProtocolsOnePort 核心诉求：FTP、FTPS、SFTP 同时跑在同一个端口。
func TestThreeProtocolsOnePort(t *testing.T) {
	ins := startServer(t, nil)
	addr := ins.Addr()

	// 明文 FTP 上传。
	ftpPlain := ftpLogin(t, addr, testUser, testPass)
	if err := ftpPlain.Stor("明文.txt", strings.NewReader("plain")); err != nil {
		t.Fatalf("FTP Stor() = %v", err)
	}

	// 显式 FTPS 上传。
	ftps, err := ftpclient.Dial(addr,
		ftpclient.DialWithTimeout(5*time.Second),
		ftpclient.DialWithExplicitTLS(&tls.Config{InsecureSkipVerify: true}))
	if err != nil {
		t.Fatalf("FTPS Dial() = %v", err)
	}
	defer ftps.Quit()
	if err := ftps.Login(testUser, testPass); err != nil {
		t.Fatalf("FTPS Login() = %v", err)
	}
	if err := ftps.Stor("加密.txt", strings.NewReader("tls")); err != nil {
		t.Fatalf("FTPS Stor() = %v", err)
	}

	// SFTP 上传。
	sc := sftpConnect(t, addr, testUser, testPass)
	f, err := sc.Create("sftp.txt")
	if err != nil {
		t.Fatalf("SFTP Create() = %v", err)
	}
	f.Write([]byte("sftp"))
	f.Close()

	// 三方互相可见三个文件。
	entries, err := ftpPlain.List(".")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name] = true
	}
	for _, want := range []string{"明文.txt", "加密.txt", "sftp.txt"} {
		if !names[want] {
			t.Fatalf("列表缺少 %s: %v", want, names)
		}
	}
}

// TestDedicatedSFTPPort 独立 SFTP 端口与嗅探端口并存。
func TestDedicatedSFTPPort(t *testing.T) {
	free := freePort(t)
	ins := startServer(t, func(c *config.Config) { c.SFTPPort = free })
	if ins.SFTPAddr() == "" {
		t.Fatal("独立 SFTP 端口应已启用")
	}

	sc := sftpConnect(t, ins.SFTPAddr(), testUser, testPass)
	f, err := sc.Create("独立端口.txt")
	if err != nil {
		t.Fatalf("Create() = %v", err)
	}
	f.Close()

	// 共享端口上 FTP 也能看到。
	c := ftpLogin(t, ins.Addr(), testUser, testPass)
	if _, err := c.List("."); err != nil {
		t.Fatalf("List() = %v", err)
	}
}

// TestAnonymousReadOnly 匿名只读：任意凭据可登录，写被拒，SFTP 完全不启用。
func TestAnonymousReadOnly(t *testing.T) {
	dir := t.TempDir()
	seed := filepath.Join(dir, "已有.txt")
	if err := os.WriteFile(seed, []byte("只读内容"), 0o644); err != nil {
		t.Fatal(err)
	}

	ins := startServer(t, func(c *config.Config) {
		c.Path = dir
		c.User, c.Passwd = "", ""
		c.Anonymous = true
		c.RO = true
	})

	// 任意用户名/密码组合都可登录。
	c := ftpLogin(t, ins.Addr(), "随便谁", "随便什么密码")

	if err := c.Stor("上传.txt", strings.NewReader("x")); err == nil {
		t.Fatal("匿名只读模式上传应被拒绝")
	}

	r, err := c.Retr("已有.txt")
	if err != nil {
		t.Fatalf("匿名只读下载应允许: %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "只读内容" {
		t.Fatalf("下载内容不一致: %q", got)
	}

	if ins.SFTPAddr() != "" {
		t.Fatal("匿名模式不应启用独立 SFTP 端口")
	}

	// 共享端口上的 SSH 连接应被当成 FTP 处理（拿到 220 横幅而非 SSH 横幅）。
	// 注意不能用 ssh.Dial：其版本交换读取无 deadline，会一直等下一行。
	conn, err := net.DialTimeout("tcp", ins.Addr(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("读共享端口横幅失败: %v", err)
	}
	if !strings.HasPrefix(line, "220") {
		t.Fatalf("匿名模式共享端口应回 FTP 横幅，得到 %q", line)
	}
}

// TestAnonymousReadWrite 匿名读写。
func TestAnonymousReadWrite(t *testing.T) {
	ins := startServer(t, func(c *config.Config) {
		c.User, c.Passwd = "", ""
		c.Anonymous = true
	})
	c := ftpLogin(t, ins.Addr(), "anonymous", "a@b.c")
	if err := c.Stor("匿名上传.txt", strings.NewReader("x")); err != nil {
		t.Fatalf("匿名读写模式上传应允许: %v", err)
	}
	if ins.SFTPAddr() != "" {
		t.Fatal("匿名模式不应启用独立 SFTP 端口")
	}
}

// TestHTTPBrowserAccessOnSharedPort 浏览器 HTTP 只读访问与 FTP 共存于同一端口。
func TestHTTPBrowserAccessOnSharedPort(t *testing.T) {
	ins := startServer(t, nil)
	addr := ins.Addr()

	// 未认证 → 401。
	resp, err := http.Get("http://" + addr + "/")
	if err != nil {
		t.Fatalf("HTTP Get = %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("HTTP 未认证状态码 = %d，期望 401", resp.StatusCode)
	}

	// Basic 认证 → 200 目录列表。
	req, _ := http.NewRequest("GET", "http://"+addr+"/", nil)
	req.SetBasicAuth(testUser, testPass)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP 认证请求 = %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("HTTP 认证后状态码 = %d", resp2.StatusCode)
	}
	body, _ := io.ReadAll(resp2.Body)
	if !strings.Contains(string(body), "ftps-server") {
		t.Fatalf("目录列表页面异常:\n%s", body)
	}

	// FTP 仍在同一端口正常工作。
	c := ftpLogin(t, addr, testUser, testPass)
	if err := c.Stor("共存.txt", strings.NewReader("x")); err != nil {
		t.Fatalf("FTP Stor() = %v", err)
	}
}

// TestNoCredentialsAutoAnonymous 不传任何凭据：自动匿名（FTP 开、HTTP 匿名可访问、SFTP 关）。
func TestNoCredentialsAutoAnonymous(t *testing.T) {
	ins := startServer(t, func(c *config.Config) {
		c.User, c.Passwd = "", ""
		c.RW, c.RO = false, true
	})

	// FTP：任意凭据可登录。
	c := ftpLogin(t, ins.Addr(), "谁都可以", "什么密码都行")
	if err := c.Stor("上传.txt", strings.NewReader("x")); err == nil {
		t.Fatal("只读模式下匿名上传应被拒绝")
	}

	// HTTP：无认证可访问。
	resp, err := http.Get("http://" + ins.Addr() + "/")
	if err != nil {
		t.Fatalf("HTTP Get = %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("匿名 HTTP 状态码 = %d", resp.StatusCode)
	}

	// SFTP：确认关闭（不占用独立端口）。
	if ins.SFTPAddr() != "" {
		t.Fatal("匿名模式不应启用独立 SFTP 端口")
	}
}

// TestBruteForceBan 连续 5 次认证失败后：三协议认证全拒，封禁期内正确凭据也被拒。
func TestBruteForceBan(t *testing.T) {
	ins := startServer(t, nil)
	addr := ins.Addr()

	// 裸 TCP 连续 5 次错误密码（每次失败都经过 ftp 认证回调）。
	for i := 0; i < 5; i++ {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(conn)
		ftpReply(t, r) // 220
		ftpSend(t, conn, "USER admin")
		ftpReply(t, r) // 331
		ftpSend(t, conn, "PASS 错误密码")
		if code := ftpReply(t, r); code < 500 {
			t.Fatalf("第 %d 次错误密码应被拒，得到 %d", i+1, code)
		}
		conn.Close()
	}

	// FTP：正确密码也应被拒（IP 级封禁）。
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	ftpReply(t, r)
	ftpSend(t, conn, "USER admin")
	ftpReply(t, r)
	ftpSend(t, conn, "PASS "+testPass)
	if code := ftpReply(t, r); code != 530 {
		t.Fatalf("封禁期内正确密码应返回 530，得到 %d", code)
	}
	conn.Close()

	// SFTP：正确密码也被拒。
	sftpCfg := &ssh.ClientConfig{
		User:            testUser,
		Auth:            []ssh.AuthMethod{ssh.Password(testPass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	if _, err := ssh.Dial("tcp", addr, sftpCfg); err == nil {
		t.Fatal("封禁期内 SFTP 正确密码应被拒")
	}

	// HTTP：正确 Basic 认证也返回 401。
	req, _ := http.NewRequest("GET", "http://"+addr+"/", nil)
	req.SetBasicAuth(testUser, testPass)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("封禁期内 HTTP 正确保存凭据状态码 = %d，期望 401", resp.StatusCode)
	}
}

// TestBanCounterResetOnSuccess 认证成功清零计数：4 错 1 对交替不会触发封禁。
func TestBanCounterResetOnSuccess(t *testing.T) {
	ins := startServer(t, nil)

	for round := 0; round < 2; round++ {
		for i := 0; i < 4; i++ {
			conn, err := net.Dial("tcp", ins.Addr())
			if err != nil {
				t.Fatal(err)
			}
			r := bufio.NewReader(conn)
			ftpReply(t, r)
			ftpSend(t, conn, "USER admin")
			ftpReply(t, r)
			ftpSend(t, conn, "PASS 错误")
			ftpReply(t, r)
			conn.Close()
		}
		// 正确登录应成功（证明计数被清零，未达 5 次封禁）。
		c := ftpLogin(t, ins.Addr(), testUser, testPass)
		if _, err := c.List("."); err != nil {
			t.Fatalf("第 %d 轮：成功登录后应正常工作: %v", round+1, err)
		}
	}
}

// ftpReply 读取一行 FTP 应答并返回三位状态码。
func ftpReply(t *testing.T, r *bufio.Reader) int {
	t.Helper()
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("读 FTP 回复失败: %v", err)
	}
	code, err := strconv.Atoi(strings.TrimSpace(line[:3]))
	if err != nil {
		t.Fatalf("回复格式异常: %q", line)
	}
	return code
}

// ftpSend 发送一行 FTP 命令。
func ftpSend(t *testing.T, conn net.Conn, line string) {
	t.Helper()
	if _, err := conn.Write([]byte(line + "\r\n")); err != nil {
		t.Fatalf("发送 %q 失败: %v", line, err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
