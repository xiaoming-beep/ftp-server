package httpfs_test

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ftps-server/internal/authlog"
	"ftps-server/internal/httpfs"
	"ftps-server/internal/vfs"
)

// newServer 在临时目录上装配 HTTP 只读服务，返回测试服务器与根目录。
func newServer(t *testing.T, opts httpfs.Options) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := vfs.Open(dir, true) // HTTP 永远只读
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := httptest.NewServer(httpfs.New(store, opts))
	t.Cleanup(srv.Close)
	return srv, dir
}

func seed(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, url string) *http.Response {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s = %v", url, err)
	}
	return resp
}

func TestAnonymousDirListingAndDownload(t *testing.T) {
	srv, dir := newServer(t, httpfs.Options{Anonymous: true})
	seed(t, dir, "hello.txt", "你好 HTTP")
	seed(t, dir, "子目录/内文件.txt", "x")

	resp := get(t, srv.URL+"/")
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("根目录状态码 = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "hello.txt") || !strings.Contains(string(body), "%E5%AD%90%E7%9B%AE%E5%BD%95") {
		t.Fatalf("目录列表缺少条目（含 URL 转义的子目录）:\n%s", body)
	}

	// 下载文件内容一致。
	resp2 := get(t, srv.URL+"/hello.txt")
	defer resp2.Body.Close()
	got, _ := io.ReadAll(resp2.Body)
	if string(got) != "你好 HTTP" {
		t.Fatalf("下载内容 = %q", got)
	}
	if ct := resp2.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("Content-Type = %s，浏览器应能预览文本", ct)
	}

	// 子目录列表。
	resp3 := get(t, srv.URL+"/%E5%AD%90%E7%9B%AE%E5%BD%95/")
	defer resp3.Body.Close()
	if resp3.StatusCode != 200 {
		t.Fatalf("子目录状态码 = %d", resp3.StatusCode)
	}
}

func TestImagePreviewContentType(t *testing.T) {
	srv, dir := newServer(t, httpfs.Options{Anonymous: true})
	seed(t, dir, "pic.png", "\x89PNG\r\n\x1a\n")

	resp := get(t, srv.URL+"/pic.png")
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %s，期望 image/png", ct)
	}
}

func TestRangeRequestForMediaPreview(t *testing.T) {
	srv, dir := newServer(t, httpfs.Options{Anonymous: true})
	seed(t, dir, "media.bin", "0123456789")

	req, _ := http.NewRequest("GET", srv.URL+"/media.bin", nil)
	req.Header.Set("Range", "bytes=0-3")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("Range 请求状态码 = %d，期望 206", resp.StatusCode)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "0123" {
		t.Fatalf("Range 内容 = %q", got)
	}
}

func TestNotFoundAndMethodNotAllowed(t *testing.T) {
	srv, _ := newServer(t, httpfs.Options{Anonymous: true})

	if resp := get(t, srv.URL+"/不存在.txt"); resp.StatusCode != 404 {
		t.Fatalf("缺失文件状态码 = %d", resp.StatusCode)
	}

	// 路径逃逸必须被拒绝而不是泄露。
	if resp := get(t, srv.URL+"/../外部.txt"); resp.StatusCode == 200 {
		t.Fatal("路径逃逸不应成功")
	}

	resp, err := http.Post(srv.URL+"/", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST 状态码 = %d，期望 405", resp.StatusCode)
	}
}

func TestBasicAuthInAccountMode(t *testing.T) {
	srv, dir := newServer(t, httpfs.Options{User: "admin", Pass: "123"})
	seed(t, dir, "私有.txt", "机密")

	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
	}

	resp := get(t, srv.URL+"/")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未认证状态码 = %d，期望 401", resp.StatusCode)
	}
	if resp.Header.Get("WWW-Authenticate") == "" {
		t.Fatal("应携带 WWW-Authenticate 以触发浏览器弹窗")
	}

	req, _ := http.NewRequest("GET", srv.URL+"/私有.txt", nil)
	req.SetBasicAuth("admin", "错误")
	resp2, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误密码状态码 = %d", resp2.StatusCode)
	}

	req3, _ := http.NewRequest("GET", srv.URL+"/私有.txt", nil)
	req3.SetBasicAuth("admin", "123")
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	got, _ := io.ReadAll(resp3.Body)
	if string(got) != "机密" {
		t.Fatalf("正确凭据下载 = %q", got)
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

func TestFailedAuthWritesAuditLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "audit.log")
	audit, err := authlog.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { audit.Close() })
	srv, _ := newServer(t, httpfs.Options{User: "admin", Pass: "123", AuthLog: audit})

	// 完全不带凭据：账号密码记空串。
	resp := get(t, srv.URL+"/")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未认证状态码 = %d", resp.StatusCode)
	}

	// 带错误凭据：密码原文入审计。
	req, _ := http.NewRequest("GET", srv.URL+"/", nil)
	req.SetBasicAuth("admin", "猜错")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()

	audit.Close() // 刷盘后再读
	evs := readAuditEvents(t, logPath)
	if len(evs) != 2 {
		t.Fatalf("应有 2 条审计记录，实际 %d 条", len(evs))
	}
	if evs[0].Proto != "HTTP" || evs[0].User != "" || evs[0].Pass != "" || evs[0].Reason != authlog.ReasonBadCredentials {
		t.Fatalf("无凭据审计不对: %+v", evs[0])
	}
	if evs[1].User != "admin" || evs[1].Pass != "猜错" {
		t.Fatalf("错误凭据审计不对: %+v", evs[1])
	}
	if evs[0].IP == "" {
		t.Fatal("审计记录应含来源 IP")
	}
}
