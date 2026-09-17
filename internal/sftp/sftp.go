// Package sftp 实现 SFTP 协议层：SSH 传输仅开密码认证与 sftp 子系统，
// exec/shell 等一切执行通道一律拒绝（SPEC 红线：无命令执行）。
package sftp

import (
	"fmt"
	"log"
	"net"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"ftps-server/internal/authlog"
	"ftps-server/internal/banlist"
	"ftps-server/internal/vfs"
)

// Server 是运行中的 SFTP 服务器实例。
type Server struct {
	ln   net.Listener
	cfg  *ssh.ServerConfig
	done chan error
}

// Start 在给定 listener 上启动 SFTP 服务（后台运行）。
// signer 是 SSH 主机密钥，来自 tlsconf（持久化以保证客户端指纹稳定）；
// guard 是防爆破黑名单，nil 表示不启用；
// audit 是登录失败审计日志，nil 表示不记录（匿名模式下 SFTP 整个不启动）。
func Start(ln net.Listener, store *vfs.FS, user, pass string, signer ssh.Signer, guard *banlist.List, audit *authlog.Logger) (*Server, error) {
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			credOK := user != "" && meta.User() == user && string(password) == pass
			ip := banlist.IPOf(meta.RemoteAddr().String())

			if guard != nil {
				switch {
				case credOK && !guard.Allowed(ip):
					log.Printf("SFTP 封禁期内正确凭据仍拒绝：账号 %q（来源 %s）", meta.User(), meta.RemoteAddr())
					audit.Fail("SFTP", ip, meta.User(), string(password), authlog.ReasonBanned)
					return nil, fmt.Errorf("认证失败次数过多，该 IP 已被临时封禁")
				case credOK:
					guard.Success(ip)
				default:
					guard.Fail(ip)
					if !guard.Allowed(ip) {
						log.Printf("SFTP 已触发 IP 封禁：账号 %q（来源 %s）", meta.User(), meta.RemoteAddr())
						audit.Fail("SFTP", ip, meta.User(), string(password), authlog.ReasonBadCredentials)
						return nil, fmt.Errorf("认证失败次数过多，该 IP 已被临时封禁")
					}
				}
			}

			if !credOK {
				// 标准日志只记账号不记密码；密码原文进审计日志（internal/authlog）。
				log.Printf("SFTP 认证失败：账号 %q（来源 %s）", meta.User(), meta.RemoteAddr())
				audit.Fail("SFTP", ip, meta.User(), string(password), authlog.ReasonBadCredentials)
				return nil, fmt.Errorf("账号或密码错误")
			}
			log.Printf("SFTP 登录成功：账号 %q（来源 %s）", meta.User(), meta.RemoteAddr())
			return nil, nil
		},
		// 故意不配置 PublicKeyCallback / KeyboardInteractiveCallback：仅密码认证。
	}
	cfg.AddHostKey(signer)

	s := &Server{ln: ln, cfg: cfg, done: make(chan error, 1)}
	go func() {
		defer close(s.done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				s.done <- err
				return
			}
			go s.serveConn(conn, store)
		}
	}()
	return s, nil
}

// Addr 返回监听地址。
func (s *Server) Addr() string {
	return s.ln.Addr().String()
}

// Stop 关闭监听器。
func (s *Server) Stop() error {
	return s.ln.Close()
}

// Wait 阻塞直到服务器退出并返回其错误。
func (s *Server) Wait() error {
	return <-s.done
}

// serveConn 处理单条 SSH 连接：握手、拒绝全局请求、仅接受 session 通道。
func (s *Server) serveConn(conn net.Conn, store *vfs.FS) {
	sconn, chans, reqs, err := ssh.NewServerConn(conn, s.cfg)
	if err != nil {
		conn.Close()
		return
	}
	defer sconn.Close()

	go ssh.DiscardRequests(reqs) // 全局请求（tcpip-forward 等）一律拒绝

	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			newChan.Reject(ssh.UnknownChannelType, "仅支持 sftp")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(ch, requests, store)
	}
}

// handleSession 处理 session 通道请求：sftp 子系统接管，其余全部拒绝。
func (s *Server) handleSession(ch ssh.Channel, requests <-chan *ssh.Request, store *vfs.FS) {
	defer ch.Close()

	for req := range requests {
		switch req.Type {
		case "subsystem":
			// Payload 为 4 字节长度前缀 + 子系统名。
			name := ""
			if len(req.Payload) > 4 {
				name = string(req.Payload[4:])
			}
			if name != "sftp" {
				if req.WantReply {
					req.Reply(false, nil)
				}
				continue
			}
			if req.WantReply {
				req.Reply(true, nil)
			}
			handler := &handlers{store: store}
			rs := sftp.NewRequestServer(ch, sftp.Handlers{
				FileGet:  handler,
				FilePut:  handler,
				FileCmd:  handler,
				FileList: handler,
			})
			rs.Serve() // 阻塞至会话结束
			return

		case "exec", "shell", "pty-req", "env", "x11-req", "auth-agent-req":
			// 红线：拒绝一切命令执行相关请求。
			if req.WantReply {
				req.Reply(false, nil)
			}

		default:
			if req.WantReply {
				req.Reply(false, nil)
			}
		}
	}
}
