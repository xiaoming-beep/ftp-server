// Package httpfs 提供浏览器只读访问：目录列表（HTML）、文件下载与原生预览。
// 与 FTP/SFTP 共享同一个 vfs 沙箱；永远只读（仅 GET/HEAD）。
package httpfs

import (
	"crypto/subtle"
	"errors"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"

	"ftps-server/internal/authlog"
	"ftps-server/internal/banlist"
	"ftps-server/internal/vfs"
)

// Options 是 HTTP 访问的认证配置，语义与 ftp.Auth 一致。
type Options struct {
	User      string          // 账号模式用户名
	Pass      string          // 账号模式密码
	Anonymous bool            // 匿名：不校验凭据
	Guard     *banlist.List   // 防爆破黑名单，nil 表示不启用
	AuthLog   *authlog.Logger // 登录失败审计日志，nil 表示不记录
}

// New 构造挂接在 vfs 上的 HTTP 处理器。
func New(store *vfs.FS, opts Options) http.Handler {
	return &handler{store: store, opts: opts}
}

type handler struct {
	store *vfs.FS
	opts  Options
}

// authorized 校验 HTTP Basic 认证；匿名模式恒通过。
// 认证成败同时上报防爆破黑名单（Guard 为 nil 时跳过）；
// 每次失败（无论是否处于封禁期）另写入审计日志（AuthLog 为 nil 时跳过）。
func (h *handler) authorized(r *http.Request) bool {
	if h.opts.Anonymous {
		return true
	}
	user, pass, ok := r.BasicAuth()
	userOK := ok && subtle.ConstantTimeCompare([]byte(user), []byte(h.opts.User)) == 1
	passOK := ok && subtle.ConstantTimeCompare([]byte(pass), []byte(h.opts.Pass)) == 1
	credOK := userOK && passOK
	ip := banlist.IPOf(r.RemoteAddr)

	if h.opts.Guard != nil {
		switch {
		case credOK && !h.opts.Guard.Allowed(ip):
			// 封禁期内凭据正确：IP 级封禁照常拒绝，不顺延、不清零。
			h.opts.AuthLog.Fail("HTTP", ip, user, pass, authlog.ReasonBanned)
			return false
		case credOK:
			h.opts.Guard.Success(ip)
		default:
			h.opts.Guard.Fail(ip)
			if !h.opts.Guard.Allowed(ip) {
				log.Printf("HTTP 已触发 IP 封禁（来源 %s）", ip)
				h.opts.AuthLog.Fail("HTTP", ip, user, pass, authlog.ReasonBadCredentials)
				return false
			}
		}
	}
	if !credOK {
		h.opts.AuthLog.Fail("HTTP", ip, user, pass, authlog.ReasonBadCredentials)
	}
	return credOK
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="ftps-server"`)
		http.Error(w, "需要登录", http.StatusUnauthorized)
		return
	}
	// HTTP 永远只读：写类方法一律拒绝。
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "浏览器访问仅支持只读", http.StatusMethodNotAllowed)
		return
	}

	// URL 路径已百分号解码；先做词法清理（去尾部斜杠、解析 . / ..），
	// 再交给 vfs 沙箱——清理只影响形式，越界与否由 os.Root 最终裁决。
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")

	info, err := h.store.Stat(name)
	if err != nil {
		httpError(w, err)
		return
	}

	if info.IsDir() {
		// 目录必须以 / 结尾，否则相对链接会错位。
		if !strings.HasSuffix(r.URL.Path, "/") {
			http.Redirect(w, r, path.Base(r.URL.Path)+"/", http.StatusMovedPermanently)
			return
		}
		h.serveList(w, r, name)
		return
	}
	h.serveFile(w, r, name)
}

// serveList 渲染目录列表。
func (h *handler) serveList(w http.ResponseWriter, r *http.Request, dir string) {
	entries, err := h.store.ReadDir(dir)
	if err != nil {
		httpError(w, err)
		return
	}

	type item struct {
		Name    string
		URL     string
		IsDir   bool
		Size    string
		ModTime string
	}
	items := make([]item, 0, len(entries))
	for _, e := range entries {
		it := item{Name: e.Name(), IsDir: e.IsDir()}
		if !e.IsDir() {
			if info, err := e.Info(); err == nil {
				it.Size = humanSize(info.Size())
			}
			it.URL = urlEscape(e.Name())
		} else {
			it.URL = urlEscape(e.Name()) + "/"
		}
		if info, err := e.Info(); err == nil {
			it.ModTime = info.ModTime().Format("2006-01-02 15:04")
		}
		items = append(items, it)
	}
	// 目录在前，其余按名称排序（ReadDir 本身已按名称排序）。
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return items[i].Name < items[j].Name
	})

	// 上一级链接：根目录没有。
	parent := ""
	if dir != "" && dir != "." {
		parent = "../"
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	listTmpl.Execute(w, struct {
		Path    string
		Parent  string
		Entries []item
	}{
		Path:    "/" + dir,
		Parent:  parent,
		Entries: items,
	})
}

// serveFile 输出文件内容；http.ServeContent 提供按扩展名的 Content-Type
// （浏览器原生预览图片/文本/PDF/音视频）与 Range 断点支持。
func (h *handler) serveFile(w http.ResponseWriter, r *http.Request, name string) {
	f, err := h.store.Open(name)
	if err != nil {
		httpError(w, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		httpError(w, err)
		return
	}
	http.ServeContent(w, r, path.Base(name), info.ModTime(), f)
}

// httpError 把 vfs/os 的错误映射为 HTTP 状态码，不泄露内部路径细节。
func httpError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		http.Error(w, "文件不存在", http.StatusNotFound)
	case errors.Is(err, os.ErrPermission), errors.Is(err, vfs.ErrReadOnly):
		http.Error(w, "没有权限", http.StatusForbidden)
	default:
		http.Error(w, "访问失败", http.StatusInternalServerError)
	}
}

// humanSize 把字节数格式化为人类可读大小。
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return itoa(n) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return itoa(n/div) + "." + itoa((n%div)*10/div) + " " + "KMGTPE"[exp:exp+1] + "B"
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// urlEscape 转义条目名用于 href。
func urlEscape(name string) string {
	return strings.ReplaceAll(template.URLQueryEscaper(name), "+", "%20")
}

// listTmpl 是目录列表页面模板；条目名全部经模板转义，防文件名注入 HTML。
var listTmpl = template.Must(template.New("list").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>ftps-server - {{.Path}}</title>
<style>
body{font-family:system-ui,-apple-system,"Segoe UI",sans-serif;margin:2rem;color:#222}
h1{font-size:1.2rem}
table{border-collapse:collapse;width:100%;max-width:60rem}
td,th{padding:.4rem .6rem;border-bottom:1px solid #eee;text-align:left;white-space:nowrap}
td:nth-child(3),th:nth-child(3),td:nth-child(4),th:nth-child(4){text-align:right}
a{text-decoration:none}
a:hover{text-decoration:underline}
.dir{font-weight:600}
footer{margin-top:1.5rem;color:#888;font-size:.85rem}
</style>
</head>
<body>
<h1>目录 {{.Path}}</h1>
<table>
<tr><th>名称</th><th>类型</th><th>大小</th><th>修改时间</th></tr>
{{if .Parent}}<tr><td colspan="4"><a href="{{.Parent}}">↰ 上一级</a></td></tr>{{end}}
{{range .Entries}}
<tr>
<td><a href="{{.URL}}" {{if .IsDir}}class="dir"{{end}}>{{.Name}}{{if .IsDir}}/{{end}}</a></td>
<td>{{if .IsDir}}目录{{else}}文件{{end}}</td>
<td>{{.Size}}</td>
<td>{{.ModTime}}</td>
</tr>
{{end}}
</table>
<footer>ftps-server 只读浏览</footer>
</body>
</html>
`))
