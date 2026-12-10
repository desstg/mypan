package jav

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"litepan/internal/jav/javdb"
)

// 官网 HTML 降级通道（2026-12 加）。
//
// # 为什么需要它
//
// JAVDB 的**移动端 API 从 2026-12 起把每一个端点都收紧了**：热榜、演员榜、
// 搜索、详情、磁链，不带 `authorization: Bearer` 一律回
// `{"success":0,"action":"JWTVerificationError","message":"請登錄帳號"}`。
// 实测（2026-12-06）五个域名/节点逐一验证过，全都一样 ——
// 也就是说**「没登录也能看榜单」这条老规矩在上游那里已经没有了**。
//
// 而**官网 HTML 页面匿名可读**（同一天实测）：
//
//	/rankings/movies?p=daily&t=censored   60 张卡片
//	/search?q=SSIS-338                    20 张卡片
//	/v/<id>                               39 条磁链
//	/rankings/top                         登录墙（这一档仍然必须登录）
//
// 用户的心智模型是「只有 TOP250 要登录」，而 API 收紧之后这个模型只剩
// 官网页面这条路能兑现。所以凡是 API 因「身份」被拒的读操作，都在这里改走官网。
//
// # 边界
//
//   - 只用于**读**：榜单、搜索、磁链。写入与个人功能（订阅检查的 API 调用、
//     收藏、评论）没有 HTML 等价物，仍然需要登录。
//   - TOP250 不做降级：官网那一页本身就是登录墙。
//   - 目录接口（`SourceSite`）会告诉前端「这批结果来自官网页面」，避免用户
//     以为拿到的是 API 那份完整数据。

// siteRankingNotice 是榜单降级时带给界面的说明。
const siteRankingNotice = "JAVDB 接口现在要求登录，这份榜单取自官网页面（每档固定一页，翻页走本地切片）"

// siteRankType 把界面的内容分类翻成官网排行榜的 `t=` 取值。
//
// 界面与 API 用 0..3（有码/无码/欧美/FC2），官网用英文 slug。
// 两套各存一份、不互相推导：上游改其中一个，另一个不该跟着一起错。
func siteRankType(t string) string {
	switch strings.TrimSpace(t) {
	case "1":
		return "uncensored"
	case "2":
		return "western"
	case "3":
		return "fc2"
	default:
		return "censored"
	}
}

// rankingFromSite 试着用官网排行榜页拼出榜单结果。第二个返回值表示「成功」。
//
// 空榜也返回 false：官网某些档（实测 weekly + uncensored）本来就是 0 条，
// 那种情况该让 API 那条错误照原样报出去，而不是拿一个空列表冒充「榜单是空的」。
func (s *Service) rankingFromSite(ctx context.Context, q RankingQuery) (RankingResult, bool) {
	client, err := s.javdbClient()
	if err != nil {
		return RankingResult{}, false
	}
	movies, err := client.RankingsHTML(ctx, q.Kind, siteRankType(q.Type))
	if err != nil || len(movies) == 0 {
		if err != nil {
			s.logWarn("jav site ranking failed", "kind", q.Kind, "type", q.Type, "err", err)
		}
		return RankingResult{}, false
	}
	// 与 API 那条完全一致：官网一次也给整榜（实测 60 条），本地切片翻页。
	start := (q.Page - 1) * hotPageSize
	if start >= len(movies) {
		return RankingResult{Movies: []MovieCard{}, Total: len(movies), Source: SourceSite, Notice: siteRankingNotice}, true
	}
	end := start + hotPageSize
	if end > len(movies) {
		end = len(movies)
	}
	return RankingResult{Movies: s.rankCards(ctx, movies[start:end]), Total: len(movies), Source: SourceSite, Notice: siteRankingNotice}, true
}

// siteSearchNotice 是官网搜索页降级时带给界面的说明。
const siteSearchNotice = "JAVDB 接口现在要求登录，这批结果取自官网搜索页（每页 20 条，登录后可见完整结果）"

// siteSearchTailNotice 是「官网页面到此为止」的说明。
//
// 实测（2026-12-06）官网搜索页匿名只能翻到**第 2 页**，第 3 页起直接 302 跳登录页。
const siteSearchTailNotice = "官网搜索页在未登录时只能翻到前两页（再多要登录）；要看完整结果请先在数据源里登录"

