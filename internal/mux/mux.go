// Package mux 实现单端口多协议：按客户端首包嗅探，把连接分发给 FTP(FTPS) 或 SFTP。
//
// 原理：SSH 客户端（OpenSSH/WinSCP/PuTTY 等）连上后立即发送 "SSH-" 横幅；
// FTP 客户端则静默等待服务器 220 横幅。因此接受连接后先等首包：
// 以 "SSH-" 开头 → 路由到 sftp 队列；超时零字节或非 SSH 前缀 → 路由到 ftp 队列，
// 已读字节原样回灌，FTP 侧语义不受影响。
package mux

import (
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// DefaultSniffTimeout 是等待客户端首包的默认窗口。
// SSH 客户端在 TCP 建立后立即发包，窗口只需覆盖网络往返；
// FTP 客户端每个新连接会多等这么久才收到横幅。
const DefaultSniffTimeout = time.Second

// sshPrefix 是 SSH 版本横幅的前缀（RFC 4253）。
var sshPrefix = []byte("SSH-")

// Mux 把共享端口上的连接分发给各协议的 queuedListener。
type Mux struct {
	ln           net.Listener
	ftpLn        *queuedListener
	sftpLn       *queuedListener
	httpLn       *queuedListener
	sniffTimeout time.Duration
	sftpEnabled  bool // false 时 SSH 连接按 FTP 处理（匿名模式）
	httpEnabled  bool // false 时识别为 HTTP 的连接直接关闭（账号模式）
}

// New 在给定监听器上建立分发器，使用默认嗅探窗口。
func New(ln net.Listener) *Mux {
	return NewWithTimeout(ln, DefaultSniffTimeout)
}

// NewWithTimeout 同 New，但指定嗅探窗口（测试与特殊网络环境用）。
func NewWithTimeout(ln net.Listener, timeout time.Duration) *Mux {
	return &Mux{
		ln:           ln,
		ftpLn:        newQueuedListener(ln.Addr()),
		sftpLn:       newQueuedListener(ln.Addr()),
		httpLn:       newQueuedListener(ln.Addr()),
		sniffTimeout: timeout,
		sftpEnabled:  true,
		httpEnabled:  true,
	}
}

// DisableSFTP 关闭 SFTP 侧：SSH 连接将按 FTP 处理（匿名模式用）。
// 必须在 Serve 之前调用。
func (m *Mux) DisableSFTP() {
	m.sftpEnabled = false
}

// DisableHTTP 关闭 HTTP 侧：识别为 HTTP 的连接直接关闭，不再进入 HTTP 队列。
// 必须在 Serve 之前调用。
func (m *Mux) DisableHTTP() {
	m.httpEnabled = false
}

// FTPLn 返回 FTP(FTPS) 侧的监听器，交给 ftp.Start 装配。
func (m *Mux) FTPLn() net.Listener {
	return m.ftpLn
}

// SFTPLn 返回 SFTP 侧的监听器，交给 sftp.Start 装配。
func (m *Mux) SFTPLn() net.Listener {
	return m.sftpLn
}

// HTTPLn 返回 HTTP（浏览器只读访问）侧的监听器。
func (m *Mux) HTTPLn() net.Listener {
	return m.httpLn
}

// Addr 返回共享监听器的地址（Port=0 时为系统分配的实际地址）。
func (m *Mux) Addr() string {
	return m.ln.Addr().String()
}

// Serve 进入接受循环，阻塞直到监听器关闭。
func (m *Mux) Serve() error {
	for {
		conn, err := m.ln.Accept()
		if err != nil {
			m.ftpLn.closeWith(err)
			m.sftpLn.closeWith(err)
			m.httpLn.closeWith(err)
			return err
		}
		go m.dispatch(conn)
	}
}

// Close 关闭真实监听器与全部队列。
func (m *Mux) Close() error {
	m.ftpLn.Close()
	m.sftpLn.Close()
	m.httpLn.Close()
	return m.ln.Close()
}

// httpPrefixes 是按 4 字节前缀识别的 HTTP 请求方法（浏览器/HTTP 客户端先发请求再等响应）。
var httpPrefixes = []string{
	"GET ", "HEAD", "POST", "PUT ", "DELE", "OPTI", "PATC", "TRAC", "CONN",
}

// dispatch 嗅探首包并路由。
func (m *Mux) dispatch(conn net.Conn) {
	head := make([]byte, len(sshPrefix))
	conn.SetReadDeadline(time.Now().Add(m.sniffTimeout))
	n, err := io.ReadFull(conn, head)
	conn.SetReadDeadline(time.Time{}) // 嗅探完毕，恢复阻塞语义

	if err == nil && string(head) == string(sshPrefix) {
		if m.sftpEnabled {
			// SSH 版本交换必须完整，嗅探读走的前缀同样要回灌。
			m.sftpLn.push(&prefixConn{Conn: conn, prefix: head[:n]})
		} else {
			// 匿名模式：SFTP 关闭，按 FTP 处理（客户端会因横幅不匹配快速失败）。
			m.ftpLn.push(&prefixConn{Conn: conn, prefix: head[:n]})
		}
		return
	}
	if err == nil && isHTTPMethod(head) {
		if m.httpEnabled {
			m.httpLn.push(&prefixConn{Conn: conn, prefix: head[:n]})
		} else {
			conn.Close()
		}
		return
	}
	// 其余一切情况——零字节超时（FTP 等横幅）、提前断开、未知前缀——
	// 都交给 FTP 侧；已读出的字节回灌，不丢内容。
	if n > 0 {
		conn = &prefixConn{Conn: conn, prefix: head[:n]}
	}
	m.ftpLn.push(conn)
}

// isHTTPMethod 判断首包前缀是否为 HTTP 请求方法。
func isHTTPMethod(head []byte) bool {
	p := string(head)
	for _, m := range httpPrefixes {
		if p == m {
			return true
		}
	}
	return false
}

// queuedListener 用 channel 把分发出的连接桥接成 net.Listener。
type queuedListener struct {
	addr     net.Addr
	conns    chan net.Conn
	once     sync.Once
	closed   chan struct{}
	closedBy error
}

func newQueuedListener(addr net.Addr) *queuedListener {
	return &queuedListener{
		addr:   addr,
		conns:  make(chan net.Conn),
		closed: make(chan struct{}),
	}
}

func (l *queuedListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		if l.closedBy != nil {
			return nil, l.closedBy
		}
		return nil, errors.New("监听器已关闭")
	}
}

// Close 关闭队列；排队未取的连接会被丢弃并关闭。
func (l *queuedListener) Close() error {
	l.once.Do(func() {
		close(l.closed)
	})
	return nil
}

// closeWith 关闭队列并让 Accept 返回底层原因。
func (l *queuedListener) closeWith(err error) {
	l.once.Do(func() {
		l.closedBy = err
		close(l.closed)
	})
}

func (l *queuedListener) Addr() net.Addr {
	return l.addr
}

// push 投递连接；队列已关闭时把连接一并关闭。
func (l *queuedListener) push(conn net.Conn) {
	select {
	case l.conns <- conn:
	case <-l.closed:
		conn.Close()
	}
}

// prefixConn 把嗅探阶段预读的字节回灌到读流头部。
type prefixConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}
