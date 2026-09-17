// Package ftp 实现 FTP/FTPS 协议层：把 ftpserverlib 接到 vfs 沙箱上。
package ftp

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"

	ftpserver "github.com/fclairamb/ftpserverlib"

	"ftps-server/internal/authlog"
	"ftps-server/internal/banlist"
	"ftps-server/internal/vfs"
)

// Auth 是会话认证配置：账号模式或匿名模式（二选一，由 config 校验保证）。
type Auth struct {
	User      string // 账号模式用户名
	Pass      string // 账号模式密码
	Anonymous bool   // 匿名模式：任意用户名/密码放行
}

// Driver 实现 ftpserverlib 的 MainDriver。
type Driver struct {
	store *vfs.FS
	auth  Auth
	guard *banlist.List   // 防爆破黑名单，nil 表示未启用（匿名模式）
	audit *authlog.Logger // 登录失败审计日志，nil 时不记录（匿名模式）

	ln        net.Listener         // 复用的监听器（单端口嗅探场景由 mux 注入），nil 则由库自行监听
	addr      string               // 未注入 listener 时的监听地址
	tlsConfig *tls.Config          // nil 表示未启用 FTPS
	pasvRange *ftpserver.PortRange // PASV 数据端口范围，nil 表示随机
}

// NewDriver 创建 FTP 主驱动。
func NewDriver(store *vfs.FS, auth Auth) *Driver {
	return &Driver{store: store, auth: auth}
}

// SetListener 注入外部监听器，服务将直接使用它接受连接。
func (d *Driver) SetListener(ln net.Listener) {
	d.ln = ln
}

// SetTLSConfig 启用 FTPS（AUTH TLS 升级）。
func (d *Driver) SetTLSConfig(cfg *tls.Config) {
	d.tlsConfig = cfg
}

// SetPasvRange 设置 PASV 数据端口范围；min==0 表示系统随机分配。
func (d *Driver) SetPasvRange(min, max int) {
	if min > 0 && max >= min {
		d.pasvRange = &ftpserver.PortRange{Start: min, End: max}
	}
}

// SetGuard 注入防爆破黑名单。
func (d *Driver) SetGuard(guard *banlist.List) {
	d.guard = guard
}

// SetAuthLog 注入登录失败审计日志。
func (d *Driver) SetAuthLog(a *authlog.Logger) {
	d.audit = a
}

// GetSettings 返回服务器设置。
func (d *Driver) GetSettings() (*ftpserver.Settings, error) {
	s := &ftpserver.Settings{
		Listener:    d.ln,
		ListenAddr:  d.addr,
		DisableSite: true, // 红线：SITE 系列命令全部禁用
		IdleTimeout: 600,  // 空闲 10 分钟断开（秒）
	}
	// nil 的 *PortRange 赋给接口字段会得到"非 nil 接口 + nil 指针"，库调用时会崩。
	if d.pasvRange != nil {
		s.PassiveTransferPortRange = d.pasvRange
	}
	return s, nil
}

// clientLabel 生成日志用的连接标识；测试直接调 AuthUser 时 cc 可能为 nil。
func clientLabel(cc ftpserver.ClientContext) string {
	if cc == nil {
		return "#0（本地）"
	}
	return fmt.Sprintf("#%d（来源 %s）", cc.ID(), cc.RemoteAddr())
}

// ClientConnected 发送欢迎横幅并记录连接。
func (d *Driver) ClientConnected(cc ftpserver.ClientContext) (string, error) {
	log.Printf("FTP 新连接 %s", clientLabel(cc))
	return "ftps-server 就绪", nil
}

// ClientDisconnected 记录断开。
func (d *Driver) ClientDisconnected(cc ftpserver.ClientContext) {
	log.Printf("FTP 连接 %s 断开", clientLabel(cc))
}

// AuthUser 校验账号密码，返回该会话可用的文件系统驱动。
// 认证成败同时上报防爆破黑名单（guard 为 nil 时跳过）；
// 每次失败（无论是否处于封禁期）另写入审计日志（audit 为 nil 时跳过）。
func (d *Driver) AuthUser(cc ftpserver.ClientContext, user, pass string) (ftpserver.ClientDriver, error) {
	credOK := d.auth.Anonymous || (d.auth.User != "" && user == d.auth.User && pass == d.auth.Pass)

	ip := ""
	if cc != nil {
		ip = banlist.IPOf(cc.RemoteAddr().String())
	}

	if d.guard != nil && cc != nil {
		switch {
		case credOK && !d.guard.Allowed(ip):
			// 封禁期内凭据正确：IP 级封禁照常拒绝，不顺延、不清零。
			log.Printf("FTP %s 封禁期内正确凭据仍拒绝：账号 %q", clientLabel(cc), user)
			d.audit.Fail("FTP", ip, user, pass, authlog.ReasonBanned)
			return nil, errors.New("认证失败次数过多，该 IP 已被临时封禁")
		case credOK:
			d.guard.Success(ip)
		default:
			d.guard.Fail(ip)
			if !d.guard.Allowed(ip) {
				log.Printf("FTP %s 已触发 IP 封禁：账号 %q", clientLabel(cc), user)
				d.audit.Fail("FTP", ip, user, pass, authlog.ReasonBadCredentials)
				return nil, errors.New("认证失败次数过多，该 IP 已被临时封禁")
			}
		}
	}

	if !credOK {
		// 标准日志只记账号不记密码；密码原文进审计日志（internal/authlog）供防爆破取证。
		log.Printf("FTP %s 认证失败：账号 %q", clientLabel(cc), user)
		d.audit.Fail("FTP", ip, user, pass, authlog.ReasonBadCredentials)
		return nil, errors.New("账号或密码错误")
	}
	if d.auth.Anonymous {
		log.Printf("FTP %s 匿名登录", clientLabel(cc))
	} else {
		log.Printf("FTP %s 登录成功：账号 %q", clientLabel(cc), user)
	}
	return aferoFS{store: d.store}, nil
}

// GetTLSConfig 返回 AUTH TLS 升级所需的配置。
func (d *Driver) GetTLSConfig() (*tls.Config, error) {
	if d.tlsConfig == nil {
		return nil, errors.New("FTPS 未启用")
	}
	return d.tlsConfig, nil
}
