package javdb

import (
	"errors"
	"net/http"
	"testing"
)

// TestMirrorCandidates 钉住「官网镜像换域」时试哪些地址。
//
// 官网按 580 → 581 → 582 递增换域名（实测 580 页面里已经写着 581）。
// 这里只试 ±1/±2：再多就是在猜域名了，而且每多试一次就多打一次外站。
func TestMirrorCandidates(t *testing.T) {
	got := mirrorCandidates("https://javdb580.com/rankings/movies?p=daily&t=censored")
	want := []string{
		"https://javdb581.com/rankings/movies?p=daily&t=censored",
		"https://javdb579.com/rankings/movies?p=daily&t=censored",
		"https://javdb582.com/rankings/movies?p=daily&t=censored",
		"https://javdb578.com/rankings/movies?p=daily&t=censored",
	}
	if len(got) != len(want) {
		t.Fatalf("候选数 = %d, want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("候选[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	// 非这一族的域名没有候选：别去猜 javdb.com / javbus.com 的近邻。
	for _, u := range []string{
		"https://javbus.com/abc",
		"https://www.javdb.com/abc",
		"https://example.com/x",
		"not-a-url",
		"",
	} {
		if c := mirrorCandidates(u); len(c) != 0 {
			t.Errorf("%q 不该产生候选，got %v", u, c)
		}
	}
	// 边界：580 的 -2 会到 578，1 的 -1/-2 必须被跳过（不能出现 javdb-1.com）。
	c1 := mirrorCandidates("https://javdb1.com/x")
	for _, c := range c1 {
		if c == "https://javdb-1.com/x" || c == "https://javdb0.com/x" {
			t.Errorf("非法候选: %s", c)
		}
	}
}

// TestSiteOutage 钉住「什么错误才值得换镜像」。
//
// 换镜像只对「这个通道不可用」有意义；403/404 是上游对这个内容的表态，
// 换个域名还是同一份数据，白打一次。
func TestSiteOutage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"网络错误", errors.New("网络错误: dial tcp: i/o timeout"), true},
		{"5xx", &APIError{Status: http.StatusBadGateway, Message: "bad gateway"}, true},
		{"503", &APIError{Status: http.StatusServiceUnavailable}, true},
		{"403", &APIError{Status: http.StatusForbidden}, false},
		{"404", &APIError{Status: http.StatusNotFound}, false},
		{"302（登录墙）", &APIError{Status: http.StatusFound}, false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := siteOutage(c.err); got != c.want {
			t.Errorf("%s: siteOutage = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestWithMirrorFallbackUsesSibling 钉住兜底真的会换到隔壁域名，且只在通道级失败时换。
func TestWithMirrorFallbackUsesSibling(t *testing.T) {
	var tried []string
	// 580 挂、581 通 —— 典型的「镜像换了一个」。
	fetch := func(u string) (string, error) {
		tried = append(tried, u)
		if len(tried) == 1 {
			return "", errors.New("网络错误: dial tcp: lookup javdb580.com: no such host")
		}
		return "ok:" + u, nil
	}
	c := &Client{}
	got, err := withMirrorFallback(t.Context(), c, "https://javdb580.com/search?q=a", fetch)
	if err != nil {
		t.Fatalf("应当靠镜像兜底成功: %v", err)
	}
	if got != "ok:https://javdb581.com/search?q=a" {
		t.Errorf("兜底结果 = %q", got)
	}
	if len(tried) != 2 {
		t.Errorf("应当只多试一个地址，tried=%v", tried)
	}

	// 403 不换镜像：那是内容层面的拒绝。
	tried = nil
	fetch403 := func(u string) (string, error) {
		tried = append(tried, u)
		return "", &APIError{Status: http.StatusForbidden, Message: "被挡"}
	}
	if _, err := withMirrorFallback(t.Context(), c, "https://javdb580.com/x", fetch403); err == nil {
		t.Fatal("应当报错")
	}
	if len(tried) != 1 {
		t.Errorf("403 不该换镜像，tried=%v", tried)
	}
}
