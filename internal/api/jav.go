package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"litepan/internal/domain"
	"litepan/internal/jav"
)

// ————————————————————— 番号（JAV）配置 —————————————————————

// javReady 是每个番号 handler 的前置检查，与 tgSubscribeReady 同形。
func (h *Handler) javReady(w http.ResponseWriter) bool {
	return ensureServiceReady(w, h.jav != nil)
}

// getJavConfig 读配置。
//
// 密码与 token 不在返回里 —— 只报 has_password / has_token。
// 见 jav.ConfigView 上的注释：回传掩码必然导致「一保存就把 ****** 写进库」。
func (h *Handler) getJavConfig(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	view, err := h.jav.Config(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, view)
}

// updateJavConfig 写配置。
func (h *Handler) updateJavConfig(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	var in jav.ConfigInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if err := h.jav.UpdateConfig(r.Context(), in); err != nil {
		writeErr(w, err)
		return
	}
	view, err := h.jav.Config(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, view)
}

// startJavLoginCaptcha 取一张 JAVDB 登录图形验证码（账号密码登录的第一步）。
//
// 2026-12 起上游登录强制图片验证码：前端点「登录」先调这里拿图片，
// 用户看图输入后再把 captcha + challenge_id 连同账号密码 POST 给 /config/login。
// 返回的 image 是 data URL，可直接放进 <img src>；上游的 captcha_key 留服务端。
func (h *Handler) startJavLoginCaptcha(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	view, err := h.jav.StartLogin(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, view)
}

