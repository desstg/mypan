package jav

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"litepan/internal/domain"
	"litepan/internal/jav/javdb"
	"litepan/internal/jav/ltx"
	"litepan/internal/jav/quality"
	"litepan/internal/settings"
)

// LTX 资源库的**目录驱动**入库（2026-12 加）。
//
// # 它解决什么
//
// 原来后台那条 LTX 扫描是「以本地库为准」的：从 `jav_movies` 取待查的片，
// 把这批番号发给 LTX 站批量查（见 ltx_warm.go）。于是 LTX 站收录、
// 而我们库里没有的片**永远不会进来** —— LTX tab 只能显示两边的交集。
//
// 这一条反过来：按 `/api/items` 翻页遍历 LTX 站的目录，把**已确认**的条目
// 逐条写进本地库（没有就新建影片），再把它的链接落库、打上 has_ltx。
//
// # 为什么必须「慢」和「让路」
//
// 这个站的取数要过 Cloudflare + Turnstile，全部经 trawl 的**一个**浏览器，
// 而 trawl 还是别的模块（avmoo 那套）在用的。2026-12-03 那次把 trawl 拖到
// OOM 就是这个原因。所以这里的三条硬规矩：
//
//  1. **用户在用就不跑**（`UserActiveWithin`），只在空闲窗口里挪；
//  2. 一次只取一页、页与页之间隔 60 秒；一轮最多 3 页就收手；
//  3. 逐条扫描的扫描线（offset）**落库**：重启之后接着走，不从头再来一遍。
//
// # 与另一条扫描的关系
//
// 优先让「逐条查库」那条跑：它只查我们已有的片，量小、见效快。
// 只有它这一轮已经「全库都查过了」（没有待查的），目录驱动才开始工作。
const (
	// ltxCatalogPageSize 一页取多少条。站点实测支持 offset/limit，
	// 100 条一次约 1.2 秒（热态）；取 50 是为了单页失败时损失更小。
	ltxCatalogPageSize = 50

	// ltxCatalogTick 是**每一页之间**的间隔。慢一点没关系 —— 这是一次性的
	// 补库工作，跑一晚上也无所谓；抢资源把 trawl 拖死才是真事故。
	ltxCatalogTick = 60 * time.Second

	// ltxCatalogPagesPerRound 一轮最多翻几页。跑完就退回去等下一轮，
	// 中间留出足够长的安静期（见 ltxCatalogLoop）。
	ltxCatalogPagesPerRound = 3

	// ltxCatalogBudget 一轮的时间预算。取页属于重活（过盾 + 解密），
	// 到点收手，剩下的留到下一轮。
	ltxCatalogBudget = 3 * time.Minute

	// ltxCatalogBackoff 是「这一页失败了」之后歇多久。用指数退避会更复杂，
	// 而这里的失败几乎只有两种：限流（站点会明确告诉我们等多久）与 trawl 抽风，
	// 固定 10 分钟足够让两者自愈。
	ltxCatalogBackoff = 10 * time.Minute
)

// ltxCatalogResult 是一次翻页的统计。
type ltxCatalogResult struct {
	// Offset 是这一页的起始位置；Total 是站点报的目录总数。
	Offset, Total int
	// Items 是这一页拿到的条目数；Confirmed 是其中「已确认」的。
	Items, Confirmed int
	// Created 是**新建**的影片数（原来库里没有）。
	Created int
	// Links 是落库的链接条数。
	Links int
	// Done 表示这一轮已经翻到目录末尾（扫描线归零，下一轮从头来）。
	Done bool
}

// errLTXNotConfigured 表示「这一档没配好（没有 trawl 地址）」，不是故障。
//
// 后台循环看到它要**安静跳过**：这是默认状态（绝大多数部署不会配 trawl），
// 当成错误处理就是每 10 分钟一条 warn，纯噪音。
var errLTXNotConfigured = errors.New("LTX 未配置：需要先在设置里填 trawl 地址")

// LTXCatalogStep 处理目录的一页（按当前扫描线推进）。
//
// 抽成导出方法是给「手动跑一页」用的（设置页那个测试按钮/排查时用）；
// 后台循环也调它，行为完全一致。
func (s *Service) LTXCatalogStep(ctx context.Context) (ltxCatalogResult, error) {
	return s.LTXCatalogStepAt(ctx, s.ltxCatalogProgress(), true)
}

