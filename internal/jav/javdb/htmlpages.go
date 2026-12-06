package javdb

import (
	"context"
	"errors"
	"fmt"
	htmlesc "html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 官网 HTML 匿名通道（2026-12 加）。
//
// # 为什么还要一条 HTML 路
//
// 移动端 API `/api/v1/*` 从 2026-12 起**每一个端点都要 `authorization: Bearer`**：
// 不带就回 `HTTP 200 {"success":0,"action":"JWTVerificationError","message":"請登錄帳號"}`
// —— 连以前匿名可取的 `/v1/rankings` 也一样。而**官网 HTML 页面匿名可读**
// （2026-12-06 实测 `https://javdb581.com`）：
//
//	/rankings/movies?p=daily&t=censored   200，60 张卡片
//	/rankings/movies?p=monthly&t=western  200，60 张卡片
//	/search?q=SSIS-338                    200，20 张卡片
//	/v/<movieID>                          200，39 条磁链
//	/rankings/top                         登录墙（这一档不做，TOP250 仍然必须登录）
//
// 卡片标记与清单页**逐字相同**，所以解析一律复用 `ParseListPage`（见 listpage.go），
// 这里只负责「拼 URL、抓、缓存」三件事 —— 重新写一份正则只会多一处会烂的地方。
//
// # 与清单页共用的一切
//
// 限流（`c.throttle`）、重试次数（`c.retries`）、「先直连、地区封锁才换代理」
// （见 `fetchListPage` 的说明）、地区封锁页识别（`blockedPageError`）、
// 页级缓存（`listPageCached` / `listPageStore` / `listPageCacheTTL`）全部照用。
// 官网是按 IP 与**地区**封人的，这几条不是「顺手的复用」，是必须一致的行为。

// ————————————————————— 抓取 —————————————————————

// maxHTMLBytes 限制一页 HTML 的读取量。
//
// 实测日榜 101KB、详情页 105KB，给 8MB 是防着被灌爆（与 fetchListPageOnce 同一个数）。
const maxHTMLBytes = 8 << 20

// fetchHTMLPage 抓一页官网 HTML，返回**原始 body**。
//
// 三条出口的顺序与 `fetchListPage` 完全一致：**先直连，只在地区封锁或网络错误时
// 才换代理试一次**。反过来的话（先代理）会稳定撞上「因版权限制禁止你所在国家访问」
// 那一页 —— 实测代理出口在国外，直连才是通的那条。
//
// 为什么不硬改 fetchListPageOnce：那个函数抓完就直接 `ParseListPage` 了，
// 而磁链页要用另一套解析。把「抓」与「解」拆开，两边各自干净。
func (c *Client) fetchHTMLPage(ctx context.Context, pageURL string) (string, error) {
	if err := c.throttle(ctx); err != nil {
		return "", err
	}

	body, err := c.fetchHTMLPageOnce(ctx, pageURL, c.direct)
	if err == nil {
		return body, nil
	}
	// 只有「被地区封了」才值得换出口；404 / 403 / 超时换条路是同一个结果。
	if !c.hasProxy || !isRegionBlocked(err) {
		return "", err
	}
	return c.fetchHTMLPageOnce(ctx, pageURL, c.http)
}

// fetchHTMLPageOnce 用指定的那个 http.Client 抓一次。
func (c *Client) fetchHTMLPageOnce(ctx context.Context, pageURL string, hc *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", listPageUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	// 页面里的中文标签（高清 / 字幕 / 版權限制）与地区封锁页的判定都吃这一条。
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	// 302 也是错误，且**必须**是错误：官网对「要登录才给看」的页面就回 302 → /login
	// （/rankings/top 就是这样）。两个 http.Client 都不跟随重定向（见 client.go），
	// 所以这里会如实看到 302 —— 跟下去只会拿到一张登录页并解析出 0 条，
	// 表现成「这个榜单是空的」，真正的原因（没登录）完全看不见。
	if resp.StatusCode != http.StatusOK {
		return "", &APIError{
			Status:  resp.StatusCode,
			Message: fmt.Sprintf("官网页面返回 HTTP %d（该页可能要登录，或站点镜像已换）", resp.StatusCode),
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTMLBytes))
	if err != nil {
		return "", err
	}
	text := string(body)
	// 地区封锁页是 **HTTP 200** 的短页面。不在这儿拦住，它会一路变成
	// 「这个榜单就这些片」的空列表 —— 那是「静默变空」那一族，必须在这一层断掉。
	if berr := blockedPageError(text); berr != nil {
		return "", &regionBlockedError{err: berr}
	}
	return text, nil
}

// fetchHTMLPageWithRetry 抓一页 HTML，重试策略与 EntityPage **同一套**。
//
// 只有 429/5xx/网络错误才退避重试：401/403/404 是上游明确表态，
// 多打几次只会把封锁拖长（实测连抓七八次就会稳定 403）。
//
// 这一层还额外做**同族镜像兜底**：官网镜像会换（javdb580 → 581 → 582），
// 而 `site_base` 是用户手填的、没人会主动去改它。原来域挂掉之后的表现是
// 「榜单/搜索/刮削全空」，日志里只有一行连接错误。现在同一个域名的 ±1/±2
// 会各试一次 —— 只在「这个镜像不可用」时才试，403/404 不试（那是内容层面的拒绝）。
func (c *Client) fetchHTMLPageWithRetry(ctx context.Context, pageURL string) (string, error) {
	return withMirrorFallback(ctx, c, pageURL, func(u string) (string, error) {
		return c.fetchHTMLPageRetryOnce(ctx, u)
	})
}

// fetchHTMLPageRetryOnce 是「同一个地址」上的重试循环（不含镜像兜底）。
func (c *Client) fetchHTMLPageRetryOnce(ctx context.Context, pageURL string) (string, error) {
	attempts := c.retries
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(attempt) * 800 * time.Millisecond):
			}
		}
		body, err := c.fetchHTMLPage(ctx, pageURL)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if ae, ok := err.(*APIError); ok && !retryableListStatus(ae.Status) {
			return "", err
		}
	}
	return "", lastErr
}