// loginJav 用账号密码 + 图形验证码换 token（账号密码登录的第二步）。
func (h *Handler) loginJav(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	var in struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		ChallengeID string `json:"challenge_id"`
		Captcha     string `json:"captcha"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	token, err := h.jav.LoginWithCaptcha(r.Context(), in.ChallengeID, in.Captcha, in.Username, in.Password)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, map[string]any{
		"ok":     true,
		"masked": maskToken(token),
	})
}

// loginJavToken 用**手工粘贴的 token** 登录（第二种登录方式）。
//
// 为什么不复用 loginJav：那条路的入参是账号密码，语义完全不同 ——
// 这里不碰密码，只认一串 token。分开之后「账号密码登录」这条路可以保持原样。
//
// 成功与否的判据是**真的打了一次 Top250**（唯一必须登录的接口），
// 不是「token 格式对不对」。老实现的毛病就是「存进去就算登录成功」。
func (h *Handler) loginJavToken(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	res, err := h.jav.LoginWithToken(r.Context(), in.Token)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, res)
}

// logoutJav 退出登录：清掉 token 与密码（用户的「不想登了就退出来，防止封号」）。
//
// 与登录成对存在。清完之后这台实例发出的所有请求都不再带 authorization，
// 榜单/搜索/磁链/刮削自动改走官网页面 —— 功能仍在，只是没有登录身份。
func (h *Handler) logoutJav(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	if err := h.jav.Logout(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	view, err := h.jav.Config(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, view)
}

// ltxCatalogStep 手动跑**一页** LTX 目录入库（见 jav/ltx_catalog.go）。
//
// 后台那条循环自己会跑，这个端点只是给「刚配好、想立刻验一下」和排查用的：
// 跑一页（默认 50 条）、返回这一页的统计。它**照样占用 trawl**，所以不挂自动轮询，
// 一次一页、手动点。
func (h *Handler) ltxCatalogStep(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	res, err := h.jav.LTXCatalogStep(r.Context())
	if err != nil {
		// 这里必须**翻译**成可读错误。直接 writeErr(err) 会让「trawl 连不上」
		// 变成一句「服务内部错误 500」—— 用户完全不知道是哪个配置的问题
		// （2026-12-06 实测：把 trawl 指到死端口，接口就只回这一句）。
		writeErr(w, jav.WrapUpstreamErr(err))
		return
	}
	writeOK(w, res)
}

// testJavConnection 探活 JAVDB 与 JAVBUS。
//
// 这是整个模块的第一个真机判据：签名算法对不对、代理通不通、
// JAVBUS 域名还活着没有，全在这一个接口上体现。
func (h *Handler) testJavConnection(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	writeOK(w, h.jav.TestConnection(r.Context()))
}

// testJavLTX 探活 LTX 资源库：握手一次 + 取一页目录。
//
// 与 JAVDB 那个测试**分开一个端点**：它走的是 trawl + 自建加密协议，
// 失败原因完全不同（没配 trawl / 人机验证过期 / 协议变了），
// 合并成一句「连接失败」会让人不知道该改哪。
//
// **可以带草稿值**（与 settings.testProxySettings 同一套取舍）：
//
//	POST /api/jav/config/test-ltx {"trawl_url": "http://192.168.31.4:8191"}
//
// 入参只是**覆盖值**，不写任何设置 —— 用来「测通了再保存」。
// 不带请求体时就用库里已存的值。
//
// ⚠️ 这是必须的：用户在设置页填完地址、还没点「保存」就去点「测试连接」，
// 原先测的是库里那份**空地址**，于是永远回「未配置 trawl」——
// 而界面上明明填着地址，看起来就像「填了也连不上」。
func (h *Handler) testJavLTX(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	var in struct {
		TrawlURL string `json:"trawl_url"`
	}
	// 请求体可以为空（那就用库里的值），所以解析失败不当错误。
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
	}
	writeOK(w, h.jav.TestLTX(r.Context(), in.TrawlURL))
}

// testJavNodes 依次探活各 API 节点，返回延迟。
func (h *Handler) testJavNodes(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	writeOK(w, map[string]any{"results": h.jav.TestNodes(r.Context())})
}

// maskToken 把 token 打个码再回传。前端只需要确认「拿到了」，
// 完整值留在服务端就够 —— 它已经落库了。
func maskToken(token string) string {
	if len(token) <= 8 {
		return "******"
	}
	return token[:4] + "******" + token[len(token)-4:]
}

// ————————————————————— 榜单 / 搜索 / 详情 / 磁链 —————————————————————

// javSearch 搜番号。
//
// 上游不可用时 Service 会回落到本地库并在 source/notice 里说明，
// 所以这里永远返回 200 —— 回落到本地不是错误，是降级。
func (h *Handler) javSearch(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	q := r.URL.Query()
	res, err := h.jav.Search(r.Context(), jav.SearchParams{
		Keyword: q.Get("q"),
		Type:    q.Get("type"),
		Filter:  q.Get("filter"),
		Year:    q.Get("year"),
		Sort:    q.Get("sort"),
		Dir:     q.Get("dir"),
		Page:    queryIntDefault(r, "page", 1),
		// ltx=1：只在这批「有 LTX 链接的影片」里搜（LTX tab 那个搜索框）。
		// 与 /movies?ltx=1 同一个参数名、同一个语义，前端两处传的是同一个值。
		LTXOnly: q.Get("ltx") != "",
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, res)
}

// javRanking 统一处理 Top250 与演员榜。
//
// kind 从 URL 里取，其余参数按 kind 各取各的：
//   - top250：type（all / video_type / year）+ type_value
//   - actor：type（0 有码 / 1 无码 / 2 欧美）
func (h *Handler) javRanking(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.javReady(w) {
			return
		}
		q := r.URL.Query()
		// refresh=1 绕过榜单缓存，强制回上游。界面上暂时没有这颗按钮，
		// 但留着这个口子，将来加「刷新榜单」就是一行的事。
		query := jav.RankingQuery{
			Kind:      kind,
			Type:      q.Get("type"),
			TypeValue: q.Get("type_value"),
			Page:      queryIntDefault(r, "page", 1),
			Refresh:   q.Get("refresh") != "",
		}
		writeRanking(w, r, h, query)
	}
}

// javHotRanking 是日/周/月榜。period 与 type 是两个独立参数：
// period 选档（daily/weekly/monthly），type 选内容分类（0/1/2/3）。
func (h *Handler) javHotRanking(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	period := r.URL.Query().Get("period")
	switch period {
	case "", jav.RankingDaily:
		period = jav.RankingDaily
	case jav.RankingWeekly, jav.RankingMonthly:
	default:
		writeErr(w, domain.Errorf(domain.CodeValidation, "未知的榜单周期：%s", period))
		return
	}
	q := r.URL.Query()
	writeRanking(w, r, h, jav.RankingQuery{
		Kind:    period,
		Type:    q.Get("type"),
		Page:    queryIntDefault(r, "page", 1),
		Refresh: q.Get("refresh") != "",
	})
}

// writeRanking 跑一次榜单查询并把结果写出去。
//
// 响应里带上 total：日/周/月榜是**整榜条数**（官网一次给 60 条，本地切片翻页），
// 前端据此算总页数，不必再靠「这一页拿满了没」去猜 —— 那个猜法在 60 条 20 一页时
// 会算出 4 页，多出一个空页。
func writeRanking(w http.ResponseWriter, r *http.Request, h *Handler, query jav.RankingQuery) {
	res, err := h.jav.Ranking(r.Context(), query)
	if err != nil {
		writeErr(w, err)
		return
	}
	if res.Movies == nil {
		res.Movies = []jav.MovieCard{}
	}
	if res.Actors == nil {
		res.Actors = []jav.ActorView{}
	}
	writeOK(w, map[string]any{
		"movies": res.Movies,
		"actors": res.Actors,
		"total":  res.Total,
		// source / notice：未登录时榜单来自官网页面，界面据此提示一句 ——
		// 「这份榜单只有一页」这件事必须说出来，否则看起来像上游少了内容。
		"source": res.Source,
		"notice": res.Notice,
	})
}

// javLocalMovies 列本地影库（影库页）。
func (h *Handler) javLocalMovies(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	q := r.URL.Query()
	page := queryIntDefault(r, "page", 1)
	size := queryIntDefault(r, "page_size", 60)
	if size <= 0 || size > 200 {
		size = 60
	}
	desc := q.Get("dir") != "asc"

	f := domain.JavMovieFilter{
		Keyword: q.Get("keyword"),
		Type:    q.Get("type"),
		Year:    q.Get("year"),
		Tag:     q.Get("tag"),
		Sort:    q.Get("sort"),
		Desc:    desc,
		// ltx=1 只列「有 LTX 链接的影片」—— 影库页旁边那个 LTX tab 用它。
		LTXOnly: q.Get("ltx") != "" && q.Get("ltx") != "0",
		Limit:   size,
		Offset:  (page - 1) * size,
	}
	items, total, err := h.jav.LocalList(r.Context(), f)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, map[string]any{
		"items":      items,
		"total":      total,
		"page":       page,
		"page_size":  size,
		"total_page": (total + size - 1) / size,
	})
}

// javMovieByNumber 按番号取影片（没有就抓一次）。
func (h *Handler) javMovieByNumber(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	movie, err := h.jav.IngestByNumber(r.Context(), r.URL.Query().Get("number"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, movie)
}

// javMovieDetail 取详情。
//
// 两种模式（2026-09-28 拆分）：
//
//   - `?local=1`：**只读本地，绝不碰上游**。详情页首屏**与轮询**都走这条，
//     毫秒级返回，缺的字段就是空；同时把这部排进后台补缺队列（见下面的 hydrate），
//     并把「重新获取」那次刷新的状态搭车回给前端（见 refresh_state）。
//   - 默认（`?refresh=1` 或都不给）：老语义，该抓就抓。**界面已不再调用**
//     （抽屉改走 `?local=1` + 后台任务），留着是给 curl / 外部脚本的直通口。
func (h *Handler) javMovieDetail(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	id := chi.URLParam(r, "id")
	if r.URL.Query().Get("local") == "1" {
		detail, err := h.jav.DetailLocal(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		// 「重新获取」的状态**搭本地详情一起回去**：前端本来就每 3 秒轮询这条路，
		// 加两个字段零额外往返 —— 与磁链那个 `pending` 是同一个套路。
		detail.RefreshState, detail.RefreshError = h.jav.RefreshStatus(id)

		// ⚠️ **这里不再排补缺队列**（2026-09-29 去掉的）。
		//
		// 以前这么做是「点开即补」的语义。但前端打开详情时已经会**自动做一次
		// 「重新获取」**（`POST /movies/{id}/refresh`，与用户点那颗按钮同一件事），
		// 而那一次里面就会补缺 —— 两边一起排，同一部片点开一次要打**两遍**
		// JAVDB 详情（这个请求每次轮询都会发，等于每 3 秒再排一次）。
		//
		// 现在只留前端那一条路：它是「用户打开了这部」的**唯一**信号，一处点火。
		writeOK(w, detail)
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	detail, err := h.jav.Detail(r.Context(), id, refresh)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, detail)
}

// javMovieRefresh 让后台把这部**完整重新获取**一遍（立刻返回，不等结果）。
//
// 为什么是后台：这条链实测 24 秒 ~ 126 秒（一次 JAVDB 详情 + 磁链两个站 + 评论），
// 挂在用户点的按钮上会被任何一层中间件的读超时切掉（用户看到「请求失败 (502)」）。
// 详见 internal/jav/refresh.go 顶部。
func (h *Handler) javMovieRefresh(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	id := chi.URLParam(r, "id")
	queued := h.jav.Refresh(id)
	state, msg := h.jav.RefreshStatus(id)
	if !queued && state == "" {
		// 后台循环没起来（测试 / 快照模式）。**不静默**：说清楚，
		// 别让用户对着一个「按了没反应」的按钮。见 hydrate.go 的 enqueue 注释。
		writeErr(w, domain.Errorf(domain.CodeInternal, "后台任务未启动，无法重新获取"))
		return
	}
	// 照本项目惯例：触发端点返回**当前状态快照**而不是单纯 ack。
	writeOK(w, map[string]any{"queued": queued, "state": state, "error": msg})
}

// javMovieRefreshMagnets 让后台**重抓**这部片的磁链（立刻返回）。
//
// 与 `?local=1` 的墓碑式补缺（HydrateMagnets：「本地没有才去抓」）不同：
// 这是用户主动点的「不管有没有都重抓一遍」。
func (h *Handler) javMovieRefreshMagnets(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	id := chi.URLParam(r, "id")
	queued := h.jav.RefreshMagnets(id)
	state, msg := h.jav.RefreshStatus(id)
	if !queued && state == "" {
		writeErr(w, domain.Errorf(domain.CodeInternal, "后台任务未启动，无法刷新磁链"))
		return
	}
	writeOK(w, map[string]any{"queued": queued, "state": state, "error": msg})
}

// javMoviePreviewURL 现取一个新鲜的预览片播放地址。
//
// 不能把库里那个地址直接发给前端播：它是上游签发的**限时**地址（带 sign / t），
// 十几个小时后就回 ExpiredSignature，而库里那份可能是几天前抓的 —— 播放器拿到的
// 是一段 JSON 而不是播放列表，画面一帧不出。
func (h *Handler) javMoviePreviewURL(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	url, err := h.jav.FreshPreviewVideoURL(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, map[string]string{"url": url})
}

// javIngestMovie 强制重新抓一次详情（**同步**）。
//
// ⚠️ 界面已不再调用它 —— 抽屉改走 `POST /movies/{id}/refresh`（后台，见 refresh.go），
// 因为那条同步路实测几十秒到两分钟，挂在按钮上会被中间层切掉。
// 留着是给 curl / 外部脚本的直通口。
//
// ⚠️ 2026-09-30 起它**只抓 JAVDB 那份详情，不跑补缺链**（见下面调用的那个方法）。
// 以前这里是 `h.jav.IngestMovie`（详情 + 补缺链，实测 24~126 秒），
// 于是这个端点有两个问题：①外部脚本拿它当「取详情」用会莫名等两分钟；
// ②它和用户路径抢同一条上游通道。补缺链现在只在后台跑
// （summaryBackfillLoop + hydrate 队列），没有任何 HTTP 端点会触发它。
func (h *Handler) javIngestMovie(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	movie, err := h.jav.IngestMovieDetail(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, movie)
}

// javPushMagnet 手动推送：从影片详情页推**某一颗磁链**，不依赖订阅。
//
// 目标是「番号相关设置」里的全局默认目标；记录落在推送记录表的 subscription_id=0
// （那张表本来就把 0 定义成手动推送），所以下载记录页照常看得到，网盘下完之后
// 状态也会照常回写 —— 如果这部片在某条订阅里，那条订阅里它的状态会变成已完成。
func (h *Handler) javPushMagnet(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	var in struct {
		// URI 是链接原文（磁力或 ed2k）。Magnet 是旧字段名，留着兼容 ——
		// 这一档现在两种链接都收，叫 magnet 就名不副实了。
		URI      string `json:"uri"`
		Magnet   string `json:"magnet"`
		Name     string `json:"name"`
		SizeText string `json:"size_text"`
		// Source 标出这颗资源的来处：详情页的磁链 tab 不传，
		// 「评论区分享」档传 "comment"。它一路会写进推送记录与元数据侧车
		// （记录页的「评论分享」标签、侧车的 resource.from_comment）——
		// 不传的话那两处会恒为假，而这两条路前端共用同一个推送入口。
		Source string `json:"source"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	link := strings.TrimSpace(in.URI)
	if link == "" {
		link = in.Magnet
	}
	res, err := h.jav.PushMagnetManually(r.Context(), chi.URLParam(r, "id"), link,
		in.Name, in.SizeText, strings.TrimSpace(in.Source))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, res)
}

