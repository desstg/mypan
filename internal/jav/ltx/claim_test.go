package ltx

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func newClaimTestClient(t *testing.T, f *fakeTrawl) *Client {
	t.Helper()
	tr := newFakeTrawl(t, f)
	tr.ready = true
	return &Client{trawl: tr}
}

func TestItemClaimableResourcesAndInlineLinks(t *testing.T) {
	it := Item{
		Code: "WAAA-215",
		Resources: []Resource{
			{ID: "res:ready", Name: "WAAA-215", Type: "magnet", Size: 100, AddedAt: 123},
			{ID: "res:pending", Name: "pending", Type: "ed2k", Pending: true},
			{Link: "magnet:?xt=urn:btih:abcdef&dn=inline", Type: "magnet"},
			{ID: "res:ready", Name: "dup", Type: "magnet"},
		},
	}
	cl := it.ClaimableResources()
	if len(cl) != 1 || cl[0].ID != "res:ready" {
		t.Fatalf("只应返回未 pending、无内联 link 且去重的资源，实际: %+v", cl)
	}
	// 旧版内联链接仍可直接展开；新 schema 的空 link 不会产生空 URI。
	links := it.Links()
	if len(links) != 1 || !strings.HasPrefix(links[0].URI, "magnet:") || links[0].Name != "inline" {
		t.Fatalf("内联链接展开不对: %+v", links)
	}
}

func TestLinksFallsBackToResourceName(t *testing.T) {
	it := Item{Code: "X-1", Resources: []Resource{{Link: "magnet:?xt=urn:btih:abc", Name: "fallback-name.mp4", Type: "magnet"}}}
	links := it.Links()
	if len(links) != 1 || links[0].Name != "fallback-name.mp4" {
		t.Fatalf("magnet 无 dn 时应用资源名兜底: %+v", links)
	}
}

func TestClaimLinksParsesResults(t *testing.T) {
	f := &fakeTrawl{claimValue: `{"ok":true,"status":200,"data":{"results":[{"code":"WAAA-215","resourceId":"res:1","link":"magnet:?xt=urn:btih:abcdef&dn=WAAA-215"}],"newlyClaimed":["WAAA-215"],"releaseToken":"tok123","quota":{"tier":0,"used":1,"limit":60,"remaining":59,"requested":1,"day":"2026-12-30","resetAt":1798646400000}}}`}
	c := newClaimTestClient(t, f)
	res, err := c.ClaimLinks(context.Background(), []ClaimItem{{Code: "WAAA-215", ResourceID: "res:1"}})
	if err != nil {
		t.Fatalf("ClaimLinks 失败: %v", err)
	}
	if f.claimCalls != 1 {
		t.Fatalf("claim 调用次数 = %d，应为 1", f.claimCalls)
	}
	if res.Status != 200 || len(res.Results) != 1 || res.Results[0].Link != "magnet:?xt=urn:btih:abcdef&dn=WAAA-215" || res.Results[0].ResourceID != "res:1" {
		t.Fatalf("领取结果解析不对: %+v", res)
	}
	if len(res.NewlyClaimed) != 1 || res.NewlyClaimed[0] != "WAAA-215" || res.ReleaseToken != "tok123" {
		t.Fatalf("newlyClaimed/releaseToken 解析不对: %+v", res)
	}
	if res.Quota == nil || res.Quota.Used != 1 || res.Quota.Remaining != 59 || res.Quota.Limit != 60 || res.Quota.ResetAt != 1798646400000 {
		t.Fatalf("quota 解析不对: %+v", res.Quota)
	}
}

func TestClaimLinksReturnsQuotaErrorOn429(t *testing.T) {
	f := &fakeTrawl{claimValue: `{"ok":true,"status":429,"data":{"error":"今日领取次数已用完","reason":"dailyQuotaExceeded","quota":{"tier":0,"used":60,"limit":60,"remaining":0,"requested":1,"day":"2026-12-30","resetAt":1798646400000}}}`}
	c := newClaimTestClient(t, f)
	res, err := c.ClaimLinks(context.Background(), []ClaimItem{{Code: "WAAA-215", ResourceID: "res:1"}})
	if err == nil {
		t.Fatal("429 应返回配额错误")
	}
	var q *ErrClaimQuota
	if !errors.As(err, &q) {
		t.Fatalf("应是 *ErrClaimQuota，实际: %v", err)
	}
	if q.Quota == nil || q.Quota.Used != 60 || q.Quota.Limit != 60 || q.Quota.ResetAt != 1798646400000 {
		t.Fatalf("配额详情不对: %+v", q.Quota)
	}
	if !strings.Contains(err.Error(), "60/60") || !strings.Contains(err.Error(), "重置时间") {
		t.Fatalf("错误信息应包含用量与重置时间: %v", err)
	}
	if res.Status != 429 || res.Reason != "dailyQuotaExceeded" {
		t.Fatalf("应带回原始响应: %+v", res)
	}
}

func TestClaimLinksSurfacesProtocolFailure(t *testing.T) {
	f := &fakeTrawl{claimValue: `{"ok":false,"stage":"session","status":403,"body":"{\"reason\":\"verify\"}"}`}
	c := newClaimTestClient(t, f)
	_, err := c.ClaimLinks(context.Background(), []ClaimItem{{Code: "WAAA-215", ResourceID: "res:1"}})
	if err == nil || !strings.Contains(err.Error(), "领取链接失败（session）") {
		t.Fatalf("协议失败应带阶段信息，实际: %v", err)
	}
}

func TestClaimLinksEmptyItemsNoRequest(t *testing.T) {
	f := &fakeTrawl{}
	c := newClaimTestClient(t, f)
	res, err := c.ClaimLinks(context.Background(), nil)
	if err != nil || len(res.Results) != 0 || f.claimCalls != 0 {
		t.Fatalf("空请求不应调用 trawl: res=%+v err=%v calls=%d", res, err, f.claimCalls)
	}
}
