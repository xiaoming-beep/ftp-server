package banlist

import (
	"testing"
	"time"
)

// fakeClock 返回可控时钟：测试里用 advance 推进时间。
type fakeClock struct{ now time.Time }

func (f *fakeClock) Now() time.Time { return f.now }

func (f *fakeClock) advance(d time.Duration) { f.now = f.now.Add(d) }

func newList() (*List, *fakeClock) {
	fc := &fakeClock{now: time.Date(2026, 9, 17, 12, 0, 0, 0, time.UTC)}
	return NewWithClock(fc.Now), fc
}

func TestThresholdBans(t *testing.T) {
	l, _ := newList()

	for i := 0; i < Threshold-1; i++ {
		l.Fail("1.2.3.4")
		if l.Allowed("1.2.3.4") != true {
			t.Fatalf("第 %d 次失败不应封禁", i+1)
		}
	}
	l.Fail("1.2.3.4")
	if l.Allowed("1.2.3.4") {
		t.Fatal("连续失败达到阈值应封禁")
	}

	// 其他 IP 不受影响。
	if !l.Allowed("5.6.7.8") {
		t.Fatal("其他 IP 不应被封禁")
	}
}

func TestSuccessResetsCounter(t *testing.T) {
	l, _ := newList()

	for i := 0; i < Threshold-1; i++ {
		l.Fail("1.2.3.4")
	}
	l.Success("1.2.3.4") // 登录成功，计数清零
	for i := 0; i < Threshold-1; i++ {
		l.Fail("1.2.3.4")
	}
	if !l.Allowed("1.2.3.4") {
		t.Fatal("成功清零后未达阈值不应封禁")
	}
	l.Fail("1.2.3.4") // 清零后的第 5 次
	if l.Allowed("1.2.3.4") {
		t.Fatal("清零后重新累计到阈值应封禁")
	}
}

func TestBanExpiresAndCounterResets(t *testing.T) {
	l, fc := newList()

	for i := 0; i < Threshold; i++ {
		l.Fail("1.2.3.4")
	}
	if l.Allowed("1.2.3.4") {
		t.Fatal("应处于封禁中")
	}

	fc.advance(Duration - time.Minute)
	if l.Allowed("1.2.3.4") {
		t.Fatal("到期前仍应封禁")
	}
	fc.advance(time.Minute)
	if !l.Allowed("1.2.3.4") {
		t.Fatal("到期后应解禁")
	}

	// 解禁后计数应已清零：单次失败不触发再封禁。
	l.Fail("1.2.3.4")
	if !l.Allowed("1.2.3.4") {
		t.Fatal("解禁后计数应重新起算")
	}
}

func TestFailDuringBanExtends(t *testing.T) {
	l, fc := newList()

	for i := 0; i < Threshold; i++ {
		l.Fail("1.2.3.4")
	}
	// 封禁期内不断失败，每次都顺延。
	for i := 0; i < 5; i++ {
		fc.advance(Duration - time.Second)
		l.Fail("1.2.3.4")
		if l.Allowed("1.2.3.4") {
			t.Fatalf("顺延期间不应解禁（第 %d 次）", i+1)
		}
	}
	// 停止作恶后，最后一次顺延的完整周期内仍封禁，之后解禁。
	fc.advance(Duration + time.Second)
	if !l.Allowed("1.2.3.4") {
		t.Fatal("停止作恶一个周期后应解禁")
	}
}

func TestUnknownIPIsAllowed(t *testing.T) {
	l, _ := newList()
	if !l.Allowed("从未见过的IP") {
		t.Fatal("未记录的 IP 应放行")
	}
	// 对未记录 IP 调 Success 不应报错。
	l.Success("从未见过的IP")
}