// javMovieMagnets 取磁链。
func (h *Handler) javMovieMagnets(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	id := chi.URLParam(r, "id")
	refresh := r.URL.Query().Get("refresh") == "1"
	// 只读本地（前端拆开的那个 tab 用）：本地一颗都没有时**不在这条同步路上抓**，
	// 而是把这件活排进后台（高优先级），让前端轮询等它 —— 那两个站很慢，
	// 让它拖着一个 HTTP 请求不放，用户看到的就是「点了磁链那一档，转圈半天」。
	if r.URL.Query().Get("local") == "1" && !refresh {
		items, err := h.jav.MagnetsLocal(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		// 「在途」有两个来源：本地一颗都没有（后台在抓第一遍），或者用户刚点了
		// 「刷新磁链」（后台在重抓）。前端据此显示「获取中…」而不是「没有磁链」——
		// 显示 0 颗会让用户以为这片没资源，而其实只是还在路上。
		state, _ := h.jav.RefreshStatus(id)
		pending := len(items) == 0 || state == jav.RefreshStateRunning
		if len(items) == 0 {
			// 本地确实没有 —— 排进后台去抓（幂等：同一部重复排会被去重/冷却挡住）。
			h.jav.HydrateMagnets(id)
		}
		writeOK(w, map[string]any{"items": items, "pending": pending})
		return
	}
	items, err := h.jav.Magnets(r.Context(), id, refresh)
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []jav.MagnetView{}
	}
	writeOK(w, map[string]any{"items": items})
}

