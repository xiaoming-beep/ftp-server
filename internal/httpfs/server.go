package httpfs

import (
	"context"
	"net"
	"net/http"
	"time"

	"ftps-server/internal/vfs"
)

// Server 是运行中的 HTTP 只读服务实例。
type Server struct {
	srv  *http.Server
	ln   net.Listener
	done chan error
}

// Start 在给定 listener 上启动 HTTP 只读服务（后台运行）。
func Start(ln net.Listener, store *vfs.FS, opts Options) (*Server, error) {
	s := &Server{
		srv:  &http.Server{Handler: New(store, opts), ReadHeaderTimeout: 30 * time.Second},
		ln:   ln,
		done: make(chan error, 1),
	}
	go func() {
		defer close(s.done)
		if err := s.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.done <- err
		}
	}()
	return s, nil
}

// Addr 返回监听地址。
func (s *Server) Addr() string {
	return s.ln.Addr().String()
}

// Stop 优雅关闭：等待在途请求完成（最多 3 秒）。
func (s *Server) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}
