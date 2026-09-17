// Package banlist 提供纯内存的认证防爆破黑名单：
// 同一 IP 连续认证失败达阈值即封禁，封禁期内再失败则顺延到期时间。
// 重启即清空，不落盘。
package banlist

import (
	"log"
	"net"
	"sync"
	"time"
)

// Threshold 是触发封禁的连续认证失败次数。
const Threshold = 5

// Duration 是单次封禁时长；封禁期内再失败则从当前时刻重新起算。
const Duration = 10 * time.Minute

type entry struct {
	fails int
	until time.Time // 零值表示未封禁
}

// List 是按 IP 记录失败计数与封禁期限的黑名单。
type List struct {
	mu  sync.Mutex
	ips map[string]*entry
	now func() time.Time // 可注入时钟，测试用
}

// New 创建黑名单，使用系统时钟。
func New() *List {
	return NewWithClock(time.Now)
}

// NewWithClock 同 New，但使用注入的时钟。
func NewWithClock(now func() time.Time) *List {
	return &List{ips: make(map[string]*entry), now: now}
}

// IPOf 从 "host:port" 形式的网络地址中提取 IP；解析失败时原样返回。
func IPOf(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// Allowed 报告该 IP 当前是否允许认证。
func (l *List) Allowed(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.ips[ip]
	if !ok {
		return true
	}
	if !e.until.IsZero() {
		if l.now().Before(e.until) {
			return false
		}
		// 封禁到期：清空记录，重新起算。
		delete(l.ips, ip)
		log.Printf("黑名单：IP %s 封禁到期，已解禁", ip)
		return true
	}
	return true
}

// Fail 记录一次认证失败：未封禁则累计计数，达到阈值即封禁；
// 已在封禁中则顺延到期时间（反复作恶延长）。
func (l *List) Fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.ips[ip]
	if e == nil {
		e = &entry{}
		l.ips[ip] = e
	}
	now := l.now()
	if !e.until.IsZero() && now.Before(e.until) {
		e.until = now.Add(Duration)
		log.Printf("黑名单：IP %s 封禁期内继续失败，顺延 %v", ip, Duration)
		return
	}
	e.fails++
	if e.fails >= Threshold {
		e.until = now.Add(Duration)
		log.Printf("黑名单：IP %s 连续失败 %d 次，封禁 %v", ip, e.fails, Duration)
	}
}

// Success 记录一次认证成功，清零失败计数（"连续失败"的连续语义）。
func (l *List) Success(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.ips[ip]; ok && e.until.IsZero() {
		e.fails = 0
	}
}