// javMovieReviews 取评论。
//
// ⚠️ 它同时是**评论区分享那一档**的补评论入口（见 catalog.go 的 Reviews：
// 本地一条都没有时才去上游抓）。所以响应里顺带把分享算好一起给 —— 那一档
// 以前只在详情里拿到分享，详情首屏瘦身之后它没地方拿了。
func (h *Handler) javMovieReviews(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	id := chi.URLParam(r, "id")
	items, total, err := h.jav.Reviews(r.Context(), id,
		queryIntDefault(r, "page", 1), queryIntDefault(r, "limit", 0))
	if err != nil {
		writeErr(w, err)
		return
	}
	// 分享按**本地已有的评论**算（评论刚补过，所以这里通常就有东西了）；
	// 失败不算错：那一档显示空列表即可。
	shares, err := h.jav.CommentSharesLocal(r.Context(), id)
	if err != nil {
		shares = nil
	}
	if shares == nil {
		shares = []jav.CommentShareView{}
	}
	writeOK(w, map[string]any{"items": items, "total": total, "shares": shares})
}

// javMovieRelatedLists 取含这部影片的清单。
//
// 独立端点而不是塞进详情：这一档是点开表头才加载的，打开详情不该顺带打一次上游。
func (h *Handler) javMovieRelatedLists(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	items, err := h.jav.RelatedLists(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []jav.RelatedListView{}
	}
	writeOK(w, map[string]any{"items": items})
}

