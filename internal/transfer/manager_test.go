package transfer

import (
	"bytes"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kist/internal/crypto"
)

// TestTempDirFailureLogged 临时目录清不掉/建不起来必须留痕(TODO-07 静默黑洞)。
func TestTempDirFailureLogged(t *testing.T) {
	// 让 tempRoot 的父链中隔一个普通文件:RemoveAll 无东西可删返回 nil,
	// 随后 MkdirAll 必败——正好覆盖原 `_ = e` 的静默分支
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", filepath.Join(blocker, "sub"))

	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)

	_ = NewManager(Deps{MK: func() (crypto.MasterKey, bool) { return crypto.MasterKey{}, true }})
	s := buf.String()
	if !strings.Contains(s, "临时目录失败") || !strings.Contains(s, "level=WARN") {
		t.Fatalf("临时目录失败应记 Warn: %q", s)
	}
}

// TestSpeedWindowMath 速率滑窗的纯逻辑:差商、采样合并、重试回退清窗、
// 过期裁剪、静默判停。时刻全部注入,不依赖真实睡眠。
func TestSpeedWindowMath(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	s := func(off time.Duration, b int64) speedSample { return speedSample{t: t0.Add(off), b: b} }

	// 首尾差商:1 秒传 200B → 200 B/s;单点样本不出速率
	var w []speedSample
	w = appendSpeedSample(w, s(0, 0))
	if _, ok := windowRate(w); ok {
		t.Fatalf("单点样本不应出速率: %+v", w)
	}
	w = appendSpeedSample(w, s(time.Second, 200))
	rate, ok := windowRate(w)
	if !ok || rate != 200 {
		t.Fatalf("差商不符: %v %v %v", rate, ok, w)
	}

	// 密集回调合并:间隔不足 100ms 只留最新(时刻与字节都取新)。
	// 合并后窗口 = [(0s,0), (1.05s,260)],差商 260/1.05 ≈ 247.62
	w = appendSpeedSample(w, s(time.Second+50*time.Millisecond, 260))
	if len(w) != 2 || w[1].b != 260 || !w[1].t.Equal(t0.Add(time.Second+50*time.Millisecond)) {
		t.Fatalf("密集采样应合并且取最新: %+v", w)
	}
	rate, ok = windowRate(w)
	if !ok || math.Abs(rate-260/1.05) > 0.01 {
		t.Fatalf("合并后差商应以窗口首尾为准: %v %v", rate, ok)
	}

	// 重试重发字节回退:清窗自回退点重建,不产生负速率
	w = appendSpeedSample(w, s(2*time.Second, 0))
	if len(w) != 1 || w[0].b != 0 {
		t.Fatalf("字节回退应清窗重建: %+v", w)
	}
	w = appendSpeedSample(w, s(3*time.Second, 300))
	if rate, ok := windowRate(w); !ok || rate != 300 {
		t.Fatalf("重建后差商不符: %v %v", rate, ok)
	}

	// 过期裁剪:超出 5s 窗口的头部采样被丢弃,速率只反映近期
	w = nil
	w = appendSpeedSample(w, s(0, 0))
	w = appendSpeedSample(w, s(2*time.Second, 400))
	w = appendSpeedSample(w, s(6*time.Second, 600))
	if len(w) != 2 {
		t.Fatalf("过期采样应裁剪: %+v", w)
	}
	if rate, ok := windowRate(w); !ok || rate != 50 { // (600-400)/(6-2)s
		t.Fatalf("裁剪后差商不符: %v %v", rate, ok)
	}

	// 静默判停:尾采样后超过 3s 无新采样
	if staleSpeed(w, t0.Add(6*time.Second)) {
		t.Fatal("窗口未静默不应判停")
	}
	if !staleSpeed(w, t0.Add(6*time.Second+speedStall+time.Millisecond)) {
		t.Fatal("静默超过阈值应判停")
	}
	if staleSpeed(nil, t0) {
		t.Fatal("空窗口不应判停")
	}
}

// TestApplyProgressLocked 进度记账与速率/节流的联动(时刻注入):
// 速率随窗口更新、200ms 节流点翻转。
func TestApplyProgressLocked(t *testing.T) {
	m := NewManager(Deps{MK: func() (crypto.MasterKey, bool) { return crypto.MasterKey{}, true }})
	tr := &Transfer{ID: "speed-test", Phase: PhaseUploading}
	m.mu.Lock()
	m.m[tr.ID] = tr
	m.mu.Unlock()

	t0 := time.Now().Truncate(time.Second)
	m.mu.Lock()
	first := m.applyProgressLocked(tr, 0, t0)
	m.mu.Unlock()
	if !first || tr.BytesDone != 0 || tr.SpeedBPS != 0 {
		t.Fatalf("首个进度应即发且无速率: first=%v done=%d speed=%v", first, tr.BytesDone, tr.SpeedBPS)
	}

	// 100ms 内的密集回调:不外发,字节照记;单样本窗口的合并会把唯一样本
	// 原地更新成最新点(两次回调折叠为一个采样),速率仍不可算
	m.mu.Lock()
	should := m.applyProgressLocked(tr, 100, t0.Add(50*time.Millisecond))
	m.mu.Unlock()
	if should || tr.BytesDone != 100 || tr.SpeedBPS != 0 {
		t.Fatalf("节流期内不应外发且无速率: should=%v done=%d speed=%v", should, tr.BytesDone, tr.SpeedBPS)
	}

	// 过节流点:外发 + 窗口差商挂上速率(窗口首尾 = 50ms/100B → 1s/300B,
	// 差商 = 200B / 0.95s ≈ 210.53)
	m.mu.Lock()
	should = m.applyProgressLocked(tr, 300, t0.Add(time.Second))
	m.mu.Unlock()
	if !should || math.Abs(tr.SpeedBPS-200/0.95) > 0.01 {
		t.Fatalf("过节流点应外发且速率≈210.53: should=%v speed=%v", should, tr.SpeedBPS)
	}
}
