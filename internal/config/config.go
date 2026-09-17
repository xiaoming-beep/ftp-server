// Package config 定义 ftps-server 的命令行参数与校验规则。
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Config 是装配服务器所需的全部参数。
type Config struct {
	Path        string // 服务根目录
	Port        int    // FTP/FTPS/SFTP 共用端口
	RW          bool   // 读写模式（默认）
	RO          bool   // 只读模式，与 -rw 互斥
	User        string // 账号模式用户名
	Passwd      string // 账号模式密码
	Anonymous   bool   // 匿名模式：任意凭据可登录，SFTP 禁用
	CertFile    string // FTPS 证书（PEM），与 -key 成对
	KeyFile     string // FTPS 私钥（PEM），与 -cert 成对
	HostKeyFile string // SSH 主机密钥（PEM）
	SFTPPort    int    // 可选独立 SFTP 端口，0 为关闭
	PasvMin     int    // PASV 数据端口下限，Validate 后有效，0 表示随机
	PasvMax     int    // PASV 数据端口上限，Validate 后有效
	AuthLogFile string // 登录失败审计日志路径（记录尝试的 IP/账号/密码），空串关闭

	pasvRaw string // -pasv-range 原始值，Validate 时解析
}

// Parse 从参数列表构造 Config，参数格式错误时返回 error。
func Parse(args []string) (Config, error) {
	fs := flag.NewFlagSet("ftps-server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	cfg := Config{}
	fs.StringVar(&cfg.Path, "path", ".", "服务根目录")
	fs.IntVar(&cfg.Port, "port", 21, "FTP/FTPS/SFTP 共用端口")
	fs.BoolVar(&cfg.RW, "rw", true, "读写模式（默认）")
	fs.BoolVar(&cfg.RO, "ro", false, "只读模式")
	fs.StringVar(&cfg.User, "user", "", "账号（须与 -passwd 同时提供）")
	fs.StringVar(&cfg.Passwd, "passwd", "", "密码（须与 -user 同时提供）")
	fs.BoolVar(&cfg.Anonymous, "anonymous", false, "匿名模式：任意凭据可登录，SFTP 禁用")
	fs.StringVar(&cfg.CertFile, "cert", "", "FTPS 证书 PEM 文件")
	fs.StringVar(&cfg.KeyFile, "key", "", "FTPS 私钥 PEM 文件")
	fs.StringVar(&cfg.HostKeyFile, "hostkey", "", "SSH 主机密钥 PEM 文件")
	fs.IntVar(&cfg.SFTPPort, "sftp-port", 0, "可选独立 SFTP 端口，0 为关闭")
	fs.StringVar(&cfg.pasvRaw, "pasv-range", "", "PASV 数据端口范围，如 60000-60100")
	fs.StringVar(&cfg.AuthLogFile, "authlog", "auth-failures.log", "登录失败审计日志（JSON 行，含账号密码原文），空串关闭；匿名模式不写")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}

	// 归一化读写模式：-ro 单独传入时覆盖 -rw 的默认值，两个都显式给出才算冲突。
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case given["rw"] && given["ro"]:
		return Config{}, errors.New("-rw 与 -ro 互斥，只能给一个")
	case given["ro"]:
		cfg.RW, cfg.RO = false, true
	default:
		cfg.RW, cfg.RO = true, false
	}
	return cfg, nil
}

// Validate 校验参数组合，并解析派生字段（pasv 范围）。
// -path 不存在时自动创建（含父目录）。
func (c *Config) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("端口 %d 越界（1-65535）", c.Port)
	}
	if c.SFTPPort < 0 || c.SFTPPort > 65535 {
		return fmt.Errorf("SFTP 端口 %d 越界（0-65535，0 为关闭）", c.SFTPPort)
	}
	if c.RW && c.RO {
		return errors.New("-rw 与 -ro 互斥")
	}
	if c.Anonymous && (c.User != "" || c.Passwd != "") {
		return errors.New("-anonymous 不能与 -user/-passwd 同时使用")
	}
	if (c.User == "") != (c.Passwd == "") {
		return errors.New("-user 与 -passwd 必须同时提供")
	}
	// 未设置任何凭据（没有密码）时自动进入匿名模式：SFTP 关闭，FTP 任意凭据可登录。
	if !c.Anonymous && c.User == "" {
		c.Anonymous = true
	}

	info, err := os.Stat(c.Path)
	if err != nil {
		// 根目录不存在时自动创建（含父目录），方便首次使用直接指向新路径。
		if !os.IsNotExist(err) {
			return fmt.Errorf("路径不可访问: %w", err)
		}
		if err := os.MkdirAll(c.Path, 0o755); err != nil {
			return fmt.Errorf("创建根目录 %s 失败: %w", c.Path, err)
		}
		if info, err = os.Stat(c.Path); err != nil {
			return fmt.Errorf("路径不可访问: %w", err)
		}
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是目录", c.Path)
	}

	if (c.CertFile == "") != (c.KeyFile == "") {
		return errors.New("-cert 与 -key 必须同时提供")
	}

	min, max, err := parsePasvRange(c.pasvRaw)
	if err != nil {
		return err
	}
	c.PasvMin, c.PasvMax = min, max
	return nil
}

// parsePasvRange 解析 "起点-终点" 格式的端口范围，空串表示随机端口。
func parsePasvRange(raw string) (min, max int, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, nil
	}
	parts := strings.Split(raw, "-")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("-pasv-range 格式应为 起点-终点，收到 %q", raw)
	}
	if min, err = strconv.Atoi(parts[0]); err != nil {
		return 0, 0, fmt.Errorf("-pasv-range 起点无效: %w", err)
	}
	if max, err = strconv.Atoi(parts[1]); err != nil {
		return 0, 0, fmt.Errorf("-pasv-range 终点无效: %w", err)
	}
	if min < 1 || max > 65535 || min > max {
		return 0, 0, fmt.Errorf("-pasv-range 范围 %d-%d 无效（需 1-65535 且起点不大于终点）", min, max)
	}
	return min, max, nil
}