// javListMovies 取某个清单里的影片（一页 40 部）。
//
// 独立端点：这一档是点开清单才加载的，而且走的是官网清单页的 HTML 抓取，
// 比别的接口慢（一次实打实的网页请求）。
func (h *Handler) javListMovies(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	items, total, err := h.jav.ListMovies(r.Context(), chi.URLParam(r, "id"), queryIntDefault(r, "page", 1))
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []jav.MovieCard{}
	}
	writeOK(w, map[string]any{"items": items, "total": total})
}

// javSearchEntities 按实体搜（演员 / 系列 / 片商 / 导演 / 清单）。
//
// 与 /search 是两个端点，**不要合并**：那个搜的是影片（返回卡片，能本地过滤
// 排序分页），这个搜的是「人 / 系列 / 片单」（返回候选，点一个进去才看作品）。
// 合并成一个端点的话，前端拿到的 data 形状要按 type 变，两边都会写一堆分支。
//
// 没有分页参数：上游的 limit/page 对这个接口都不生效（固定 20 条、翻页还是
// 那 20 条，实测 2026-10-26），传了只会让调用方以为能翻。
func (h *Handler) javSearchEntities(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	q := r.URL.Query()
	items, err := h.jav.SearchEntities(r.Context(), q.Get("q"), q.Get("type"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []jav.EntityView{}
	}
	writeOK(w, map[string]any{"items": items})
}

// javEntityMovies 取某个实体的作品（一页 40 部）。
//
// kind 走路径而不是 query：它是这条路由的身份（`/entities/lists/{id}/movies`
// 与 `/entities/actor/{id}/movies` 是两份不同的东西），放进 query 容易被漏传
// 而静默按某个默认档给结果。
func (h *Handler) javEntityMovies(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	items, total, err := h.jav.EntityMovies(r.Context(),
		chi.URLParam(r, "kind"), chi.URLParam(r, "id"), queryIntDefault(r, "page", 1))
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []jav.MovieCard{}
	}
	writeOK(w, map[string]any{"items": items, "total": total})
}

