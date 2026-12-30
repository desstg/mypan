package jav

// 这一份把 LTX 资源库接进番号模块。
//
// # 它产出什么
//
// 详情页「LTX 链接」那一档的数据：按番号去 LTX 站查，拿回它的 ed2k / 磁链。
// 产出形状复用 CommentShareView —— 前端那两个 tab 是**逐格同构**的
// （同一个 .jav-magnet 骨架、同一套角标、同一个推送入口），所以数据模型不该
// 另起一套。区别只有两点：
//
//   - Sharer / SharerID 永远是空/0：链接来自站方的库，不是某个用户贴的；
//   - LTX 恒为 true：这一档的全部内容本来就是 LTX 修复版。
//
// # 为什么不落库
//
// 与「评论区分享」同一个理由：它是**派生的展示数据**，不是我们抓回来的资产。
// 落库会立刻撞上两个问题：
//
//   - 磁链 tab 读的是 jav_magnets 表，混进去等于串档（同一部片的 LTX 磁链会
//     在「磁力链接」那一档也长出来，而那一档的语义是 JAVDB/JAVBUS 来源）；
//   - 订阅挑选走的是 commentMagnets / 候选池那条路，这里塞进去会改变
//     「自动推送推什么」这个已经在跑的行为 —— 那是另一个决定，不该由一次
//     展示层的接入顺手改掉。
//
// 每次打开详情时现查（有 10 分钟内存缓存，见 ltxCacheTTL）。

import (
	"context"
	"errors"
	"litepan/internal/domain"
	"os"
	"sort"
	"strings"
	"time"

	"litepan/internal/jav/ltx"
	"litepan/internal/jav/quality"
	"litepan/internal/settings"
)

// ltxCacheTTL 是「某部片的 LTX 链接」在内存里缓存多久。
//
// 比榜单那 12 小时短得多：这一站每天都有新片补进来，而且用户点开详情是
// **明确想看这一部有没有 LTX 版**，给他一份半天前的答案不合适。
// 10 分钟足够挡掉「同一个抽屉反复开合 / 多个 tab 一起刷」的重复请求。
const ltxCacheTTL = 10 * time.Minute

// ltxCacheEntry 是一次查询的结果。
type ltxCacheEntry struct {
	shares  []CommentShareView
	fetched time.Time
	err     error
}

// LTXLinks 取这部影片在 LTX 资源库里的链接。
//
// 三种情况都不是错误，都返回空列表：
//
//   - 没配 FlareSolverr / 站点地址 → 这一档不可用（前端不显示它）；
//   - 这一站没收录这部片（常态）；
//   - 人机验证过期（ltx.ErrNeedVerify）—— 那个要**单独提示用户去点验证**，
//     所以这里把错误原样带出去，让 API 层能分辨。
//
// codes 可以给多个（同一部片的别名番号），这里只取第一个能命中的。
func (s *Service) LTXLinks(ctx context.Context, codes ...string) ([]CommentShareView, error) {
	client, err := s.ltxClient()
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, nil // 没配置 = 这一档不启用，不是错误
	}

	// 规范化 + 去重，同时作为缓存键。
	clean := make([]string, 0, len(codes))
	seen := map[string]struct{}{}
	key := ""
	for _, c := range codes {
		c = strings.ToUpper(strings.TrimSpace(c))
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		clean = append(clean, c)
		key += c + "|"
	}
	if len(clean) == 0 {
		return nil, nil
	}

	// 缓存放在 ltx 包内部（见 items.go 的 queryCacheTTL）：那里是「按番号组合」
	// 的键，天然就能挡住重复查询，Service 这层不必再包一层。
	res, err := client.QueryCodes(ctx, clean)
	if err != nil {
		return nil, err
	}

	out := make([]CommentShareView, 0, 8)
	for _, item := range res.Items {
		for _, link := range item.Links() {
			out = append(out, ltxLinkToShare(link, item))
		}
	}
	// **落库**，再写内存缓存。
	//
	// 以前只写内存：进程一重启就全没了，10 分钟缓存过期后也补不回来 ——
	// 表现是「LTX 库里明明有，详情页却时有时无」。
	// 磁链 (jav_magnets) 一直是存库的，LTX 没理由特殊：两者都是
	// 「这部片有哪些可推送的链接」，只是来源不同。
	//
	// 存的是**原始链接**（domain.JavMagnet），不是视图 —— 视图里的角标、
	// 排期都在读的时候现算，存下来只会与后来改的判据不一致。
	if len(out) > 0 {
		s.saveLTXMagnets(ctx, res, out)
	}
	s.ltxCachePut(key, ltxCacheEntry{shares: out})
	return out, nil
}