// withMirrorFallback 在「当前镜像不可用」时换同族镜像重试。
//
// 泛型函数而不是方法：两个调用点的返回值不同（HTML 字符串 / 影片切片+总数）。
func withMirrorFallback[T any](ctx context.Context, c *Client, pageURL string, fetchOne func(string) (T, error)) (T, error) {
	value, err := fetchOne(pageURL)
	if err == nil || !siteOutage(err) {
		return value, err
	}
	for _, alt := range mirrorCandidates(pageURL) {
		if ctx.Err() != nil {
			break
		}
		got, aerr := fetchOne(alt)
		if aerr == nil {
			c.warnMirror(pageURL, alt)
			return got, nil
		}
	}
	return value, err
}

// siteOutage 判断这个错误是不是「这个镜像/这条通道不可用了」。
//
// 只有这种情况值得换镜像：网络层失败（DNS 不通、连接被重置、超时）与 5xx。
// 403/404 是上游对**这个内容**的表态，换个镜像还是同一份数据。
func siteOutage(err error) bool {
	if err == nil {
		return false
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status >= 500
	}
	// 非 APIError：网络层错误（含 regionBlockedError 之外的连接失败）。
	return true
}

// reMirrorHost 从官网地址里抠出「javdb<数字>.com」这一族的编号。
var reMirrorHost = regexp.MustCompile(`^javdb(\d+)\.com$`)

// mirrorCandidates 返回同族镜像的候选地址（不含原地址本身）。
//
// 只处理 `javdb<数字>.com` 这一族：官网会按 580 → 581 → 582 递增换域名，
// 逐个试 ±1、±2 已经够覆盖「换了一两个」的常见情况；再多就是在猜了。
func mirrorCandidates(pageURL string) []string {
	u, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	m := reMirrorHost.FindStringSubmatch(strings.ToLower(u.Hostname()))
	if m == nil {
		return nil
	}
	var n int
	if _, err := fmt.Sscanf(m[1], "%d", &n); err != nil {
		return nil
	}
	out := make([]string, 0, 4)
	for _, d := range []int{1, -1, 2, -2} {
		cand := n + d
		if cand <= 0 {
			continue
		}
		alt := *u
		alt.Host = fmt.Sprintf("javdb%d.com", cand)
		if u.Port() != "" {
			alt.Host = alt.Host + ":" + u.Port()
		}
		out = append(out, alt.String())
	}
	return out
}