// javUserShares 取某位分享者分享过的影片（按影片聚合）。
func (h *Handler) javUserShares(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, domain.Errorf(domain.CodeValidation, "无效的用户 id"))
		return
	}
	res, err := h.jav.UserShares(r.Context(), id, queryIntDefault(r, "page", 1), queryIntDefault(r, "limit", 0))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, res)
}

// javFollowedUsers 列关注过的分享者。
func (h *Handler) javFollowedUsers(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	items, err := h.jav.FollowedUsers(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []jav.FollowedUserView{}
	}
	writeOK(w, map[string]any{"items": items})
}

// javFollowUser 关注 / 取关一个分享者。两者都是幂等的。
func (h *Handler) javFollowUser(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, domain.Errorf(domain.CodeValidation, "无效的用户 id"))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/unfollow") {
		err = h.jav.UnfollowUser(r.Context(), id)
	} else {
		var in struct {
			Username string `json:"username"`
		}
		// 用户名不是必填（服务端的 user_id 才是身份），解析失败也照样往下走。
		_ = decodeJSON(r, &in)
		err = h.jav.FollowUser(r.Context(), id, in.Username)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, map[string]any{"ok": true})
}

// javActorMovies 列某个演员的影片。
func (h *Handler) javActorMovies(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	items, err := h.jav.MoviesByActor(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []jav.MovieCard{}
	}
	writeOK(w, map[string]any{"items": items})
}

// javCategories 返回库里出现过的全部标签，给订阅弹窗的「类别过滤」当选项。
//
// 是 GET 且无副作用，但**没有**放进公开路由：标签来自本地影库，
// 与「番号」整块一样属于后台数据。见 router 里那一组。
func (h *Handler) javCategories(w http.ResponseWriter, r *http.Request) {
	if !h.javReady(w) {
		return
	}
	writeOK(w, map[string]any{"items": h.jav.CategoryVocabulary(r.Context())})
}
