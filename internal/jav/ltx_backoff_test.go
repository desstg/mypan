package jav

import (
	"testing"
	"time"
)

// TestLTXBackoffEscalates 连续失败时退避阶梯必须递增，且有上限。
//
// 这条是从一次真实隐患倒推的（2026-12-03）：原来是「失败 → 固定等 2 分钟 →
// 重试同一批」。trawl 或网络挂一整晚的话，等于整晚每 2 分钟打一次，
// 日志刷满、CPU 空转，而且**永远不会自己停下来**。
//
// 阶梯：2 分钟 → 5 → 10 → 30（封顶）。恢复后第一次成功就归零。
func TestLTXBackoffEscalates(t *testing.T) {
	s := &Service{}

	want := []time.Duration{
		2 * time.Minute,
		5 * time.Minute,
		10 * time.Minute,
		30 * time.Minute, // 封顶
		30 * time.Minute, // 继续失败不再增长
	}
	for i, exp := range want {
		got := s.ltxBackoffWait()
		if got != exp {
			t.Fatalf("第 %d 次失败：退避 = %v, want %v", i+1, got, exp)
		}
	}

	// 成功一次应当把阶梯归零。
	s.markLTXSuccess()
	if got := s.ltxBackoffWait(); got != 2*time.Minute {
		t.Errorf("成功归零后应回到 2 分钟，got %v", got)
	}
}

// TestLTXFailureLogOnlyOnce 连续失败期间日志只打一条。
//
// 不这么做的后果：一晚上每 2 分钟一条完全相同的告警，日志能涨到几十兆，
// 而且真正有用的信息（第一次失败的原因）被淹没。
func TestLTXFailureLogOnlyOnce(t *testing.T) {
	s := &Service{}
	if !s.markLTXFailureLog() {
		t.Fatal("第一次失败应当打日志")
	}
	for i := 0; i < 5; i++ {
		if s.markLTXFailureLog() {
			t.Fatalf("第 %d 次重复失败不该再打日志", i+2)
		}
	}
	// 成功后应当恢复「下次失败还要打」。
	s.markLTXSuccess()
	if !s.markLTXFailureLog() {
		t.Error("成功之后再失败，应当重新打日志")
	}
}

// TestEnqueueRejectedWithoutTrawl 没配 trawl 时不该入队。
//
// 队列只有 ltxWarmLoop 消费，而它在 !ltxEnabled() 时整段跳过 ——
// 没配地址时排进去的东西永远不会被处理，只会堆到 256 条上限。
// 配置好之后还会一次性涌出一大批陈旧查询。
func TestEnqueueRejectedWithoutTrawl(t *testing.T) {
	s := &Service{} // settings 为 nil → ltxClient 返回 errNotReady → ltxEnabled 为 false
	s.enqueueLTXFetch("SSIS-001", "SSIS")

	s.ltxQueueMu.Lock()
	n := len(s.ltxQueue)
	s.ltxQueueMu.Unlock()
	if n != 0 {
		t.Errorf("没配 trawl 时不该入队，队列里有 %d 条", n)
	}
}