// ltxSharesFromDB 从 jav_magnets 读这部片的 LTX 链接（**不发任何网络请求**）。
//
// 与磁链详情页读 `magnets.ListByMovie` 是同一个思路：先看本地库，
// 库里有就直接展示、毫秒级返回。差别只在过滤条件 —— 这里只要
// `source = 'ltx'` 的那些。
//
// 返回的视图把 FromLTXLib 置为 true：库里的每一条都是站方收录的 LTX 版，
// 不需要再按文件名判（`IPX-811_restored_Jasna.mp4` 这种名字里没有 `_LTX_`）。
func (s *Service) ltxSharesFromDB(ctx context.Context, m *domain.JavMovie) []CommentShareView {
	if m == nil || strings.TrimSpace(m.ID) == "" {
		return nil
	}
	stored, err := s.magnets.ListByMovie(ctx, m.ID)
	if err != nil {
		s.logWarn("jav ltx db read failed", "movie", m.ID, "err", err)
		return nil
	}
	out := make([]CommentShareView, 0, 4)
	for _, mg := range stored {
		if !strings.EqualFold(strings.TrimSpace(mg.Source), domain.JavSourceLTX) {
			continue
		}
		out = append(out, CommentShareView{
			URI:       mg.Magnet,
			Kind:      KindLabelOf(mg.Magnet),
			Name:      mg.Name,
			SizeText:  quality.FormatSize(mg.SizeBytes),
			SizeBytes: mg.SizeBytes,
			HasSize:   mg.HasSize,
			Date:      mg.DateText,
			// 库来源：无条件算 LTX（见 CommentShareView.FromLTXLib 的注释）。
			LTX:        true,
			FromLTXLib: true,
		})
	}
	// 大文件在前，与磁链 tab 同一套直觉。
	sort.SliceStable(out, func(i, j int) bool { return out[i].SizeBytes > out[j].SizeBytes })
	return out
}

// LTXSource 是 jav_magnets.source 里标记「来自 LTX 资源库」的取值。
//
// 与 domain.JavSourceLTX 同一个字符串，单独定义一份是为了让数据层
// 不必依赖 domain 的常量命名（那张表存的是**来源站标签**，javdb / javbus 也在这列）。
const LTXSource = domain.JavSourceLTX

// saveLTXMagnets 把 LTX 资源库的链接写进 jav_magnets。
//
// ⚠️ **必须按每条 item 自己的 code 归属**，不能按"这批查的是谁"整体存。
//
// 查的时候是批量（`wantCodes` 一次 20 个），返回的 items 是**这 20 部片的混合
// 结果**，顺序也不保证与请求一致。按第一个 code 整批存过一次，结果把
// MVSH-004、RCTD-772、WAAA-713 的链接全挂到了 SSIS-338 名下 —— 界面上就是
// 「SSIS-338 的 LTX tab 里躺着一堆别的片子的链接」。
//
// 归属规则：item.Code 就是站点的番号，按它回查影片。查不到的跳过
// （jav_magnets 的语义是「某部片的链接」，没有 movie_id 的行是脏数据）。
func (s *Service) saveLTXMagnets(ctx context.Context, res ltx.QueryResult, shares []CommentShareView) {
	if len(shares) == 0 || len(res.Items) == 0 {
		return
	}
	// shares 与 items 是**同序展开**的（见 LTXLinks 里那两层循环），
	// 但为了稳妥还是按 code 分组：一个 item 展开成多条 share，share 本身不带 code。
	type bucket struct {
		movie  *domain.JavMovie
		shares []CommentShareView
	}
	buckets := make(map[string]*bucket, len(res.Items))
	// 先给每个出现的 code 建桶（回查影片）。
	for _, it := range res.Items {
		code := strings.ToUpper(strings.TrimSpace(it.Code))
		if code == "" {
			continue
		}
		if _, ok := buckets[code]; ok {
			continue
		}
		movie, err := s.movies.GetByNumber(ctx, code)
		if err != nil || movie == nil || strings.TrimSpace(movie.ID) == "" {
			buckets[code] = nil // 查不到：标记成 nil，后面跳过
			continue
		}
		buckets[code] = &bucket{movie: movie}
	}
	// 再按 items 的顺序把 share 分进对应的桶。
	shareIdx := 0
	for _, it := range res.Items {
		code := strings.ToUpper(strings.TrimSpace(it.Code))
		n := len(it.Links())
		if n <= 0 {
			continue
		}
		if shareIdx+n > len(shares) {
			break
		}
		if b := buckets[code]; b != nil {
			b.shares = append(b.shares, shares[shareIdx:shareIdx+n]...)
		}
		shareIdx += n
	}

	for _, b := range buckets {
		if b == nil {
			continue
		}
		for _, sh := range b.shares {
			btih := quality.ExtractBtih(sh.URI)
			s.saveMagnet(ctx, b.movie, b.movie.Number, domain.JavSourceLTX, domain.JavMagnet{
				Fingerprint: quality.MagnetFingerprint(btih, sh.URI, sh.Name),
				Btih:        btih,
				Name:        sh.Name,
				SizeText:    sh.SizeText,
				SizeBytes:   sh.SizeBytes,
				HasSize:     sh.HasSize,
				Magnet:      sh.URI,
				Source:      domain.JavSourceLTX,
				// FileCount / HasHD / HasSub 留零值：LTX 站不给这些信号。
				// 角标在读的时候由 quality.DetectTags 从名字现算（见 toMagnetView）。
			})
		}
	}
}

