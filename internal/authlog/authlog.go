// Package authlog 提供账号模式下的登录失败审计日志：
// 任何一次认证失败——无论该 IP 当时是否已处于封禁期——都把协议、来源 IP、
// 账号与密码原文以 JSON 行（一行一条）追加写入单一日志文件，
// 供防爆破观测与事后取证。
//
// 密码原文属敏感数据：文件权限 0600，且不应放在服务根目录内（否则可被客户端下载）。
package authlog

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

// 失败原因取值。
const (
	ReasonBadCredentials = "凭据错误"       // 账号或密码不正确（含封禁期内继续猜错）
	ReasonBanned         = "封禁期内凭据正确被拒" // 密码本身正确，但 IP 处于封禁期
)

// Event 是一条登录失败记录。
type Event struct {
	Time   string `json:"time"`  // RFC3339 纳秒精度
	Proto  string `json:"proto"` // FTP / SFTP / HTTP
	IP     string `json:"ip"`
	User   string `json:"user"`   // 客户端尝试的账号
	Pass   string `json:"pass"`   // 客户端尝试的密码原文
	Reason string `json:"reason"` // ReasonBadCredentials / ReasonBanned
}

// Logger 是追加写的登录失败审计日志，并发安全。
type Logger struct {
	mu sync.Mutex
	f  *os.File
}

// Open 打开（必要时创建）审计日志文件，追加写。
func Open(path string) (*Logger, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开登录失败日志 %s 失败: %w", path, err)
	}
	return &Logger{f: f}, nil
}

// Fail 追加一条失败记录。l 为 nil 时空操作（匿名模式不存在认证失败，
// 各协议层无需再做 nil 判断）。
func (l *Logger) Fail(proto, ip, user, pass, reason string) {
	if l == nil {
		return
	}
	b, err := json.Marshal(Event{
		Time:   time.Now().Format(time.RFC3339Nano),
		Proto:  proto,
		IP:     ip,
		User:   user,
		Pass:   pass,
		Reason: reason,
	})
	if err != nil {
		log.Printf("登录失败日志序列化失败: %v", err)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		// 审计日志写失败只告警不中断：登录主流程优先。
		log.Printf("登录失败日志写入失败: %v", err)
	}
}

// Close 关闭日志文件。
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	return l.f.Close()
}