// warnMirror 记录一次「换了镜像才拿到数据」，按域名去重。
//
// 这条日志的实际用途：提醒运维去把设置里的官网地址改掉，否则每次都要多打一次废请求。
func (c *Client) warnMirror(from, to string) {
	c.mirrorMu.Lock()
	if c.mirrorWarned == nil {
		c.mirrorWarned = map[string]struct{}{}
	}
	if _, ok := c.mirrorWarned[from]; ok {
		c.mirrorMu.Unlock()
		return
	}
	if len(c.mirrorWarned) < 20 {
		c.mirrorWarned[from] = struct{}{}
	}
	c.mirrorMu.Unlock()
	if c.onMirrorFallback != nil {
		c.onMirrorFallback(from, to)
	}
}

// siteScope 是当前官网地址的规范形态（无尾部 `/`，空则 defaultSiteBase）。
//
// 两个用途：拼 URL，以及给缓存键带上「这是哪个镜像站点」。后者是必须的 ——
// 磁链页缓存是包级的（见 magnetPageCache），不同镜像的同一部片不该共用一份。
func (c *Client) siteScope() string {
	base := strings.TrimRight(strings.TrimSpace(c.siteBase), "/")
	if base == "" {
		base = defaultSiteBase
	}
	return base
}

// siteURL 把站内路径拼成完整地址。
//
// siteBase 在 New 里已经去过尾部 `/`，但测试与调用方都可能手工改它，
// 所以这里再兜一次（空的时候退回 defaultSiteBase，否则拼出来是 `/rankings/...`
// 这种相对地址，http.NewRequest 直接报错）。
func (c *Client) siteURL(path string) string {
	return c.siteScope() + path
}

// ————————————————————— 榜单 / 搜索 —————————————————————

// 官网排行榜的两个取值域。
//
// 做白名单不只是为了报错好读：这两个值**直接拼进 URL**，不校验等于让调用方
// 往查询串里塞任意内容。顺带一个好处是拼错了立刻有可读错误，
// 而不是拿到一张 200 的空页被当成「这个榜就是空的」。
var (
	rankingPeriods = map[string]bool{"daily": true, "weekly": true, "monthly": true}
	rankingTypes   = map[string]bool{"censored": true, "uncensored": true, "western": true, "fc2": true}
)