// htmlSearchPageSize 是官网搜索页的**最小满页**条数。
//
// 实测同一个搜索页会随着命中量给 20 或 40 条（换版式），拿 20 当「满页」的判据
// 两头都安全：真的给了 40 也算满页，给了 20 也算满页。
const htmlSearchPageSize = 20

// searchFromSite 用官网搜索页兜一次底。
//
// 与 rankingFromSite 同一个理由；区别是搜索页**不报总数**（页面上没有「共 N 部」），
// 而且**匿名只能翻到前两页**，所以这里有三条必须守住的规矩：
//
//  1. 满页时 total 要抬一条，否则前端 `items.length < total` 立刻为假，
//     **滚到底就停，永远翻不到第二页**（2026-12-06 实测到的就是这个）；
//  2. 第 2 页之后的**任何失败**（302 跳登录、空页）都返回**空结果、来源仍是官网**，
//     不许换数据源 —— 换成本地库的话，用户一路翻下去会突然看到另一批片，
//     看起来就像搜索坏了；
//  3. 只有第 1 页就失败时才回落到本地库（那时用户还没看到任何官网结果，
//     拿本地的顶上是合理的降级）。
func (s *Service) searchFromSite(ctx context.Context, keyword string, p SearchParams) (SearchResult, bool) {
	client, err := s.javdbClient()
	if err != nil {
		return SearchResult{}, false
	}
	movies, err := client.SearchHTML(ctx, keyword, p.Page)
	if err != nil {
		s.logWarn("jav site search failed", "keyword", keyword, "page", p.Page, "err", err)
		if p.Page <= 1 {
			return SearchResult{}, false
		}
		return siteSearchTail(p), true
	}
	if len(movies) == 0 {
		if p.Page <= 1 {
			return SearchResult{}, false
		}
		return siteSearchTail(p), true
	}

	total := (p.Page-1)*len(movies) + len(movies)
	if len(movies) >= htmlSearchPageSize {
		// 本页是满的 → 后面至少还有一页，让「继续加载」保持可用。
		total++
	}
	// 下面那段 p.LTXOnly 收窄（narrowToLTX）现在**只剩兜底**，正常流程走不到：
	//
	// LTX tab 的搜索已在 Search 里、碰上游之前就分流到 searchLTXLocal（直接查本地
	// 的 has_ltx 库），这条路不会再收到 LTXOnly。当初它的问题是「收窄这一页、但
	// total 保留官网口径」—— 官网一页 20 条、未登录时全站只有 41 条，那 41 条若
	// 都不带 LTX，页面就成了「找到 41 条 · 已显示 0 · 没有找到相关内容」，
	// 数字与结论自相矛盾（v3.1.9 就是为这个改的）。
	//
	// 留着这个 if 只为兜底：万一哪天分流被改动，至少不会把全站结果当成 LTX 结果
	// 放出来。走到它时会打一条 WARN —— 那不是正常状态。
	if p.LTXOnly {
		s.logWarn("jav site search got LTXOnly (unexpected)", "keyword", p.Keyword)
		movies = s.narrowToLTX(ctx, movies)
	}
	return SearchResult{
		Items:  s.rankCards(ctx, movies),
		Total:  total,
		Page:   p.Page,
		Source: SourceSite,
		Notice: siteSearchNotice,
	}, true
}

// narrowToLTX 把上游/官网拿回来的影片收窄成「库里有 LTX 链接的那些」。
//
// 走 upsertSummaries + LTXFlags（与 filterLTXOnly 同一个判据）：官网结果里那些
// 从没进过库的片当然不会有 LTX 链接，落库之后 has_ltx=0，自然被收掉。
//
// 读库失败时**原样返回**：降级成「这一页给全站结果」比给一页空白好。
//
// ⚠️ 正常流程**不该走到这里**（见上面那段注释）：LTX tab 的搜索在 Search 里
// 就分流到本地了。留着它是兜底 —— 万一分流被改动，至少不会把全站结果当 LTX 结果。
func (s *Service) narrowToLTX(ctx context.Context, movies []javdb.Movie) []javdb.Movie {
	if len(movies) == 0 {
		return movies
	}
	local := s.upsertSummaries(ctx, movies)
	flags, err := s.movies.LTXFlags(ctx, idsOf(local))
	if err != nil {
		s.logWarn("jav load ltx flags failed (site search)", "err", err)
		return movies
	}
	keep := make(map[string]struct{}, len(flags))
	for _, m := range local {
		if m != nil && flags[m.ID] {
			keep[m.ID] = struct{}{}
		}
	}
	out := make([]javdb.Movie, 0, len(movies))
	for _, m := range movies {
		if _, ok := keep[m.ID]; ok {
			out = append(out, m)
		}
	}
	return out
}

