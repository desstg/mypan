package jav

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"litepan/internal/domain"
	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// imageWarnMu / imageWarned 是 warnImageOnce 的去重表。
var (
	imageWarnMu sync.Mutex
	imageWarned = map[string]struct{}{}
)

// 图片代理。
//
// 为什么必须有它，而不是让浏览器直接 src 上游地址 —— 两个原因，缺一个都显示不出来：
//
//  1. **图片是 XOR 混淆过的。** JAVDB 的封面 CDN（tp.spfcas.com）把路径里带
//     `/rhe951l4q/` 的图整体异或了一遍：第 1 个字节是密钥，其余字节逐个异或它。
//     直接显示会得到一张花屏。
//  2. **Content-Type 是 binary/octet-stream。** 上游 CDN 不给正确的图片类型，
//     浏览器拿到 octet-stream 不会当图片渲染（实测：同一个 URL 直接请求返回
//     200、366KB，但类型是 octet-stream）。
//
// 所以这里按 URL 扩展名自己定 Content-Type，**不信任上游**。
//
// 抓取走**直连**：实测 tp.spfcas.com 直连 0.4 秒就拿到 366KB，
// 图片 CDN 没有被墙，绕代理反而更慢。
const (
	imgMaxBytes    = 12 << 20
	imgCacheMaxAge = 86400
	imgUA          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/122.0 Safari/537.36"
)

// scrambledMarker 是混淆图的路径标记。
const scrambledMarker = "/rhe951l4q/"

// allowedImageHosts 是允许代理的图片域名。
//
// 白名单而不是「谁都能传 url 进来」：这个端点是带管理员会话的，
// 不设限的话它就成了一个「用服务器身份去打任意地址」的 SSRF 跳板 ——
// 内网地址、云元数据端点都能被打。
var allowedImageHosts = map[string]struct{}{
	"tp.spfcas.com":    {},
	"c0.jdbstatic.com": {},
	// tp.mllsh.com 是上游 2026-12 起换用的**新**封面 CDN：同一批影片的
	// cover_url / thumb_url 已经指向它（实测 Top250 与本地库里都有，占样本 2/3）。
	// 没加白名单的表现是接口直接 403「不允许代理该域名」，而卡片就是一片空白 ——
	// 2026-12-06 的「很多卡片图片显示不了」就是这一条。
	"tp.mllsh.com":    {},
	"javdb.com":       {},
	"www.javdb.com":   {},
	"avdb.com":        {},
	"javbus.com":      {},
	"www.javbus.com":  {},
	"pics.javbus.com": {},
	// pics.dmm.co.jp 是 avbase 给演员头像用的那个图床（`mono/actjpgs/*.jpg`）。
	// 本机直连不通，与 JAVDB 那两个 CDN 一样要经后端；见 javwall_actor_profile.go。
	"pics.dmm.co.jp": {},
	// 维基的图床：演员资料层的**高清人像**（960 宽）来自这里，比 JAVDB 的
	// 300×300、dmm 的 90×122 大一个量级。⚠️ 这两个域名对 `Go-http-client`
	// 直接 403，必须带浏览器 UA —— FetchImage 用的正是那个 UA。
	//
	// `thumb.` 那个只在理论上需要：资料层解析时已经把域名换成 `upload.`
	// （`thumb.` 在本机直连会挂死 20 秒，见 strmscrape.stripWikiQuery）。
	"upload.wikimedia.org": {},
	"thumb.wikimedia.org":  {},
}

