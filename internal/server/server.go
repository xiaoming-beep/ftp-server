// Package server 装配全部服务：vfs 沙箱、FTP/FTPS、SFTP 与单端口协议分发。
package server

import (
	"crypto/tls"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"

	"ftps-server/internal/authlog"
	"ftps-server/internal/banlist"
	"ftps-server/internal/config"
	"ftps-server/internal/ftp"
	"ftps-server/internal/httpfs"
	"ftps-server/internal/mux"
	"ftps-server/internal/sftp"
	"ftps-server/internal/tlsconf"
	"ftps-server/internal/vfs"
)

// Instance 是一组运行中的服务实例。
type Instance struct {
	ln            net.Listener
	mux           *mux.Mux
	ftp           *ftp.Server
	sftpShared    *sftp.Server // 共享端口上的 SFTP（经嗅探分发）
	sftpDedicated *sftp.Server // -sftp-port 独立端口上的 SFTP
	http          *httpfs.Server
	store         *vfs.FS
	audit         *authlog.Logger // 登录失败审计日志，匿名模式为 nil

	stopped atomic.Bool // Stop 已调用；Wait 据此区分正常关闭与异常退出
}

// Start 按配置装配并启动所有服务。
func Start(cfg config.Config) (*Instance, error) {
	store, err := vfs.Open(cfg.Path, cfg.RO)
	if err != nil {
		return nil, err
	}

	tlsCfg, err := tlsconf.LoadCert(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		store.Close()
		return nil, err
	}

	auth := ftp.Auth{User: cfg.User, Pass: cfg.Passwd, Anonymous: cfg.Anonymous}

	// 防御式归一化：调用方未经 config.Validate 时（如测试直构），兜底进入匿名语义。
	if !cfg.Anonymous && cfg.User == "" {
		cfg.Anonymous = true
		auth.Anonymous = true
	}

	// 匿名模式：不启用 SFTP、不生成主机密钥（SPEC 红线）。
	if cfg.Anonymous {
		return startAnonymous(cfg, store, auth, tlsCfg)
	}
	return startAccount(cfg, store, auth, tlsCfg)
}

// startAnonymous 装配匿名模式：FTP(FTPS) + 浏览器 HTTP，SFTP 完全不出现。
// 连接分发仍走 mux（HTTP 与 FTP 靠首包区分），SSH 连接会被按 FTP 处理。
func startAnonymous(cfg config.Config, store *vfs.FS, auth ftp.Auth, tlsCfg *tls.Config) (*Instance, error) {
	if cfg.SFTPPort != 0 {
		fmt.Printf("ftps-server: 警告——匿名模式不支持 SFTP，-sftp-port=%d 已被忽略\n", cfg.SFTPPort)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("监听端口 %d 失败: %w", cfg.Port, err)
	}

	m := mux.New(ln)
	m.DisableSFTP()
	ftpSrv, err := ftp.Start(m.FTPLn(), store, auth, tlsCfg)
	if err != nil {
		ln.Close()
		store.Close()
		return nil, err
	}
	ftpSrv.Driver().SetPasvRange(cfg.PasvMin, cfg.PasvMax)
	httpSrv, err := httpfs.Start(m.HTTPLn(), store, httpfs.Options{Anonymous: true})
	if err != nil {
		m.Close()
		store.Close()
		return nil, err
	}

	mode := "匿名只读"
	if !cfg.RO {
		mode = "匿名读写"
	}
	fmt.Printf("ftps-server: 根目录 %s | 端口 %d | 模式 %s | FTPS 证书 %s（SFTP 已禁用）\n",
		store.Root(), cfg.Port, mode, certSource(cfg))

	go m.Serve()
	return &Instance{ln: ln, mux: m, ftp: ftpSrv, http: httpSrv, store: store}, nil
}