// ltxLinkToShare 把一条 LTX 链接转成「评论区分享」那一档的视图。
//
// 角标走**同一个 quality 判定**（与磁链 tab、评论分享都是同一套），只是
// LTX 恒为 true —— 这站的每一条都是 LTX 修复版，标题里那个 `_LTX_` 只是佐证。
func ltxLinkToShare(link ltx.Link, item ltx.Item) CommentShareView {
	// 名字里带影片标题时，质量判定能认出更多东西（比如标题写了 4K）。
	name := link.Name
	if name == "" {
		name = item.Title
	}
	sizeText, sizeBytes, hasSize := sizeOfLink(link)
	sh := CommentShareView{
		URI:       link.URI,
		Kind:      link.Kind,
		Name:      name,
		SizeText:  sizeText,
		SizeBytes: sizeBytes,
		HasSize:   hasSize,
		// 这一站收录的全是 LTX 版 —— 无条件为真，不靠文件名。
		// 实测有大量条目名字里没有 `_LTX_`（`VDD-211_restored_Jasna_0.11.3.mp4`
		// 这种），用 quality.LTXMarked 会判成非 LTX，然后被出口校验误删。
		LTX:        true,
		FromLTXLib: true,
	}
	if !link.AddedAt.IsZero() {
		sh.Date = link.AddedAt.Format("2006-01-02")
	}
	// 角标：与 toCommentShareView 走同一个函数，只是「来源是评论」这一项取 false
	// —— 这里没有评论正文可看。
	tags := quality.DetectTags(name+" "+item.Title, false, false)
	sh.Resolution = tags.ResolutionLabel()
	sh.ResolutionBadge = tags.ResolutionBadge(sizeBytes)
	sh.Uncensored = tags.Uncensored
	sh.Subtitle = tags.Subtitle
	return sh
}

// sizeOfLink 把站点给的字节数转成展示用的字符串。
func sizeOfLink(link ltx.Link) (text string, bytes int64, has bool) {
	if !link.HasSize || link.SizeBytes <= 0 {
		return "", 0, false
	}
	return quality.FormatSize(link.SizeBytes), link.SizeBytes, true
}

// LTXTestResult 是「LTX 资源库 → 测试连接」的结果。
type LTXTestResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	// Total 是这一站的目录总量（能取到就顺手报出来，作为「真的通了」的硬证据）。
	Total int `json:"total"`
}

// TestLTX 探活：过盾 + 握手 + 取一页目录。
//
// trawlOverride 非空时**用它建一个临时客户端**，不读也不写库里的设置 ——
// 给「测通了再保存」用（见 api.testJavLTX 的注释）。空串则用库里存的那份。
//
// 错误信息各自指向不同的修法，这是它比一句「连接失败」有用的地方：
//   - trawl 连不上 / 没配 → 说地址；
//   - 人机验证/会话问题 → ErrNeedVerify（会自动重试，反复失败才说明代理有问题）；
//   - 协议变了 → 握手/解密失败，那就要更新页面脚本。
func (s *Service) TestLTX(ctx context.Context, trawlOverride string) LTXTestResult {
	trawlURL := strings.TrimSpace(trawlOverride)
	var client *ltx.Client
	if trawlURL != "" {
		// 草稿值：现建一个临时客户端，完全不碰 s.ltxClientCached。
		c, err := ltx.New(ltx.Options{
			BaseURL:    strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLTXBase)),
			TrawlURL:   trawlURL,
			ProxyURL:   s.ltxProxyURL(),
			CookieFile: s.ltxCookieFile(),
		})
		if err != nil {
			return LTXTestResult{Message: err.Error()}
		}
		client = c
	} else {
		c, err := s.ltxClient()
		if err != nil {
			return LTXTestResult{Message: err.Error()}
		}
		if c == nil {
			return LTXTestResult{
				Message: "未配置 trawl：这一站有 Cloudflare 盾 + 人机验证，必须先配它才能取数据",
			}
		}
		client = c
	}

	res, err := client.Items(ctx, 0, 1)
	if err != nil {
		if errors.Is(err, ltx.ErrNeedVerify) {
			return LTXTestResult{Message: "人机验证未通过：检查 trawl 是否在跑、出网代理是否可用"}
		}
		return LTXTestResult{Message: err.Error()}
	}
	return LTXTestResult{OK: true, Message: "连通成功（过盾 + 握手 + 解密正常）", Total: res.Total}
}

