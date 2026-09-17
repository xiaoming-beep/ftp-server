package ftp

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ftps-server/internal/authlog"
	"ftps-server/internal/vfs"
)

func newTestDriver(t *testing.T) *Driver {
	t.Helper()
	store, err := vfs.Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return NewDriver(store, Auth{User: "admin", Pass: "123"})
}

func TestGetSettingsPasvRange(t *testing.T) {
	d := newTestDriver(t)

	s, err := d.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.PassiveTransferPortRange != nil {
		t.Fatal("未设置 pasv-range 时应为 nil（随机端口）")
	}

	d.SetPasvRange(60000, 60100)
	s, err = d.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.PassiveTransferPortRange == nil {
		t.Fatal("设置 pasv-range 后应返回端口分配器")
	}
	if !s.DisableSite {
		t.Fatal("SITE 应始终禁用（红线）")
	}
}

func TestAuthUserAccountMode(t *testing.T) {
	d := newTestDriver(t)

	if _, err := d.AuthUser(nil, "admin", "123"); err != nil {
		t.Fatalf("正确凭据应通过: %v", err)
	}
	if _, err := d.AuthUser(nil, "admin", "错误"); err == nil {
		t.Fatal("错误密码应被拒绝")
	}
	if _, err := d.AuthUser(nil, "admin", ""); err == nil {
		t.Fatal("空密码应被拒绝")
	}
}

func TestAuthUserAnonymousMode(t *testing.T) {
	store, err := vfs.Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	d := NewDriver(store, Auth{Anonymous: true})

	for _, cred := range [][2]string{
		{"anonymous", "a@b.c"},
		{"随便谁", "随便什么"},
		{"", ""},
	} {
		if _, err := d.AuthUser(nil, cred[0], cred[1]); err != nil {
			t.Fatalf("匿名模式应放行 %v: %v", cred, err)
		}
	}
}

// readAuditEvents 读回审计日志并按 JSON 行解析。
func readAuditEvents(t *testing.T, path string) []authlog.Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var evs []authlog.Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if sc.Text() == "" {
			continue
		}
		var ev authlog.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("审计行不是合法 JSON: %q, %v", sc.Text(), err)
		}
		evs = append(evs, ev)
	}
	return evs
}

func TestAuthUserFailureWritesAuditLog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.log")
	audit, err := authlog.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { audit.Close() })

	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := vfs.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	d := NewDriver(store, Auth{User: "admin", Pass: "123"})
	d.SetAuthLog(audit)

	if _, err := d.AuthUser(nil, "admin", "猜错"); err == nil {
		t.Fatal("错误密码应被拒绝")
	}
	if _, err := d.AuthUser(nil, "admin", "123"); err != nil {
		t.Fatalf("正确凭据应通过: %v", err)
	}

	// 只有失败进审计日志：成功不写。
	evs := readAuditEvents(t, logPath)
	if len(evs) != 1 {
		t.Fatalf("应有 1 条审计记录，实际 %d 条", len(evs))
	}
	if evs[0].Proto != "FTP" || evs[0].User != "admin" || evs[0].Pass != "猜错" || evs[0].Reason != authlog.ReasonBadCredentials {
		t.Fatalf("审计内容不对: %+v", evs[0])
	}
}