// imageAllowedHost 判断域名是否在白名单里。
//
// 除了精确匹配还放行这几个后缀：CDN 会按地域/负载分到 c0/c1/c2 之类的子域，
// 逐个列枚举不过来。后缀匹配限定在自家域名下，不会误放行 `evil-jdbstatic.com`。
func imageAllowedHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	if _, ok := allowedImageHosts[host]; ok {
		return true
	}
	for _, suffix := range []string{".jdbstatic.com", ".spfcas.com", ".mllsh.com", ".javbus.com", ".javdb.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// FetchImage 代理并解码一张上游图片。
func (s *Service) FetchImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, "", domain.Errorf(domain.CodeValidation, "缺少图片地址")
	}
	// 安全网：把官网清单页那种封面的 CDN 域名换成取得到的那个。
	//
	// 新抓的数据在解析时就换过了（javdb.NormalizeListCover），但**已经落库的那些**
	// 还带着旧域名（`c0.jdbstatic.com`，本机连接会被重置）。在这一层再换一次，
	// 它们当场就能显示，不用等用户重新打开一次那个清单。
	rawURL = javdb.NormalizeListCover(rawURL)

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", domain.Errorf(domain.CodeValidation, "图片地址无效")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, "", domain.Errorf(domain.CodeValidation, "图片地址必须是 http/https")
	}
	if !imageAllowedHost(parsed.Hostname()) {
		// 这里必须留一条**日志**。白名单是手工列域名，而上游换 CDN 是常态
		// （2026-12 就把封面挪到了 tp.mllsh.com）：当时接口只回 403、
		// 界面上是一片空白，服务端日志里**一个字都没有**，只能靠人翻代码去找。
		s.warnImageOnce("host|"+parsed.Hostname(), "jav image host not allowed",
			"host", parsed.Hostname(), "url", rawURL)
		return nil, "", domain.Errorf(domain.CodePermissionDenied, "不允许代理该域名：%s", parsed.Hostname())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", upstreamErr(err)
	}
	req.Header.Set("User-Agent", imgUA)
	// Referer 按站点给：两家 CDN 都有防盗链，给错了会拿到 403 或者一张占位图。
	// 而占位图同样是 200 + 图片类型 —— 不报错，只是显示成别人的图，很难发现。
	switch {
	case strings.Contains(parsed.Hostname(), "javbus"):
		req.Header.Set("Referer", "https://www.javbus.com/")
	case strings.Contains(parsed.Hostname(), "dmm"):
		// dmm 实测不校验 Referer，但给自家站更稳妥。
		req.Header.Set("Referer", "https://www.dmm.co.jp/")
	default:
		req.Header.Set("Referer", "https://javdb.com/")
	}

	resp, err := s.imageClient.Do(req)
	if err != nil {
		// 直连不通时**再走一次代理**。
		//
		// 为什么要有这一层：`imageClient` 是直连的（封面的 CDN 直连更快），
		// 但白名单里现在还有 `pics.dmm.co.jp`（avbase 的演员头像）—— 那个域名
		// 在本机直连必超时，只有经代理才通。不让它走代理的话，演员头像永远
		// 是一张占位图，而日志里只有一行「网络错误」，很难想到是「这台机器直连
		// 打不通这个域名」。
		if alt := s.proxiedImageClient(); alt != nil {
			req2 := req.Clone(req.Context())
			resp, err = alt.Do(req2)
		}
		if err != nil {
			return nil, "", upstreamErr(err)
		}
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		// 主 CDN 挂了就换同族的另一个（spfcas ↔ mllsh）。
		//
		// 上游 2026-12 把封面挪到了 tp.mllsh.com，但**已有的库数据里两种域名都有**，
		// 将来只会慢慢混得更多。写死一个「当前正确的域名」迟早再坏一次 ——
		// 两个都试，谁通用谁。
		if data, ctype, ok := s.tryAlternateImageHost(ctx, rawURL, parsed); ok {
			return data, ctype, nil
		}
		s.warnImageOnce("status|"+parsed.Hostname()+"|"+strconv.Itoa(resp.StatusCode),
			"jav image upstream failed",
			"host", parsed.Hostname(), "status", resp.StatusCode, "url", rawURL)
		return nil, "", domain.Errorf(domain.CodeDriverError, "上游返回 HTTP %d", resp.StatusCode)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, imgMaxBytes))
	if err != nil {
		return nil, "", upstreamErr(err)
	}

	if strings.Contains(parsed.Path, scrambledMarker) {
		data = decodeScrambled(data)
	}
	return data, imageContentType(parsed.Path), nil
}