// LTXCatalogStepAt 处理目录里**指定偏移**的那一页。
//
// advance=false 表示**不推进扫描线** —— 给「每轮先扫一遍目录头部」用：
// 头部那一页只是去捞新条目，扫描线该往前走还是得往前走。
//
// 为什么要单独开这个口子（2026-12-10）：站点的新条目是加在目录**最前面**的
// （`/api/items` 按最新在前），而深度扫描的扫描线是从头往后单调推进、
// 走到 `total` 才归零。站点当时有 7572 条、每轮推进 150 条 —— 要 50 轮
// （十几个小时到一天多，取决于被用户活动打断多少次）才回头看一眼头部。
// 表现就是「LTX 页很多天没有新内容」，可站点天天在加。
//
// 所以现在每轮的第一页固定取 offset 0（见 ltxCatalogRound），只写库、
// 不动扫描线；代价是这一页里已有的片会被重复 upsert 一次（几十毫秒）。
func (s *Service) LTXCatalogStepAt(ctx context.Context, offset int, advance bool) (ltxCatalogResult, error) {
	// 单测会注入假目录（testLTXCatalog），那时不需要真客户端。
	var client *ltx.Client
	if s.testLTXCatalog == nil {
		c, err := s.ltxClient()
		if err != nil {
			return ltxCatalogResult{}, err
		}
		client = c
	}
	// ⚠️ **必须判 nil**：`ltxClient()` 在「没配 trawl」时回的是 (nil, nil)，
	// 那是设计（这一档整体不可用，别的功能照常）。原先这里直接往下用，
	// 于是后台循环一开跑就 nil 指针 panic —— 而 panic 在 goroutine 里会
	// **带走整个进程**（2026-12-06 实测：全新实例启动一分钟后进程直接消失，
	// 日志里只有一段 panic 栈）。
	if client == nil && s.testLTXCatalog == nil {
		return ltxCatalogResult{}, errLTXNotConfigured
	}

	res, err := s.ltxCatalogPage(ctx, client, offset, ltxCatalogPageSize)
	if err != nil {
		return ltxCatalogResult{}, err
	}

	out := ltxCatalogResult{Offset: offset, Total: res.Total, Items: len(res.Items)}
	for _, it := range res.Items {
		// 只收**已确认**的：待确认/缺资源/等待中的条目站方不给链接，
		// 收进来只会是一排没有链接的空卡片（口径与 QueryCodes 一致）。
		if it.Pending || it.Missing || it.Waiting {
			continue
		}
		if strings.TrimSpace(it.Code) == "" {
			continue
		}
		out.Confirmed++

		movie, created, err := s.ensureCatalogMovie(ctx, it)
		if err != nil {
			s.logWarn("jav ltx catalog upsert failed", "code", it.Code, "err", err)
			continue
		}
		if created {
			out.Created++
		}
		// 旧版接口：resources[].link 直接内联，saveCatalogLinks 一步落库。
		directLinks := it.Links()
		out.Links += s.saveCatalogLinks(ctx, movie, it)

		// 新版接口（2026-12-30 起）：resources 只给 id/name/type/size/pending，
		// link 为空，真实链接必须用 {code, resourceId} 调 /api/resources/claim 领取。
		// 只对「没有内联链接、有可领资源、且库里还没有任何 LTX 磁链」的片领，
		// 避免重复消耗每日配额（匿名档 60 条/天）。
		if len(directLinks) == 0 && client != nil && !s.ltxClaimPaused() && len(it.ClaimableResources()) > 0 {
			has, herr := s.movieHasLTXMagnets(ctx, movie)
			if herr != nil {
				s.logWarn("jav ltx claim check existing failed", "code", it.Code, "err", herr)
			} else if !has {
				got, cerr := s.claimCatalogLinks(ctx, client, movie, it)
				if cerr != nil {
					var q *ltx.ErrClaimQuota
					if errors.As(cerr, &q) {
						until := time.Now().Add(time.Hour)
						if q.Quota != nil && q.Quota.ResetAt > 0 {
							until = time.UnixMilli(q.Quota.ResetAt)
						}
						s.pauseLTXClaimUntil(until)
						s.logInfo("jav ltx claim paused: daily quota exhausted", "until", until.Format("2006-01-02 15:04"), "err", cerr)
					} else if errors.Is(cerr, ltx.ErrNeedVerify) {
						s.logWarn("jav ltx claim needs verification", "code", it.Code, "err", cerr)
					} else {
						s.logWarn("jav ltx claim failed", "code", it.Code, "err", cerr)
					}
				} else {
					out.Links += got
				}
			}
		}
	}

	// 推进扫描线。站点没给 total 时按「这一页拿满了就还没到底」判断。
	next := offset + len(res.Items)
	if res.Total > 0 && next >= res.Total {
		out.Done = true
		next = 0 // 一轮走完，下一轮从头开始（站方会有新增）
	} else if len(res.Items) == 0 {
		out.Done = true
		next = 0
	}
	// advance=false（扫头部那一页）**不写扫描线**：它只是去捞新条目，
	// 不该把深度扫描的进度搅乱。
	if advance {
		s.setLTXCatalogProgress(ctx, next)
	}
	return out, nil
}

