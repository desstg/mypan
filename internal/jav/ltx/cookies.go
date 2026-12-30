package ltx

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Cookie 是导入 trawl 会话的站点凭证（字段名对应 trawl native /scrape 的 cookies 数组）。
//
// 背景（2026-12-30 实测）：LTX 站点的 Turnstile 对自动化浏览器（trawl 的 Camoufox、
// Playwright 接管的 Edge/Chromium）会返回 600010 并拒绝签发 token，但真人正常浏览器
// 可以一次通过。通过后站点下发两个 HttpOnly cookie：
//
//	ltx_pass   path=/     —— 人机验证通行证（短期，约 5 天；服务端只认它）
//	ltx_crypto path=/api  —— 调用 /api/crypto/session 后由服务端自动重发的长凭证
//
// 实测只带 ltx_pass 导入 trawl，再调一次接口，站点就会下发新的 ltx_crypto，
// 目录查询（Items）立即正常。因此这里读取正常浏览器导出的 cookie 文件并交给
// trawl 的 cookies 导入参数，绕开对自动化浏览器必败的动态 Turnstile。
type Cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain,omitempty"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	HTTPOnly bool    `json:"httpOnly,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
}

// ltxPassCookie 是真正决定能否通过人机验证的 cookie 名。
const ltxPassCookie = "ltx_pass"

// edgeCookieExport 是浏览器扩展（chrome.cookies.getAll）导出的原始 JSON 形状。
// 每个元素比 Cookie 多出 expirationDate 等字段，json 解码时自动忽略未知字段。
type edgeCookieExport struct {
	Cookies []struct {
		Name           string  `json:"name"`
		Value          string  `json:"value"`
		Domain         string  `json:"domain"`
		Path           string  `json:"path"`
		Secure         bool    `json:"secure"`
		HTTPOnly       bool    `json:"httpOnly"`
		ExpirationDate float64 `json:"expirationDate"`
	} `json:"cookies"`
}

// loadCookiesForTrawl 读取 cookie 文件并转换成 trawl 的 cookies 数组。
//
// 返回 found=false 表示没有配置或文件不存在（退回原来的 Turnstile 流程）；
// 文件存在但损坏、或里面没有未过期的 ltx_pass 时返回包裹 ErrNeedVerify 的错误，
// 让日志直接说明「cookie 过期，需要用正常浏览器重新打开站点刷新」。
func loadCookiesForTrawl(path string, now time.Time) (cookies []Cookie, found bool, err error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, false, nil
	}
	raw, rerr := os.ReadFile(path)
	if errors.Is(rerr, os.ErrNotExist) {
		return nil, false, nil
	}
	if rerr != nil {
		return nil, true, fmt.Errorf("读取 LTX 验证 cookie 文件失败（%s）: %w", path, rerr)
	}
	var exp edgeCookieExport
	if jerr := json.Unmarshal(raw, &exp); jerr != nil {
		return nil, true, fmt.Errorf("解析 LTX 验证 cookie 文件失败（%s）: %w", path, jerr)
	}
	nowUnix := float64(now.Unix())
	hasPass := false
	for _, c := range exp.Cookies {
		if strings.TrimSpace(c.Name) == "" || c.Value == "" {
			continue
		}
		if c.ExpirationDate > 0 && c.ExpirationDate <= nowUnix {
			continue
		}
		domain := strings.TrimSpace(c.Domain)
		if domain == "" {
			domain = "ltxlib.dpdns.org"
		}
		cpath := strings.TrimSpace(c.Path)
		if cpath == "" {
			cpath = "/"
		}
		if c.Name == ltxPassCookie {
			hasPass = true
		}
		cookies = append(cookies, Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   domain,
			Path:     cpath,
			Secure:   c.Secure,
			HTTPOnly: c.HTTPOnly,
			Expires:  c.ExpirationDate,
		})
	}
	if !hasPass {
		return nil, true, fmt.Errorf("%w（LTX 验证 cookie 文件 %s 里没有可用的 ltx_pass：请在正常浏览器重新打开站点刷新后重新导出）", ErrNeedVerify, path)
	}
	return cookies, true, nil
}