// RankingsHTML 抓官网排行榜页（匿名可读；TOP250 不在此列，它要登录）。
//
// period: "daily" / "weekly" / "monthly"（空 → daily）
// contentType: "censored" / "uncensored" / "western" / "fc2"（空 → censored）
//
// URL：`{siteBase}/rankings/movies?p=<period>&t=<contentType>`
// 缓存键：`rank/<period>|<contentType>`
//
// 返回空切片 + nil 表示「这个档今天确实没有片子」—— 实测 weekly + uncensored
// 就是这样（页面 200、一张卡都没有）。那不是失败，上层要能把它和错误分开：
// 上游因此会回落到 API 那条错误，而不会拿一个空榜冒充「榜单是空的」。
func (c *Client) RankingsHTML(ctx context.Context, period, contentType string) ([]Movie, error) {
	period = strings.ToLower(strings.TrimSpace(period))
	if period == "" {
		period = "daily"
	}
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	if contentType == "" {
		contentType = "censored"
	}
	if !rankingPeriods[period] {
		return nil, fmt.Errorf("未知的榜单周期：%s（可用 daily / weekly / monthly）", period)
	}
	if !rankingTypes[contentType] {
		return nil, fmt.Errorf("未知的榜单类型：%s（可用 censored / uncensored / western / fc2）", contentType)
	}

	cacheKey := "rank/" + period + "|" + contentType
	if movies, _, ok := c.listPageCached(cacheKey); ok {
		return movies, nil
	}

	pageURL := c.siteURL("/rankings/movies?p=" + period + "&t=" + contentType)
	body, err := c.fetchHTMLPageWithRetry(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	// 整榜一次给全（实测 60 条），页面上没有「共 N 部」，所以 total 记 0。
	movies, _ := ParseListPage(body)
	c.listPageStore(cacheKey, movies, 0)
	return movies, nil
}

// SearchHTML 抓官网搜索页第 page 页。
//
// URL：`{siteBase}/search?q=<url.QueryEscape(keyword)>&page=<page>`
// 缓存键：`searchhtml/<keyword>|<page>`
//
// 关键词用 QueryEscape 而不是手拼：番号空格（"SSIS 338"）编码成 `SSIS+338`、
// 日文标题里的 `&` `/` 也必须编码 —— 不编码的话半条查询串会被当成别的参数。
//
// 每页 20 条（API 是 60），这是官网搜索页自己的上限，不是我们截的。
// 空页（翻过头）与「这个词真的没有结果」都返回空切片 + nil。
func (c *Client) SearchHTML(ctx context.Context, keyword string, page int) ([]Movie, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("搜索关键词为空")
	}
	if page <= 0 {
		page = 1
	}

	cacheKey := "searchhtml/" + keyword + "|" + strconv.Itoa(page)
	if movies, _, ok := c.listPageCached(cacheKey); ok {
		return movies, nil
	}

	pageURL := c.siteURL("/search?q=" + url.QueryEscape(keyword) + "&page=" + strconv.Itoa(page))
	body, err := c.fetchHTMLPageWithRetry(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	movies, _ := ParseListPage(body)
	// 搜索页没有总数可读，total 记 0（与清单页之外的那四种实体页同一个口径）。
	c.listPageStore(cacheKey, movies, 0)
	return movies, nil
}

// ————————————————————— 详情页磁链 —————————————————————

// 详情页里一条磁链的外框：
//
//	<div class="item odd" data-rank="0" data-size="23820" data-files="1" data-date="20220306">
//
// 只认开标签。`class="item"` 后面可能跟 odd/even（也见过直接跟空格的写法），
// 所以用 `(?:\s[^"]*)?` 而不是写死 odd；紧跟的那个 `"` 是为了不误吃
// `class="item-tags"` 这类同前缀的类名。
var reMagnetItemOpen = regexp.MustCompile(`<div class="item(?:\s[^"]*)?"[^>]*>`)

var (
	// btih：`magnet:?xt=urn:btih:<40 位十六进制>`，后面可能跟 `&amp;dn=…`。
	// `(?i)` 吃大写；`&amp;` 不用管 —— 我们只取 hash 那 40 位。
	// 页面里同一颗磁链会出现三次（href、data-clipboard-text、keepshare 链接），
	// 取第一次命中就够；keepshare 那条是百分号编码的，压根匹配不上。
	reMagnetHash = regexp.MustCompile(`(?i)magnet:\?xt=urn:btih:([0-9a-f]{40})`)
	// 条目标题：`<span class="name">ssis-338-4k.torrent</span>`。
	reMagnetName = regexp.MustCompile(`(?s)<span class="name">(.*?)</span>`)
	// 标签块：`<div class="tags">…高清 / 字幕…</div>`。没有 tags 的条目很常见。
	reMagnetTags = regexp.MustCompile(`(?s)<div class="tags">(.*?)</div>`)
)

// 标签文本 → 布尔标记。官网写的是繁简混用的中文，英文标记也有（HD）。
var (
	magnetHDTags  = []string{"高清", "HD"}
	magnetSubTags = []string{"中字", "字幕"} // 「中文字幕」包含「字幕」，不必单列
)

// ParseMagnetPage 从详情页 HTML 解出磁链（纯函数，便于用真实页面钉测试）。
//
// 结果按 `data-rank` 升序 —— 页面上本来就按 rank 排好，所以按出现顺序返回即可，
// 不额外排序（排序会把「页面顺序」这个事实盖掉，出问题时就看不出来了）。
//
// 跳过的条目：没有 magnet/btih 链接的（ED2K 条目就是这样，官网把它们混在同一个
// `class="item"` 列表里）、hash 不是 40 位的、名字是空的。留着它们只会让下游
// 拼出一条网盘不认的链接 —— 那种「看起来差不多是对的」数据最难查。
func ParseMagnetPage(html string) []Magnet {
	marks := reMagnetItemOpen.FindAllStringIndex(html, -1)
	out := make([]Magnet, 0, len(marks))
	for i, m := range marks {
		// 一条磁链的边界是「下一个 item 的开标签」：条目内部还有好几个 div
		// （magnet-name / tags / meta / buttons），靠 div 配对来切反而更脆。
		end := len(html)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		block := html[m[0]:end]
		tagEnd := strings.Index(block, ">")
		if tagEnd < 0 {
			continue
		}
		// data-* 在开标签上，href / name / tags 在里面，分开传。
		if mg, ok := parseMagnetItem(block[:tagEnd], block[tagEnd:]); ok {
			out = append(out, mg)
		}
	}
	return out
}

// parseMagnetItem 解一条条目。ok=false 表示这条用不了（见 ParseMagnetPage）。
func parseMagnetItem(tag, inner string) (Magnet, bool) {
	h := reMagnetHash.FindStringSubmatch(inner)
	if h == nil {
		return Magnet{}, false
	}
	name := ""
	if s := reMagnetName.FindStringSubmatch(inner); s != nil {
		// 标题里可能带 &amp; / &quot;（番号后的日文原名里就有），要反转义。
		name = strings.TrimSpace(htmlesc.UnescapeString(s[1]))
	}
	if name == "" {
		return Magnet{}, false
	}

	tags := ""
	if s := reMagnetTags.FindStringSubmatch(inner); s != nil {
		tags = s[1]
	}

	mg := Magnet{
		Hash:  strings.ToLower(h[1]),
		Name:  name,
		HD:    containsAny(tags, magnetHDTags),
		CNSub: containsAny(tags, magnetSubTags),
	}
	// data-size 的单位是 **MB**（实测 23820 = 23.26GB），与 Magnet.SizeMB 一致，
	// 不要当字节也不要换算 —— 下游按 MB 存成字节（见 magnet.go 的 NormalizeMagnet）。
	if n, err := strconv.Atoi(htmlAttr(tag, "data-size")); err == nil {
		mg.SizeMB = FlexInt(n)
	}
	// 缺失填 0：0 在下游是「未知」而不是「0 个文件」。
	if n, err := strconv.Atoi(htmlAttr(tag, "data-files")); err == nil {
		mg.FilesCount = FlexInt(n)
	}
	return mg, true
}

// htmlAttr 取开标签上一个属性的值。
//
// 写通用 HTML 解析器不值当：这几个属性在实测页面里一律是 `name="value"` 形态，
// 且取值里不含引号。取不到就是空串（调用方按「缺失」处理）。
func htmlAttr(tag, name string) string {
	prefix := name + `="`
	i := strings.Index(tag, prefix)
	if i < 0 {
		return ""
	}
	rest := tag[i+len(prefix):]
	j := strings.Index(rest, `"`)
	if j < 0 {
		return ""
	}
	return rest[:j]
}

// containsAny 报告 text 里有没有这几个标记之一（大小写不敏感地比对英文标记）。
func containsAny(text string, marks []string) bool {
	if text == "" {
		return false
	}
	upper := strings.ToUpper(text)
	for _, m := range marks {
		if strings.Contains(upper, strings.ToUpper(m)) {
			return true
		}
	}
	return false
}

// ————————————————————— 磁链页缓存 —————————————————————

// 磁链页缓存。
//
// 为什么不塞进 Client 里那张 listCache：那张表存的是 `[]Movie`（见 listPageEntry），
// 装不下 `[]Magnet`；为了它给 Client 加字段就要动 client.go 的结构体 ——
// 这一层的改动刻意只落在一个文件里。所以这里是**包级**的一张表。
//
// 包级状态的代价是「跨 Client 共享」，所以键里带上 siteBase：换了镜像站点，
// 同一部片的那一页不是同一份内容（不同镜像的磁链列表可能不同步）。
//
// 语义与 listPage 那套保持一致：TTL 共用 `listPageCacheTTL`、条目上限共用
// `listPageCacheMax`、**只缓存成功的结果**（含「这页确实一条磁链都没有」——
// 那是个值得记住的事实；失败记十分钟等于让用户干等十分钟）。
var (
	magnetPageMu    sync.Mutex
	magnetPageCache = make(map[string]magnetPageEntry, 32)
)

type magnetPageEntry struct {
	magnets []Magnet
	fetched time.Time
}

// magnetPageCached 取缓存。命中且没过期才返回。
func magnetPageCached(key string) ([]Magnet, bool) {
	magnetPageMu.Lock()
	defer magnetPageMu.Unlock()
	e, ok := magnetPageCache[key]
	if !ok || time.Since(e.fetched) > listPageCacheTTL {
		return nil, false
	}
	return e.magnets, true
}

// magnetPageStore 写缓存，条目满了淘汰最旧的一条（与 listPageStore 同一个做法）。
func magnetPageStore(key string, magnets []Magnet) {
	magnetPageMu.Lock()
	defer magnetPageMu.Unlock()
	if len(magnetPageCache) >= listPageCacheMax {
		var oldestKey string
		var oldest time.Time
		for k, e := range magnetPageCache {
			if oldestKey == "" || e.fetched.Before(oldest) {
				oldestKey, oldest = k, e.fetched
			}
		}
		delete(magnetPageCache, oldestKey)
	}
	magnetPageCache[key] = magnetPageEntry{magnets: magnets, fetched: time.Now()}
}

// MovieMagnetsHTML 抓官网影片详情页里的磁链。
//
// URL：`{siteBase}/v/<movieID>`
// 缓存键：`magnetpage/<movieID>`（前置 siteBase，见 magnetPageCache 的说明）
//
// movieID 是影片 id（`DRAB72`）不是番号 —— 与 MagnetsByID 同一个约定：
// 官网详情页的路径就是 `/v/<id>`，传番号会掉进搜索页或 404。
//
// 返回空切片 + nil 表示「那一页确实没有磁链」（官网对无磁链的片也是 200）。
// 与 API 那条的区别只有一个：HTML 里**没有 ed2k 之外的元数据**，所以
// CreatedAt / PikpakURL 恒为空，SizeMB 来自 `data-size`（MB）。
func (c *Client) MovieMagnetsHTML(ctx context.Context, movieID string) ([]Magnet, error) {
	movieID = strings.TrimSpace(movieID)
	// 容忍调用方把 `/v/xxx` 整段传进来（上层拼过 URL 的路径再传一次很常见）。
	movieID = strings.TrimPrefix(movieID, "/v/")
	if movieID == "" {
		return nil, fmt.Errorf("影片 id 为空")
	}

	cacheKey := c.siteScope() + "|magnetpage/" + movieID
	if magnets, ok := magnetPageCached(cacheKey); ok {
		return magnets, nil
	}

	body, err := c.fetchHTMLPageWithRetry(ctx, c.siteURL("/v/"+url.PathEscape(movieID)))
	if err != nil {
		return nil, err
	}
	magnets := ParseMagnetPage(body)
	// 「页面里有磁链链接，却一条都没解析出来」= 官网改版了，不是「这部片没有磁链」。
	// 这两种情况后果完全不同：前者该报错（调用方会记 warn 并保留上游那条错误），
	// 后者是常态（冷门片就是没有）。混成空切片的话永远查不出来。
	if len(magnets) == 0 && strings.Contains(body, "magnet:?xt=urn:btih:") {
		return nil, &APIError{Message: "官网详情页结构变了：有磁链链接但解析不出条目"}
	}
	// 空结果也进缓存：那一页确实一条都没有，这是个值得记住的事实。
	magnetPageStore(cacheKey, magnets)
	return magnets, nil
}
