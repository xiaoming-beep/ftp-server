package config

import (
	"os"
	"path/filepath"
	"testing"
)

// valid 返回一份能通过校验的基础配置，各用例按需覆盖字段。
func valid(t *testing.T) Config {
	t.Helper()
	return Config{
		Path:   t.TempDir(),
		Port:   2121,
		User:   "admin",
		Passwd: "123456",
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{"账号模式完整", func(c *Config) {}, false},
		{"匿名模式", func(c *Config) { c.User, c.Passwd = "", ""; c.Anonymous = true }, false},
		{"不设凭据自动匿名", func(c *Config) { c.User, c.Passwd = "", "" }, false},
		{"匿名加sftp端口合法仅警告", func(c *Config) { c.User, c.Passwd = "", ""; c.Anonymous = true; c.SFTPPort = 990 }, false},
		{"只给密码", func(c *Config) { c.User = "" }, true},
		{"只给用户", func(c *Config) { c.Passwd = "" }, true},
		{"账号与匿名同给", func(c *Config) { c.Anonymous = true }, true},
		{"rw与ro同给", func(c *Config) { c.RW, c.RO = true, true }, true},
		{"端口过小", func(c *Config) { c.Port = 0 }, true},
		{"端口过大", func(c *Config) { c.Port = 65536 }, true},
		{"sftp端口过大", func(c *Config) { c.SFTPPort = 65536 }, true},
		{"路径不存在自动创建", func(c *Config) { c.Path = filepath.Join(t.TempDir(), "新建目录") }, false},
		{"路径含缺失父级一并创建", func(c *Config) { c.Path = filepath.Join(t.TempDir(), "a", "b", "c") }, false},
		{"路径是文件不是目录", func(c *Config) {
			p := filepath.Join(t.TempDir(), "f")
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			c.Path = p
		}, true},
		{"pasv格式错", func(c *Config) { c.pasvRaw = "abc" }, true},
		{"pasv范围反序", func(c *Config) { c.pasvRaw = "60100-60000" }, true},
		{"pasv范围正常", func(c *Config) { c.pasvRaw = "60000-60100" }, false},
		{"pasv负数", func(c *Config) { c.pasvRaw = "-5-60000" }, true},
		{"只给cert没给key", func(c *Config) { c.CertFile = "a.pem" }, true},
		{"只给key没给cert", func(c *Config) { c.KeyFile = "a.key" }, true},
		{"cert与key成对", func(c *Config) { c.CertFile = "a.pem"; c.KeyFile = "a.key" }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := valid(t)
			c.mutate(&cfg)
			err := cfg.Validate()
			if (err != nil) != c.wantErr {
				t.Fatalf("Validate() = %v, wantErr %v", err, c.wantErr)
			}
		})
	}
}

func TestValidateCreatesMissingPath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "自动创建", "share")
	cfg := valid(t)
	cfg.Path = p
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	info, err := os.Stat(p)
	if err != nil || !info.IsDir() {
		t.Fatalf("缺失目录未被自动创建: info=%v, err=%v", info, err)
	}
}

func TestValidateParsesPasvRange(t *testing.T) {
	cases := []struct {
		raw       string
		wantMin   int
		wantMax   int
		wantValid bool
	}{
		{"", 0, 0, true},
		{"60000-60100", 60000, 60100, true},
		{"2121-2121", 2121, 2121, true},
		{"abc", 0, 0, false},
		{"60000-", 0, 0, false},
		{"-60000", 0, 0, false},
		{"60000-60100-60200", 0, 0, false},
	}
	for _, c := range cases {
		cfg := valid(t)
		cfg.pasvRaw = c.raw
		err := cfg.Validate()
		if c.wantValid != (err == nil) {
			t.Fatalf("Validate(pasvRaw=%q) = %v, 期望有效=%v", c.raw, err, c.wantValid)
		}
		if c.wantValid && (cfg.PasvMin != c.wantMin || cfg.PasvMax != c.wantMax) {
			t.Fatalf("pasvRaw=%q 解析为 [%d,%d]，期望 [%d,%d]", c.raw, cfg.PasvMin, cfg.PasvMax, c.wantMin, c.wantMax)
		}
	}
}

func TestParseFlags(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr bool
		check   func(*testing.T, Config)
	}{
		{"默认值", nil, false, func(t *testing.T, c Config) {
			if c.Path != "." || c.Port != 21 || !c.RW || c.RO || c.SFTPPort != 0 {
				t.Fatalf("默认值不对: %+v", c)
			}
			if c.AuthLogFile != "auth-failures.log" {
				t.Fatalf("authlog 默认值不对: %q", c.AuthLogFile)
			}
		}},
		{"用户示例命令", []string{"-path", "./", "--port", "21", "-rw", "-user", "admin", "-passwd", "123456"}, false, func(t *testing.T, c Config) {
			if c.Path != "./" || c.Port != 21 || !c.RW || c.User != "admin" || c.Passwd != "123456" {
				t.Fatalf("解析结果不对: %+v", c)
			}
		}},
		{"只读模式", []string{"-ro"}, false, func(t *testing.T, c Config) {
			if !c.RO || c.RW {
				t.Fatalf("-ro 应覆盖 -rw 默认: %+v", c)
			}
		}},
		{"单横杠双横杠等价", []string{"--sftp-port", "990", "-pasv-range", "60000-60100"}, false, func(t *testing.T, c Config) {
			if c.SFTPPort != 990 || c.pasvRaw != "60000-60100" {
				t.Fatalf("解析结果不对: %+v", c)
			}
		}},
		{"未知参数报错", []string{"-nope"}, true, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Parse(c.args)
			if c.wantErr {
				if err == nil {
					t.Fatal("Parse 应返回错误")
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() = %v", err)
			}
			c.check(t, cfg)
		})
	}
}