// ltxCatalogPage 取目录的一页。测试用 ltxCatalogFetch 注入假数据。
func (s *Service) ltxCatalogPage(ctx context.Context, client *ltx.Client, offset, limit int) (ltx.QueryResult, error) {
	if s.testLTXCatalog != nil {
		return s.testLTXCatalog(ctx, offset, limit)
	}
	if client == nil {
		return ltx.QueryResult{}, errLTXNotConfigured
	}
	return client.Items(ctx, offset, limit)
}

// ltxCatalogProgress 读扫描线。
func (s *Service) ltxCatalogProgress() int {
	if s.settings == nil {
		return 0
	}
	n := s.settings.Int(settings.KeyJavLTXCatalogOffset)
	if n < 0 {
		return 0
	}
	return n
}

func (s *Service) setLTXCatalogProgress(ctx context.Context, offset int) {
	if s.settings == nil {
		return
	}
	_ = s.settings.UpdateSilent(ctx, map[string]string{
		settings.KeyJavLTXCatalogOffset: strconv.Itoa(offset),
	})
}

// ensureCatalogMovie 找到这部片；没有再按 LTX 站给的信息建一条。
//
// id 用**番号本身**：LTX 站不给 JAVDB 的短 id，而我们后续要按 id 打开详情、
// 挂磁链、进订阅 —— 番号是唯一稳定且不会撞车的标识（JAVDB 的 id 是 5 位
// base62，`SSIS-338` 这种不会碰撞）。
//
// 只填 LTX 站确实给了的字段：标题、中文标题、封面、日期、片商、评分。
// 简介/演员/时长这些它不给 —— **留空**，交给后台补缺链慢慢补，
// 而不是编一个看起来像真的的值。
func (s *Service) ensureCatalogMovie(ctx context.Context, it ltx.Item) (*domain.JavMovie, bool, error) {
	code := strings.ToUpper(strings.TrimSpace(it.Code))
	movie, err := s.movies.GetByNumber(ctx, code)
	if err == nil && movie != nil && strings.TrimSpace(movie.ID) != "" {
		return movie, false, nil
	}
	rec := &domain.JavMovie{
		ID:          code,
		Number:      code,
		Title:       strings.TrimSpace(it.Title),
		TitleZH:     strings.TrimSpace(it.TitleZH),
		CoverURL:    javdb.NormalizeListCover(strings.TrimSpace(it.Cover)),
		ReleaseDate: strings.TrimSpace(it.Date),
		MakerName:   strings.TrimSpace(it.Maker),
		Score:       it.Score,
	}
	if err := s.movies.Upsert(ctx, rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// saveCatalogLinks 把这一条目的链接落库，返回写入条数。
//
// 与 saveLTXMagnets 同一套字段拼法（那条路是「按番号批量查」用的，这里是
// 「按目录条目」），区别只在来源：两边都是 domain.JavSourceLTX。
func (s *Service) saveCatalogLinks(ctx context.Context, movie *domain.JavMovie, it ltx.Item) int {
	n := 0
	for _, link := range it.Links() {
		uri := strings.TrimSpace(link.URI)
		if uri == "" {
			continue
		}
		btih := quality.ExtractBtih(uri)
		sh := ltxLinkToShare(link, it)
		if s.saveMagnet(ctx, movie, movie.Number, domain.JavSourceLTX, domain.JavMagnet{
			Fingerprint: quality.MagnetFingerprint(btih, uri, sh.Name),
			Btih:        btih,
			Name:        sh.Name,
			SizeText:    sh.SizeText,
			SizeBytes:   sh.SizeBytes,
			HasSize:     sh.HasSize,
			Magnet:      uri,
			Source:      domain.JavSourceLTX,
			DateText:    sh.Date,
		}) {
			n++
		}
	}
	return n
}

// ltxCatalogLoop 是目录驱动的后台循环。
//
// 三条让路规矩（按顺序判）：
//  1. 用户正在用 → 整轮不跑；
//  2. 此刻的上游通道不闲（逐条扫描还在干活 / 刚被限流）→ 不跑；
//  3. 一轮只翻 ltxCatalogPagesPerRound 页，然后歇一大段时间。
func (s *Service) ltxCatalogLoop(ctx context.Context) {
	// 启动先歇一会儿：开机那一阵是用户最容易在操作的时候。
	select {
	case <-ctx.Done():
		return
	case <-time.After(ltxCatalogTick):
	}

	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.ltxCatalogRound(ctx); err != nil {
			s.logWarn("jav ltx catalog round failed", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(ltxCatalogBackoff):
			}
			continue
		}
		// 一轮跑完，长歇。翻页是长期补库，不需要抢在别人前面。
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * ltxCatalogTick):
		}
	}
}