// ltxProxyURL 是 LTX 那一档出网用的代理（受「走全局代理」开关控制）。
//
// 抽出来是因为两处要用：常驻客户端（ltxClient）与临时客户端（TestLTX 的草稿值）。
// 各写一遍迟早会有一处漏掉开关判断 —— 而两边判断不一致的表现是
// 「测试连接通了、实际查询却不通」。
func (s *Service) ltxProxyURL() string {
	if s.settings != nil && s.settings.Bool(settings.KeyJavLTXUseProxy) {
		return s.proxyURL()
	}
	return ""
}

// ltxCookieFile 是正常浏览器导出的 LTX 验证 cookie 文件路径。
//
// 默认放在挂载进容器的 data 目录（宿主机 /volume1/docker/mypan/data/ltx_cookies.json）；
// 可用环境变量 MYPAN_LTX_COOKIE_FILE 覆盖。文件不存在时退回原来的 Turnstile 自动过盾。
func (s *Service) ltxCookieFile() string {
	if p := strings.TrimSpace(os.Getenv("MYPAN_LTX_COOKIE_FILE")); p != "" {
		return p
	}
	return "/app/data/ltx_cookies.json"
}

// ————————————————————— 缓存 —————————————————————

// ltxCacheGet 读一次缓存（过期视为未命中）。
func (s *Service) ltxCacheGet(key string) (ltxCacheEntry, bool) {
	s.ltxMu.Lock()
	defer s.ltxMu.Unlock()
	e, ok := s.ltxCache[key]
	if !ok || time.Since(e.fetched) > ltxCacheTTL {
		return ltxCacheEntry{}, false
	}
	return e, true
}

// ltxCachePut 写一次缓存。
func (s *Service) ltxCachePut(key string, e ltxCacheEntry) {
	e.fetched = time.Now()
	s.ltxMu.Lock()
	defer s.ltxMu.Unlock()
	if s.ltxCache == nil {
		s.ltxCache = map[string]ltxCacheEntry{}
	}
	// 简单上限：键是番号组合，正常只有几百个；超过就整块清掉重来 ——
	// 比引入 LRU 简单得多，也不会长期运行慢慢涨到几万条。
	if len(s.ltxCache) > 512 {
		s.ltxCache = map[string]ltxCacheEntry{}
	}
	s.ltxCache[key] = e
}

// ————————————————————— 缓存与后台预热 ————————————————���————

// LTXLinksCached 只读缓存，**不发任何请求**。
//
// 详情页走这一条：命中有就用，没命中的交给后台铺（见 enqueueLTXFetch）。
// 这把它从「打开详情时同步等 trawl」变成「要么立即有、要么稍后自己长出来」——
// 与磁链 (magnetSweepLoop)、评论 (reviewSweepLoop) 同一个思路。
func (s *Service) LTXLinksCached(codes ...string) []CommentShareView {
	key := ltxCacheKeyOf(codes)
	if key == "" {
		return nil
	}
	if e, ok := s.ltxCacheGet(key); ok {
		return e.shares
	}
	return nil
}

// ltxEnabled 报告这一档是否配置可用（配了 trawl）。
func (s *Service) ltxEnabled() bool {
	c, err := s.ltxClient()
	return err == nil && c != nil
}