// ————————————————————— 其它降级 —————————————————————

// siteSearchTail 造一条「官网页面到底了」的结果。
//
// total 取 (page-1)*最小页大小：比已累积的条数小，前端的
// `items.length < total` 自然为假，滚动会停在最后一页而不是无限请求。
func siteSearchTail(p SearchParams) SearchResult {
	return SearchResult{
		Items:  []MovieCard{},
		Total:  (p.Page - 1) * htmlSearchPageSize,
		Page:   p.Page,
		Source: SourceSite,
		Notice: siteSearchTailNotice,
	}
}

// actorRankFromSite 用官网演员榜兜一次底（未登录降级）。
//
// 空榜返回 false：官网这一档确实可能没有条目，那时该让 API 那条错误照原样报出去，
// 而不是拿一个空列表冒充「榜是空的」。
func (s *Service) actorRankFromSite(ctx context.Context, client JavdbClient, contentType string) ([]javdb.Actor, bool) {
	list, err := client.ActorRankHTML(ctx, contentType)
	if err != nil {
		s.logWarn("jav site actor rank failed", "type", contentType, "err", err)
		return nil, false
	}
	if len(list) == 0 {
		return nil, false
	}
	return list, true
}

// movieFromSite 在「详情 API 被上游判为没登录」时改抓官网详情页。
//
// 只对身份类错误降级：网络错误/404 换条路也是同一个结果，硬换只会把真实原因
// 换成另一条更难懂的错误。
func (s *Service) movieFromSite(ctx context.Context, client JavdbClient, id string, cause error) (javdb.Movie, bool) {
	// 除了明确的身份错误，**403 也降级**：上游收紧权限时未必带 action 字段，
	// 只认 IsAuthError 的话会漏掉「403 但没写 action」这一种，表现为
	// 「明明官网能读，详情却一直失败」。404（真的没这部片）仍然不降级。
	if !javdb.IsAuthError(cause) && !isForbidden(cause) {
		return javdb.Movie{}, false
	}
	mv, err := client.MovieHTML(ctx, id)
	if err != nil {
		s.logWarn("jav site movie page failed", "id", id, "err", err)
		return javdb.Movie{}, false
	}
	if mv.Number == "" && mv.Title == "" {
		return javdb.Movie{}, false
	}
	s.logInfo("jav detail 走官网详情页（未登录降级）", "id", id, "number", mv.Number)
	return mv, true
}

// isForbidden 报告错误是不是「上游明确拒绝访问」（HTTP 403）。
//
// 与 javdb.IsAuthError 分开：那个看的是 body 里的 action，这个看状态码。
// 「权限被收紧」两种形态都见过，只认一种就会漏。
func isForbidden(err error) bool {
	var ae *javdb.APIError
	if errors.As(err, &ae) {
		return ae.Status == http.StatusForbidden
	}
	return false
}

// magnetsByIDWithFallback 先走 API，被上游判为「没登录」时改抓官网详情页。
//
// 只对**身份类**错误降级：网络错误该原样报给用户（换条路也是同一个网络），
// 而「未登录」是可以绕过去的 —— 官网详情页匿名就给同样的磁链列表。
func (s *Service) magnetsByIDWithFallback(ctx context.Context, client JavdbClient, id string) ([]javdb.Magnet, error) {
	items, err := client.MagnetsByID(ctx, id)
	if err == nil {
		return items, nil
	}
	if !javdb.IsAuthError(err) {
		return nil, err
	}
	fallback, ferr := client.MovieMagnetsHTML(ctx, id)
	if ferr != nil || len(fallback) == 0 {
		// 保留 API 那条错误：它对用户更有信息量（「請登錄帳號」→ 已翻成可行动的文案）。
		return nil, err
	}
	s.logInfo("jav magnets 走官网详情页（未登录降级）", "id", id, "count", len(fallback))
	return fallback, nil
}
