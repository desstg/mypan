package ltx

import (
	"testing"
	"time"
)

// TestParseRetryAfter 钉住限流响应里 retry_after 的解析。
//
// 这段是从一次真实事故倒推出来的（2026-12-03）：群晖库 14318 部，后台扫全库
// 时一轮接一轮无间隔地打，站点回「请求过于频繁，请一分钟后再试」并给了
// retry_after=60，而代码不理会它继续打 —— 最终把 trawl 拖到 OOM，
// 用户点「测试连接」直接 504。
//
// 所以这个解析必须稳：解析失败会退化成「5 分钟兜底」，能接受；
// 但**解析错了（比如把 60 读成 6）会让等待变短，等于没修**。
func TestParseRetryAfter(t *testing.T) {
	cases := []struct {
		name string
		body string
		want time.Duration
	}{
		{
			name: "站点的原始响应（藏在 body 字符串里）",
			body: `{"ok":false,"stage":"query","body":"{\"error\":\"请求过于频繁，请一分钟后再试\",\"reason\":\"rate\",\"retry_after\":60}"}`,
			want: 60 * time.Second,
		},
		{
			name: "紧凑写法（没有空格）",
			body: `{"retry_after":120}`,
			want: 120 * time.Second,
		},
		{
			name: "带空格",
			body: `{"retry_after": 30}`,
			want: 30 * time.Second,
		},
		{
			name: "带引号的数字",
			body: `{"retry_after":"45"}`,
			want: 45 * time.Second,
		},
		{
			name: "没有 retry_after 字段",
			body: `{"error":"请求过于频繁","reason":"rate"}`,
			want: 0,
		},
		{
			name: "值不是数字",
			body: `{"retry_after":"later"}`,
			want: 0,
		},
		{
			name: "超大值（异常响应，不予采信）",
			body: `{"retry_after":99999}`,
			want: 0,
		},
		{
			name: "零与负数",
			body: `{"retry_after":0}`,
			want: 0,
		},
		{
			name: "空字符串",
			body: "",
			want: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseRetryAfter(tc.body); got != tc.want {
				t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}

// TestErrRateLimitedMessage 确认错误文案里带上了等待时长（日志要看）。
func TestErrRateLimitedMessage(t *testing.T) {
	if got := (&ErrRateLimited{RetryAfter: 60 * time.Second}).Error(); got == "" {
		t.Fatal("Error() 不该为空")
	} else if !contains(got, "60s") && !contains(got, "1m0s") {
		t.Errorf("Error() 应当带上等待时长，got %q", got)
	}
	if got := (&ErrRateLimited{}).Error(); got == "" {
		t.Fatal("没有 RetryAfter 时 Error() 也不该为空")
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
