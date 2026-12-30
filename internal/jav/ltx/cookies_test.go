package ltx

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCookieExport(t *testing.T, cookies []map[string]any) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ltx_cookies.json")
	raw, err := json.Marshal(map[string]any{"cookies": cookies})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadCookiesForTrawlMissingFileFallsBack(t *testing.T) {
	cookies, found, err := loadCookiesForTrawl("", time.Now())
	if err != nil || found || len(cookies) != 0 {
		t.Fatalf("空路径应退回自动过盾: cookies=%v found=%v err=%v", cookies, found, err)
	}
	cookies, found, err = loadCookiesForTrawl(filepath.Join(t.TempDir(), "nope.json"), time.Now())
	if err != nil || found || len(cookies) != 0 {
		t.Fatalf("文件不存在应退回自动过盾: cookies=%v found=%v err=%v", cookies, found, err)
	}
}

// Edge 扩展导出的是 chrome.cookies.getAll 的原始形状（expirationDate 等）。
// 加载时应转换成 trawl 的 expires 字段，过滤过期项，并给缺省的 domain/path 兜底。
func TestLoadCookiesForTrawlConvertsAndFiltersExpired(t *testing.T) {
	now := time.Unix(1798593854, 0)
	passExp := float64(now.Add(5 * 24 * time.Hour).Unix())
	expired := float64(now.Add(-time.Hour).Unix())
	p := writeCookieExport(t, []map[string]any{
		{"name": "ltx_pass", "value": "pass-value", "domain": "ltxlib.dpdns.org", "path": "/", "secure": true, "httpOnly": true, "expirationDate": passExp},
		{"name": "ltx_crypto", "value": "stale", "domain": "ltxlib.dpdns.org", "path": "/api", "expirationDate": expired},
		{"name": "empty", "value": "", "expirationDate": passExp},
	})
	cookies, found, err := loadCookiesForTrawl(p, now)
	if err != nil || !found {
		t.Fatalf("应成功加载: found=%v err=%v", found, err)
	}
	if len(cookies) != 1 {
		t.Fatalf("应只剩 1 个未过期 cookie，实际 %d: %+v", len(cookies), cookies)
	}
	c := cookies[0]
	if c.Name != "ltx_pass" || c.Value != "pass-value" || c.Domain != "ltxlib.dpdns.org" || c.Path != "/" || !c.Secure || !c.HTTPOnly || c.Expires != passExp {
		t.Fatalf("转换结果不对: %+v", c)
	}
	raw, _ := json.Marshal(c)
	if !strings.Contains(string(raw), `"expires":`) || strings.Contains(string(raw), "expirationDate") {
		t.Fatalf("发给 trawl 的字段名应为 expires: %s", raw)
	}
}

func TestLoadCookiesForTrawlRejectsMissingOrExpiredPass(t *testing.T) {
	now := time.Unix(1798593854, 0)
	future := float64(now.Add(time.Hour).Unix())
	past := float64(now.Add(-time.Minute).Unix())
	cases := []struct {
		name    string
		cookies []map[string]any
	}{
		{"only_crypto", []map[string]any{{"name": "ltx_crypto", "value": "x", "expirationDate": future}}},
		{"expired_pass", []map[string]any{{"name": "ltx_pass", "value": "x", "expirationDate": past}}},
		{"empty", []map[string]any{}},
	}
	for _, tc := range cases {
		p := writeCookieExport(t, tc.cookies)
		_, found, err := loadCookiesForTrawl(p, now)
		if !found || err == nil || !errors.Is(err, ErrNeedVerify) {
			t.Fatalf("%s: 应返回包裹 ErrNeedVerify 的错误, found=%v err=%v", tc.name, found, err)
		}
		if !strings.Contains(err.Error(), "ltx_pass") {
			t.Fatalf("%s: 错误信息应指出 ltx_pass: %v", tc.name, err)
		}
	}
}

func TestLoadCookiesForTrawlRejectsMalformedFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, found, err := loadCookiesForTrawl(p, time.Now())
	if !found || err == nil {
		t.Fatalf("损坏文件应报错: found=%v err=%v", found, err)
	}
	if errors.Is(err, ErrNeedVerify) {
		t.Fatalf("解析错误不应被当成 cookie 过期: %v", err)
	}
}

// 有可用 cookie 文件时，ensure 必须把它随 /scrape 的 cookies 参数导入 trawl 会话；
// 站点验证通过后页面直接 ready，全程不再触发 Turnstile 解验证码。
func TestEnsureImportsVerificationCookies(t *testing.T) {
	f := &fakeTrawl{states: []trawlPageState{
		{Ready: true, Text: "export Jasna-LTX Library"},
	}}
	c := newFakeTrawl(t, f)
	exp := float64(time.Now().Add(24 * time.Hour).Unix())
	c.cookieFile = writeCookieExport(t, []map[string]any{
		{"name": "ltx_pass", "value": "pass-value", "domain": "ltxlib.dpdns.org", "path": "/", "secure": true, "httpOnly": true, "expirationDate": exp},
		{"name": "ltx_crypto", "value": "crypto-value", "domain": "ltxlib.dpdns.org", "path": "/api", "secure": true, "httpOnly": true, "expirationDate": exp},
	})

	if err := c.ensure(); err != nil {
		t.Fatalf("ensure 失败: %v", err)
	}
	if !c.ready {
		t.Fatal("导入 cookie 后应就绪")
	}
	if len(f.scrapeCookies) != 2 {
		t.Fatalf("scrape 应携带 2 个导入 cookie，实际 %d: %+v", len(f.scrapeCookies), f.scrapeCookies)
	}
	got := map[string]string{}
	for _, ck := range f.scrapeCookies {
		got[ck.Name] = ck.Value
	}
	if got["ltx_pass"] != "pass-value" || got["ltx_crypto"] != "crypto-value" {
		t.Fatalf("导入 cookie 值不对: %+v", f.scrapeCookies)
	}
	if f.scrapes != 1 || f.solveCalls != 0 || f.gateClicks != 1 {
		t.Fatalf("流程不对: scrapes=%d solve=%d gate=%d", f.scrapes, f.solveCalls, f.gateClicks)
	}
}

// cookie 文件存在但 ltx_pass 已过期：在发 scrape 之前就给出明确错误，不再傻等 Turnstile。
func TestEnsureFailsFastOnExpiredCookieFile(t *testing.T) {
	f := &fakeTrawl{states: []trawlPageState{{Ready: true}}}
	c := newFakeTrawl(t, f)
	c.cookieFile = writeCookieExport(t, []map[string]any{
		{"name": "ltx_pass", "value": "old", "domain": "ltxlib.dpdns.org", "path": "/", "expirationDate": float64(time.Now().Add(-time.Minute).Unix())},
	})
	err := c.ensure()
	if err == nil || !errors.Is(err, ErrNeedVerify) || !strings.Contains(err.Error(), "ltx_pass") {
		t.Fatalf("应返回明确的 ltx_pass 过期错误，实际: %v", err)
	}
	if f.scrapes != 0 {
		t.Fatalf("过期 cookie 不应再发 scrape，实际 %d 次", f.scrapes)
	}
	if c.ready {
		t.Fatal("失败后 ready 应为 false")
	}
}