// ltxCatalogRound 跑一轮：**先看一眼目录头部，再推进深度线**。
//
// 页数预算仍是 ltxCatalogPagesPerRound 页，但第 1 页与后面几页的分工不同：
//
//	第 1 页 → 固定 offset 0，取目录**最新**的那 50 条（不推进扫描线）
//	第 2 页起 → 按扫描线往后推进（补历史库）
//
// 为什么要这样（2026-12-10）：站点的新条目是加在目录**最前面**的，
// 而扫描线是从头往后单调推进、走到 total 才归零。站点 7572 条、
// 每轮推进 150 条 —— 要 50 轮（十几个小时到一天多，还常被用户活动打断）
// 才轮到看一眼头部，表现就是「LTX 页很多天没有新内容」，可站点天天在加。
//
// 头部那一页会重复写已有的片（一次 upsert 几十毫秒），代价远小于「看不到新片」。
func (s *Service) ltxCatalogRound(ctx context.Context) error {
	deadline := time.Now().Add(ltxCatalogBudget)

	// 第 1 页：目录头部（最新加入的条目）。不推进扫描线。
	if s.ltxCatalogIdle() {
		if _, err := s.runCatalogPage(ctx, 0, false); err != nil {
			return err
		}
	}

	// 余下预算推进深度线。页与页之间仍隔 ltxCatalogTick（60 秒）——
	// 这条 2026-12-03 定下的规矩不变：别把 trawl 那一个浏览器池占满。
	for page := 1; page < ltxCatalogPagesPerRound; page++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil
		}
		if !s.ltxCatalogIdle() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(ltxCatalogTick):
		}

		stop, err := s.runCatalogPage(ctx, s.ltxCatalogProgress(), true)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
	return nil
}

// runCatalogPage 取一页、落库、记日志。
//
// stop 表示这一轮该就此收手：到底了 / 没配 trawl / 被限流 / 需要重新过盾。
func (s *Service) runCatalogPage(ctx context.Context, offset int, advance bool) (bool, error) {
	res, err := s.LTXCatalogStepAt(ctx, offset, advance)
	if err != nil {
		// 没配 trawl：安静跳过（这是默认状态，不是故障）。
		if errors.Is(err, errLTXNotConfigured) {
			return true, nil
		}
		// 限流与「过人机验证失败」都**不算错误**：它们在告诉你「现在别打」，
		// 上一轮歇一会儿再来就是。当成错误只会把日志刷满。
		var rl *ltx.ErrRateLimited
		switch {
		case errors.As(err, &rl):
			s.logInfo("jav ltx catalog paused by rate limit", "retry_after", rl.RetryAfter)
			return true, nil
		case errors.Is(err, ltx.ErrNeedVerify):
			// 带上具体原因：是 Turnstile 失败、解验证码超时，还是等待页面就绪超时。
			s.logInfo("jav ltx catalog paused: need verify", "err", err)
			return true, nil
		}
		return true, err
	}
	s.logInfo("jav ltx catalog page", "offset", res.Offset, "total", res.Total,
		"items", res.Items, "confirmed", res.Confirmed, "created", res.Created, "links", res.Links)
	return res.Done, nil
}

// ltxCatalogIdle 判断「现在该不该跑目录」。
//
// 两个闸门：
//   - 用户活动：与后台其它循环同一条判据（`UserActiveWithin`），
//     用户正在翻页/搜索时不抢 trawl；
//   - 逐条扫描：那条路量小见效快，只有它「这一轮已经没活干」时才轮到目录。
func (s *Service) ltxCatalogIdle() bool {
	if s.UserActiveWithin(userActivityWindow) {
		return false
	}
	if until := s.ltxSweepPausedUntil(); !until.IsZero() && time.Now().Before(until) {
		return false
	}
	return true
}