// ltxCacheKeyOf 把番号列表归一成缓存键（大写、去重、跳过空）。
func ltxCacheKeyOf(codes []string) string {
	var b strings.Builder
	seen := make(map[string]struct{}, len(codes))
	for _, c := range codes {
		c = strings.ToUpper(strings.TrimSpace(c))
		if c == "" {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		b.WriteString(c)
		b.WriteByte('|')
	}
	return b.String()
}

// ltxPending 报告这部片是否还在后台查询队列里。
//
// 详情页据此区分「真的没有 LTX」与「还没查」—— 两者在界面上都是空列表，
// 但含义完全不同（见 MovieDetail.LTXPending）。
func (s *Service) ltxPending(codes ...string) bool {
	key := ltxCacheKeyOf(codes)
	if key == "" {
		return false
	}
	s.ltxQueueMu.Lock()
	defer s.ltxQueueMu.Unlock()
	_, pending := s.ltxQueue[key]
	return pending
}

// enqueueLTXFetch 把「查这部片的 LTX 链接」排进后台队列。
//
// 非阻塞、可重复调用（同一个番号第二次进来会被 queue 里的去重挡掉）。
// 队列由 ltxWarmLoop 消费，见 loops.go。
func (s *Service) enqueueLTXFetch(codes ...string) {
	// 没配 trawl：直接不入队。
	//
	// 队列只有 ltxWarmLoop 会消费，而那个循环在 !ltxEnabled() 时整段 continue。
	// 也就是说没配地址时排进去的东西**永远不会被处理**，只会堆到 256 条上限
	// （详情页每打开一部没缓存的片就加一条）。虽然不会崩，但纯属浪费内存，
	// 而且配置好之后会一次性涌出一大批陈旧的查询。
	//
	// 详情页那边已有同样的判断（catalog.go），这里再挡一道 —— 它是这道队列
	// 的唯一入口，把判断放在入口比散在调用方可靠。
	if !s.ltxEnabled() {
		return
	}
	key := ltxCacheKeyOf(codes)
	if key == "" {
		return
	}
	// 已经在队列里 / 刚查过（10 分钟缓存）就跳过。
	if _, ok := s.ltxCacheGet(key); ok {
		return
	}
	s.ltxQueueMu.Lock()
	if s.ltxQueue == nil {
		s.ltxQueue = make(map[string][]string)
	}
	if len(s.ltxQueue) >= 256 {
		// 上限：说明积压过多，丢掉新来的比无限增长好。
		// 下一次打开详情还会再排一次，不是永久丢失。
		s.ltxQueueMu.Unlock()
		return
	}
	var list []string
	for _, c := range codes {
		if v := strings.ToUpper(strings.TrimSpace(c)); v != "" {
			list = append(list, v)
		}
	}
	if _, dup := s.ltxQueue[key]; !dup {
		s.ltxQueue[key] = list
	}
	s.ltxQueueMu.Unlock()
}

// takeLTXQueue 取走整个队列（后台循环用）。
func (s *Service) takeLTXQueue() [][]string {
	s.ltxQueueMu.Lock()
	defer s.ltxQueueMu.Unlock()
	if len(s.ltxQueue) == 0 {
		return nil
	}
	out := make([][]string, 0, len(s.ltxQueue))
	for _, v := range s.ltxQueue {
		out = append(out, v)
	}
	s.ltxQueue = make(map[string][]string)
	return out
}

// ltxClient 返回 LTX 客户端，设置变化时重建。
//
// 没配 trawl 时返回 (nil, nil)：这一档**整体不可用**，但番号模块的其它部分
// 照常工作 —— 一个可选的展示源不该让整个模块起不来。
func (s *Service) ltxClient() (*ltx.Client, error) {
	if s.settings == nil {
		return nil, errNotReady()
	}
	trawlURL := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLTXTrawlURL))
	if trawlURL == "" {
		return nil, nil
	}
	// 代理：默认开（直连会被判机房 IP，见设置键的注释）。
	// 与 TestLTX 的临时客户端共用同一个判断 —— 见 ltxProxyURL 的注释。
	proxy := s.ltxProxyURL()

	key := strings.Join([]string{
		s.settings.StringAllowEmpty(settings.KeyJavLTXBase),
		trawlURL,
		proxy,
	}, "|")

	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if s.ltxClientCached != nil && s.ltxKey == key {
		return s.ltxClientCached, nil
	}
	// 设置变了：旧客户端连同它那份查询缓存一起丢掉。
	s.ltxClientCached = nil
	s.ltxKey = ""

	client, err := ltx.New(ltx.Options{
		BaseURL:    strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLTXBase)),
		TrawlURL:   trawlURL,
		ProxyURL:   proxy,
		CookieFile: s.ltxCookieFile(),
	})
	if err != nil {
		return nil, err
	}
	s.ltxClientCached, s.ltxKey = client, key
	return client, nil
}
