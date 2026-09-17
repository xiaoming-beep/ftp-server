package authlog

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// readEvents 读回整个日志并按 JSON 行解析。
func readEvents(t *testing.T, path string) []Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var evs []Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("日志行不是合法 JSON: %q, %v", line, err)
		}
		evs = append(evs, ev)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestAppendAndParse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	l.Fail("FTP", "1.2.3.4", "admin", "猜错一", ReasonBadCredentials)
	l.Fail("SFTP", "5.6.7.8", "root", "密码本身正确", ReasonBanned)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	// 重新打开应追加而不是覆盖。
	l2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	l2.Fail(`HTTP`, "1.2.3.4", `a"b\c`, "换行\n密码", ReasonBadCredentials)
	l2.Close()

	evs := readEvents(t, path)
	if len(evs) != 3 {
		t.Fatalf("应有 3 条记录，实际 %d 条", len(evs))
	}
	if evs[0].Proto != "FTP" || evs[0].IP != "1.2.3.4" || evs[0].User != "admin" || evs[0].Pass != "猜错一" || evs[0].Reason != ReasonBadCredentials {
		t.Fatalf("第 1 条不对: %+v", evs[0])
	}
	if evs[1].Reason != ReasonBanned {
		t.Fatalf("第 2 条应为封禁拒绝: %+v", evs[1])
	}
	if evs[2].User != `a"b\c` || evs[2].Pass != "换行\n密码" {
		t.Fatalf("特殊字符未正确转义: %+v", evs[2])
	}
	if evs[0].Time == "" || !strings.Contains(evs[0].Time, "T") {
		t.Fatalf("time 应为 RFC3339: %q", evs[0].Time)
	}
}

func TestNilLoggerIsNoop(t *testing.T) {
	var l *Logger
	l.Fail("FTP", "1.1.1.1", "u", "p", ReasonBadCredentials) // 不应 panic
	if err := l.Close(); err != nil {
		t.Fatalf("nil Close 不应报错: %v", err)
	}
}

func TestConcurrentWritesStayLineAligned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const n = 32
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			l.Fail("FTP", "127.0.0.1", "u", "p", ReasonBadCredentials)
		}(i)
	}
	wg.Wait()
	l.Close()

	evs := readEvents(t, path)
	if len(evs) != n {
		t.Fatalf("并发写应得 %d 条完整记录，实际 %d 条", n, len(evs))
	}
}