// startAccount 装配账号模式：单端口嗅探分发 FTP(FTPS)/SFTP/HTTP + 可选独立 SFTP 端口。
func startAccount(cfg config.Config, store *vfs.FS, auth ftp.Auth, tlsCfg *tls.Config) (*Instance, error) {
	signer, err := tlsconf.LoadHostKey(cfg.HostKeyFile)
	if err != nil {
		store.Close()
		return nil, err
	}
	fmt.Printf("ftps-server: 根目录 %s | 端口 %d | 模式 %s | FTPS 证书 %s\n",
		store.Root(), cfg.Port, modeText(cfg), certSource(cfg))
	fmt.Printf("ftps-server: SFTP 主机密钥指纹 %s\n", tlsconf.Fingerprint(signer))

	// 登录失败审计日志：账号模式才有"失败"，匿名模式（无认证）不建文件。
	audit, err := openAudit(cfg)
	if err != nil {
		store.Close()
		return nil, err
	}

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		audit.Close()
		store.Close()
		return nil, fmt.Errorf("监听端口 %d 失败: %w", cfg.Port, err)
	}

	m := mux.New(ln)
	ftpSrv, err := ftp.Start(m.FTPLn(), store, auth, tlsCfg)
	if err != nil {
		ln.Close()
		audit.Close()
		store.Close()
		return nil, err
	}
	ftpSrv.Driver().SetPasvRange(cfg.PasvMin, cfg.PasvMax)
	ftpSrv.Driver().SetAuthLog(audit)
	guard := banlist.New()
	ftpSrv.Driver().SetGuard(guard)
	sftpShared, err := sftp.Start(m.SFTPLn(), store, cfg.User, cfg.Passwd, signer, guard, audit)
	if err != nil {
		m.Close()
		audit.Close()
		store.Close()
		return nil, err
	}
	httpSrv, err := httpfs.Start(m.HTTPLn(), store, httpfs.Options{User: cfg.User, Pass: cfg.Passwd, Guard: guard, AuthLog: audit})
	if err != nil {
		m.Close()
		audit.Close()
		store.Close()
		return nil, err
	}

	ins := &Instance{ln: ln, mux: m, ftp: ftpSrv, sftpShared: sftpShared, http: httpSrv, store: store, audit: audit}

	// 可选：独立 SFTP 端口（给不配合首包嗅探的 SSH 客户端留退路）。
	if cfg.SFTPPort != 0 {
		sln, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.SFTPPort))
		if err != nil {
			m.Close()
			audit.Close()
			store.Close()
			return nil, fmt.Errorf("监听 SFTP 端口 %d 失败: %w", cfg.SFTPPort, err)
		}
		dedicated, err := sftp.Start(sln, store, cfg.User, cfg.Passwd, signer, guard, audit)
		if err != nil {
			sln.Close()
			m.Close()
			audit.Close()
			store.Close()
			return nil, err
		}
		ins.sftpDedicated = dedicated
	}

	go m.Serve()
	return ins, nil
}

// openAudit 打开登录失败审计日志并做落点检查；-authlog 为空串时返回 nil（关闭）。
func openAudit(cfg config.Config) (*authlog.Logger, error) {
	if cfg.AuthLogFile == "" {
		return nil, nil
	}
	audit, err := authlog.Open(cfg.AuthLogFile)
	if err != nil {
		return nil, err
	}
	// 日志含密码原文：落在服务根目录内会被客户端下载，只提醒不强禁。
	if inSameDir(cfg.Path, cfg.AuthLogFile) {
		fmt.Printf("ftps-server: 警告——登录失败日志 %s 位于服务根目录内，可能被客户端下载，建议挪到根目录外\n", cfg.AuthLogFile)
	}
	return audit, nil
}

// inSameDir 报告 file 是否位于 dir 之内（含子目录）；任一路径解析失败按 false 处理。
func inSameDir(dir, file string) bool {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	absFile, err := filepath.Abs(file)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absDir, absFile)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// modeText 描述读写模式（日志展示用）。
func modeText(cfg config.Config) string {
	if cfg.RO {
		return "只读"
	}
	return "读写"
}

// certSource 描述 FTPS 证书来源（日志展示用）。
func certSource(cfg config.Config) string {
	if cfg.CertFile != "" {
		return cfg.CertFile
	}
	return "自动自签"
}

// Addr 返回共享端口的监听地址（Port=0 时为系统分配的实际地址）。
func (ins *Instance) Addr() string {
	return ins.ln.Addr().String()
}

// SFTPAddr 返回独立 SFTP 端口的监听地址，未启用时为空串。
func (ins *Instance) SFTPAddr() string {
	if ins.sftpDedicated == nil {
		return ""
	}
	return ins.sftpDedicated.Addr()
}

// Wait 阻塞直到服务退出。经 Stop() 正常关闭时返回 nil。
func (ins *Instance) Wait() error {
	err := ins.ftp.Wait()
	if ins.stopped.Load() {
		return nil
	}
	return err
}

// Stop 停止全部服务。
func (ins *Instance) Stop() error {
	ins.stopped.Store(true)
	if ins.sftpDedicated != nil {
		ins.sftpDedicated.Stop()
	}
	if ins.http != nil {
		ins.http.Stop()
	}
	// 关闭真实监听器与全部队列，从而结束 FTP 与 SFTP 的接受循环。
	if err := ins.mux.Close(); err != nil {
		return err
	}
	// 审计日志先于 vfs 关闭（两者无依赖，顺序只为可读性）。
	if err := ins.audit.Close(); err != nil {
		return err
	}
	// 最后关 vfs 根句柄：Windows 下不关会锁住根目录。
	return ins.store.Close()
}
