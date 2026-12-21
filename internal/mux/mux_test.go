package mux_test

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"ftps-server/internal/mux"
)

// 嗅探窗口放大到 300ms，测试里够区分"SSH 立即发横幅"与"FTP 等服务器"。
func newMux(t *testing.T) (*mux.Mux, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := mux.NewWithTimeout(ln, 300*time.Millisecond)
	t.Cleanup(func() { m.Close() })
	return m, ln.Addr().String()
}

// TestSSHPrefixRoutesToSFTPQueue SSH 风格客户端立即发横幅，应进 sftp 队列。
func TestSSHPrefixRoutesToSFTPQueue(t *testing.T) {
	m, addr := newMux(t)
	go m.Serve()

	type result struct {
		data string
		err  bool
	}
	readFrom := func(name string, ln net.Listener, ch chan<- result) {
		c, err := ln.Accept()
		if err != nil {
			ch <- result{err: true}
			return
		}
		line, _, err := bufio.NewReader(c).ReadLine()
		if err != nil {
			ch <- result{err: true}
			return
		}
		ch <- result{data: string(line)}
	}

	sftpCh := make(chan result, 1)
	go readFrom("sftp", m.SFTPLn(), sftpCh)

	client, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	client.Write([]byte("SSH-2.0-测试客户端\r\n"))

	select {
	case r := <-sftpCh:
		if r.err || !strings.HasPrefix(r.data, "SSH-2.0") {
			t.Fatalf("sftp 队列收到 %q, err=%v", r.data, r.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSH 连接未被路由到 sftp 队列")
	}
	client.Close()
}

// TestSilentClientRoutesToFTPQueue FTP 客户端等横幅不发数据，超时后应进 ftp 队列。
func TestSilentClientRoutesToFTPQueue(t *testing.T) {
	m, addr := newMux(t)
	go m.Serve()

	ftpCh := make(chan error, 1)
	go func() {
		_, err := m.FTPLn().Accept()
		ftpCh <- err
	}()

	client, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	select {
	case err := <-ftpCh:
		if err != nil {
			t.Fatalf("静默客户端应路由到 ftp 队列: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FTP 连接未被路由到 ftp 队列")
	}
}

// TestSniffedBytesReplayed 已嗅探读出的字节必须回灌，不得丢失。
func TestSniffedBytesReplayed(t *testing.T) {
	m, addr := newMux(t)
	go m.Serve()

	got := make(chan string, 1)
	go func() {
		c, err := m.SFTPLn().Accept()
		if err != nil {
			got <- ""
			return
		}
		payload := "SSH-2.0-X\r\n后续数据"
		buf := make([]byte, len(payload))
		if _, err := io.ReadFull(c, buf); err != nil {
			got <- string(buf)
			return
		}
		got <- string(buf)
	}()

	client, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	payload := "SSH-2.0-X\r\n后续数据"
	client.Write([]byte(payload))

	select {
	case data := <-got:
		if data != payload {
			t.Fatalf("回灌数据不完整: %q", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到回灌数据")
	}
}

// TestHTTPMethodRoutesToHTTPQueue 浏览器发出的 HTTP 请求应路由到 http 队列并完整回灌。
func TestHTTPMethodRoutesToHTTPQueue(t *testing.T) {
	m, addr := newMux(t)
	go m.Serve()

	got := make(chan string, 1)
	go func() {
		c, err := m.HTTPLn().Accept()
		if err != nil {
			got <- ""
			return
		}
		payload := "GET / HTTP/1.1\r\nHost: x\r\n\r\n"
		buf := make([]byte, len(payload))
		io.ReadFull(c, buf)
		got <- string(buf)
	}()

	client, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"))

	select {
	case data := <-got:
		if !strings.HasPrefix(data, "GET /") {
			t.Fatalf("http 队列应收到原始请求，得到 %q", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP 连接未被路由到 http 队列")
	}
}

// TestHTTPDisabledClosesConnectionAndDoesNotQueue 关闭 HTTP 后不能把请求交给无人处理的队列。
func TestHTTPDisabledClosesConnectionAndDoesNotQueue(t *testing.T) {
	m, addr := newMux(t)
	m.DisableHTTP()
	go m.Serve()

	accepted := make(chan error, 1)
	go func() {
		c, err := m.HTTPLn().Accept()
		if err == nil {
			c.Close()
			accepted <- io.ErrUnexpectedEOF
			return
		}
		accepted <- err
	}()

	client, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(2 * time.Second))
	client.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"))
	body, readErr := io.ReadAll(client)
	if len(body) != 0 {
		t.Fatalf("HTTP 关闭后不应返回响应，收到 %q", body)
	}
	if ne, ok := readErr.(net.Error); ok && ne.Timeout() {
		t.Fatalf("HTTP 关闭后连接未被断开: %v", readErr)
	}

	select {
	case err := <-accepted:
		t.Fatalf("HTTP 关闭后仍有连接进入 HTTP 队列: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestSSHRoutedToFTPWhenSFTPDisabled 匿名模式：SFTP 关闭时 SSH 连接按 FTP 处理并回灌完整横幅。
func TestSSHRoutedToFTPWhenSFTPDisabled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := mux.NewWithTimeout(ln, 300*time.Millisecond)
	m.DisableSFTP()
	go m.Serve()
	t.Cleanup(func() { m.Close() })

	got := make(chan string, 1)
	go func() {
		c, err := m.FTPLn().Accept()
		if err != nil {
			got <- ""
			return
		}
		payload := "SSH-2.0-X\r\n"
		buf := make([]byte, len(payload))
		io.ReadFull(c, buf)
		got <- string(buf)
	}()

	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.Write([]byte("SSH-2.0-X\r\n"))

	select {
	case data := <-got:
		if !strings.HasPrefix(data, "SSH-2.0") {
			t.Fatalf("SFTP 关闭时 SSH 连接应进 ftp 队列且回灌完整，得到 %q", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSH 连接未被路由")
	}
}

// TestPartialPrefixStillFTP 只读到部分字节（如 "SS"）超时，按 FTP 处理并回灌。
func TestPartialPrefixStillFTP(t *testing.T) {
	m, addr := newMux(t)
	go m.Serve()

	ftpReady := make(chan net.Conn, 1)
	go func() {
		c, err := m.FTPLn().Accept()
		if err != nil {
			ftpReady <- nil
			return
		}
		ftpReady <- c
	}()

	client, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.Write([]byte("ST")) // 非 SSH- 前缀，像 FTP 命令的前几个字节

	var ftpConn net.Conn
	select {
	case ftpConn = <-ftpReady:
		if ftpConn == nil {
			t.Fatal("部分前缀应按 FTP 处理")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("部分前缀连接未被路由")
	}

	// 回灌字节应完整到达 FTP 侧。
	buf := make([]byte, 8)
	n, _ := ftpConn.Read(buf)
	if string(buf[:n]) != "ST" {
		t.Fatalf("FTP 侧应读到回灌的 ST，得到 %q", buf[:n])
	}
}