// proxiedImageClient 是图片代理的**备用出口**：直连失败后再经代理试一次。
//
// 只看「代理地址填了没有」（`settings.ConfiguredProxyURL`），**不看「启用代理」开关**。
// 理由与那个函数本身的说明一致：取图是锦上添花，失败是**静默**的（界面上就是一张
// 占位图），用户根本不会想到是某个开关没开。而且这条只在直连已经失败之后才走 ——
// 开关关着、直连又能通的场景完全不受影响。
//
// 需要它的是 `pics.dmm.co.jp`（avbase 的演员头像）：本机直连必超时，只有经代理才通。
func (s *Service) proxiedImageClient() *http.Client {
	if s.settings == nil {
		return nil
	}
	proxy := settings.ConfiguredProxyURL(s.settings)
	if proxy == "" {
		return nil
	}
	pu, err := url.Parse(proxy)
	if err != nil {
		return nil
	}
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			Proxy:               http.ProxyURL(pu),
			MaxIdleConns:        8,
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     60 * time.Second,
		},
	}
}

// tryAlternateImageHost 在**主 CDN 失败**时换同族的另一个域名再试一次。
//
// 只在这两个封面域名之间换（`tp.spfcas.com` ↔ `tp.mllsh.com`）：它们是同一份
// 混淆文件的两个出口，路径可以直接搬。别的域名（dmm / wikimedia / javbus）没有
// 等价出口，换了也是 404。
func (s *Service) tryAlternateImageHost(ctx context.Context, rawURL string, parsed *url.URL) ([]byte, string, bool) {
	altHost := ""
	switch parsed.Hostname() {
	case "tp.spfcas.com":
		altHost = "tp.mllsh.com"
	case "tp.mllsh.com":
		altHost = "tp.spfcas.com"
	default:
		return nil, "", false
	}
	altURL := *parsed
	altURL.Host = altHost
	alt := altURL.String()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, alt, nil)
	if err != nil {
		return nil, "", false
	}
	req.Header.Set("User-Agent", imgUA)
	req.Header.Set("Referer", "https://javdb.com/")

	resp, err := s.imageClient.Do(req)
	if err != nil {
		if proxied := s.proxiedImageClient(); proxied != nil {
			if r2, err2 := proxied.Do(req.Clone(ctx)); err2 == nil {
				resp, err = r2, nil
			}
		}
		if err != nil {
			return nil, "", false
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, imgMaxBytes))
	if err != nil || len(data) == 0 {
		return nil, "", false
	}
	if strings.Contains(altURL.Path, scrambledMarker) {
		data = decodeScrambled(data)
	}
	s.warnImageOnce("alt|"+parsed.Hostname(), "jav image host fallback",
		"from", parsed.Hostname(), "to", altHost, "url", rawURL)
	return data, imageContentType(altURL.Path), true
}

// warnImageOnce 对「同一个原因」只打一条日志。
//
// 一页卡片就是几十张图：白名单漏一个域名时，一次刷页会打几十条一模一样的 warn，
// 日志立刻被刷满，反而把别的线索挤掉。去重键取「原因 + 域名(+状态码)」。
func (s *Service) warnImageOnce(key, msg string, args ...any) {
	imageWarnMu.Lock()
	if _, ok := imageWarned[key]; ok {
		imageWarnMu.Unlock()
		return
	}
	if len(imageWarned) < 200 {
		imageWarned[key] = struct{}{}
	}
	imageWarnMu.Unlock()
	s.logWarn(msg, args...)
}

// decodeScrambled 解码 JAVDB 的混淆图片。
//
// 逐字照搬源码的 _decode_scrambled：第 1 个字节是 XOR 密钥，其余字节逐个异或它。
func decodeScrambled(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	key := data[0]
	out := make([]byte, len(data)-1)
	for i, b := range data[1:] {
		out[i] = b ^ key
	}
	return out
}

// imageContentType 按扩展名定 Content-Type。
//
// 不看上游给的（它是 binary/octet-stream），否则浏览器当附件处理、不渲染。
func imageContentType(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/jpeg"
	}
}

// imageCacheAge 是图片响应给浏览器的缓存时长。
func imageCacheAge() time.Duration { return imgCacheMaxAge * time.Second }

// ImageProxyURL 把上游图片地址拼成本地的代理地址。
// 前端用它，别自己拼 —— 转义规则只有一处是对的。
func ImageProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	return "/api/jav/image?url=" + url.QueryEscape(raw)
}
