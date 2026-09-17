package ftp

import (
	"crypto/tls"
	"fmt"
	"net"

	ftpserver "github.com/fclairamb/ftpserverlib"

	"ftps-server/internal/vfs"
)

// Server 是运行中的 FTP 服务器实例。
type Server struct {
	inner  *ftpserver.FtpServer
	driver *Driver
	ln     net.Listener
	done   chan error
}

// Start 在给定 listener 上启动 FTP/FTPS 服务（后台运行），mux 与 main 都通过它装配。
// tlsCfg 为 FTPS（AUTH TLS）提供证书，按 SPEC 恒不可空（自动自签兜底）。
func Start(ln net.Listener, store *vfs.FS, auth Auth, tlsCfg *tls.Config) (*Server, error) {
	driver := NewDriver(store, auth)
	driver.SetListener(ln)
	driver.SetTLSConfig(tlsCfg)

	s := &Server{inner: ftpserver.NewFtpServer(driver), driver: driver, ln: ln, done: make(chan error, 1)}
	go func() {
		defer close(s.done)
		// Listener 已注入，Listen 只加载设置，Serve 进入接受循环直到 listener 关闭。
		if err := s.inner.ListenAndServe(); err != nil {
			s.done <- err
		}
	}()
	return s, nil
}

// Addr 返回监听地址。
func (s *Server) Addr() string {
	return s.ln.Addr().String()
}

// Driver 暴露主驱动（server 装配层设置 PASV 范围等晚期参数）。
func (s *Server) Driver() *Driver {
	return s.driver
}

// Wait 阻塞直到服务器退出并返回其错误。
func (s *Server) Wait() error {
	return <-s.done
}

// Stop 关闭监听器，停止接受新连接。
func (s *Server) Stop() error {
	if err := s.inner.Stop(); err != nil && s.ln != nil {
		return fmt.Errorf("停止服务失败: %w", err)
	}
	return nil
}
