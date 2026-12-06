package jav

import (
	"context"
	"errors"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"litepan/internal/jav/synopsis"

	"litepan/internal/domain"
	"litepan/internal/jav/cronspec"
	"litepan/internal/settings"
	"litepan/internal/startupwait"
)

// 调度常量。
const (
	// startupDelayAfterAuth 与 tgsubscribe / automation 一致：等首次认证巡检
	// 跑完，再退避一段才启动后台循环，避免和启动高峰抢资源。
	startupDelayAfterAuth = 15 * time.Second
	// cronTick 是 cron 循环的心跳。cron 的粒度是分钟，30 秒一次保证
	// 「某一分钟」一定被看到一次，且不会因为 tick 漂移漏掉边界。
	cronTick = 30 * time.Second
	// sweepTick 是投递对账的间隔。事件回写是主路径，这个是兜底 ——
	// 事件可能因为进程重启而丢，而一条永远停在 running 的尝试会把订阅
	// 卡在「已有推送在等待网盘下载」上，再也推不出东西。
	sweepTick = 60 * time.Second
	// 「给影库铺评论」那一轮的节奏（见 reviewSweepLoop）。
	//
	//   - reviewSweepTick：多久**看一眼**要不要开工。看一眼很便宜（两次时间比较
	//     加一次 SQL），真正决定开不开工的是下面那个 24 小时。
	//   - reviewSweepInterval：**一天最多开始一轮**。铺不完不补时，剩下的明天再说。
	reviewSweepTick     = 30 * time.Minute
	reviewSweepInterval = 24 * time.Hour
	// reviewSweepBatch 是一批铺几部。一批大约十几秒（走 500ms 限流），
	// 批是连续跑的 —— 反正每个请求之间已经被限流拉开了。
	reviewSweepBatch = 20

	// 「给影库里没磁链的片补磁链」那一轮的节奏（见 magnetSweepLoop）。
	//
	// 与铺评论同一套规矩（一天一轮、只在空闲时跑、用户一活跃就收手），
	// 只把批调小：磁链要打**两个**境外站（JAVDB + JAVBUS），一批比评论贵。
	//
	// ⚠️ tick / interval 以前**复用 reviewSweep 那两个常量**，2026-09-30 拆成自己的
	// 名字（值不变）。理由不是洁癖：这两条循环的上游开销差一倍，将来调评论的节奏时
	// 顺手把磁链一起改掉是很容易发生的事，而症状要到「磁链怎么一直没补」才看得出来。
	magnetSweepTick     = 30 * time.Minute
	magnetSweepInterval = 24 * time.Hour
	magnetSweepBatch    = 10
	// magnetSweepOffset 是两条循环之间的错开量，见 magnetSweepOffset 那段说明。
	magnetSweepOffset = 3 * time.Hour

	// ————— 后台避让用户的窗口 —————
	//
	// 上面三个 sweep 循环（评论 / 磁链 / 补简介）共用这一条判据：**用户 d 之内动过
	// 番号功能就不开工；一轮跑到一半用户来了也立刻收手**。
	//
	// 为什么不是原来的 30 秒（`reviewSweepIdle` / `summaryBackfillIdle`）：
	// 那两个值的判据是 `javdb.Client.LastUsedAt`，而它由**所有**上游请求推动 ——
	// 后台自己发的也算。2026-09-30 实测：避让闸门**一次都没触发过**
	// （日志里 `paused (user active)` 零条），而后台从 0 点到 9 点每小时都在跑。
	// 内层那段 `mine = client.LastUsedAt()` 把检验窗口压到了几微秒，而一部片的
	// 补缺链要 138 秒 —— 结构性地永不命中。现在换成 `Service.UserActiveWithin`
	// （只被 HTTP 请求推动，见 Service.userActiveAt 的注释）。
	//
	// 为什么是 5 分钟（不是「随便一个够大的数」）：它必须**盖过一次用户主动刷新**。
	// 「重新获取」排的 refreshLoop 跑的是 `IngestMovie`（带补缺链），预算
	// refreshBudget = 4 分钟、链内 enrichBudget = 3 分钟。用户点一次 → 窗口起算 →
	// 刷新跑完 4 分钟 → 窗口刚好还剩 1 分钟才过期。**调到 4 分钟以下就会出这个毛病**：
	// 刷新一结束窗口立刻过期，后台马上开工，跟刚回到页面的用户抢上游。
	userActivityWindow = 5 * time.Minute

	// sweepUpstreamIdle 是**另一条**判据：上游通道自己闲着吗。
	//
	// 与 userActivityWindow 分开、不合并，是因为两者问的不是一件事：
	// 「上游 30 秒内没人打过」问的是通道凉没凉（含后台自己刚打完的），
	// 「用户 5 分钟内动过」问的是人在不在。合并成一个表达式之后，
	// 任何一方将来要调，另一方会跟着一起变 —— 而这次的教训正是这条判据被写坏了
	// 却看不出来。两条都为真才开工。
	//
	// 值沿用原来那个 30 秒 —— 它本身没问题（后台自己的请求确实把通道占着，
	// 该等），坏的是内层那个 `mine` 写法：它把「用户插进来的请求」也算成自己的。
	// 30 秒这个数本身有依据：`jav_min_interval_ms` 默认 500ms，30 秒是它的 60 倍，
	// 足够把「同一轮里刚发出去的那个请求」等凉。**别拿「一件活有多长」来调它** ——
	// 它问的是通道，不是活。
	sweepUpstreamIdle = 30 * time.Second
)

// startLoops 启动后台循环。
func (s *Service) startLoops(ctx context.Context) {
	if s.settings == nil {
		return
	}
	gate := s.startupGate
	go s.libraryPollerLoop(ctx, gate)
	go s.subscriptionLoop(ctx, gate)
	go s.attemptSweeperLoop(ctx, gate)
	go s.reviewSweepLoop(ctx, gate)
	go s.summaryBackfillLoop(ctx, gate)
	// 详情页点开就调 Hydrate 把这部排进来，消费者是这一个 goroutine（见 hydrate.go）。
	go s.hydrateLoop(ctx)
	// 「重新获取 / 刷新磁链」那两颗按钮排的活（见 refresh.go）。**与上面那个分开**：
	// 那条是串行 + 带冷却的补缺，这条是用户主动点的、不许被冷却挡掉的长活。
	go s.refreshLoop(ctx)
	// 订阅检查（见 check_queue.go）。以前它是同步接口，90 秒必被前端切掉。
	go s.checkLoop(ctx)
	// 给影库里**没有磁链**的片后台补磁链（见 magnetSweepLoop）。
	go s.magnetSweepLoop(ctx, gate)
	// 把库里**已经有的**元数据回写进本地侧车 json（见 sidecarSyncLoop）。
	// 与上面那些不同：它**不打上游**，所以没有避让闸门，也不怕用户在用。
	go s.sidecarSyncLoop(ctx, gate)
	// 给**从没抓过详情**的影片补详情（见 detailBackfillLoop）。
	// 这是全模块唯一一条会大量打上游的后台活：默认关，打开后按每轮时间预算慢慢跑。
	go s.detailBackfillLoop(ctx, gate)
	// 详情页排进来的「查这部片的 LTX 链接」（见 ltxWarmLoop）。
	//
	// 与详情回填相反：**它默认就是开的**（只要配了 trawl）。理由很简单 ——
	// 详情页打开时只读缓存、不现查，没有这条循环，LTX 那一档就永远是空的。
	go s.ltxWarmLoop(ctx, gate)
	// LTX 资源库的**目录驱动入库**（见 ltx_catalog.go）。
	//
	// 与上面那条是两条互补的路：
	//   - ltxWarmLoop：以**本地库**为准，给已有的片补 LTX 链接（量小、见效快）；
	//   - ltxCatalogLoop：以**LTX 站的目录**为准，把站上已确认、而我们库里还没有的
	//     片慢慢拉回来（量大，所以节奏刻意压得很慢，只在没人用的时候挪）。
	//
	// 两条都吃 trawl 那**一个**浏览器池，所以目录这条额外让路：用户在用、或者
	// 逐条扫描刚被限流退避，它整轮都不跑。2026-12-03 那次把 trawl 拖到 OOM
	// 就是「两条路一起抢」的结果。
	go s.ltxCatalogLoop(ctx)
}

// ————————————————————— 详情回填（会打上游）————————————————————

const (
	// detailBackfillTick 醒来看看要不要开工。比 sidecarSyncLoop 密：
	// 它要受「上游闲着 / 用户不在用」两道闸门管，醒来被挡回去是常态。
	detailBackfillTick = 10 * time.Minute

	// detailBackfillBatch 每批向库里要几部。真正截断一轮的是**时间预算**，
	// 这个数只决定「一次 SQL 取多少」，取小了会多几次查库、取大了白占内存。
	detailBackfillBatch = 50

	// detailBackfillGap 每部之间的停顿。
	//
	// ⚠️ 这不是限流本身 —— 限流在 javdb.Client 里（`jav_min_interval_ms` 500ms +
	// `jav_request_gap_ms` 1000ms ≈ 1.8 秒/请求）。这里再歇 300ms 是给**网盘/代理**
	// 这类中间层留余量，也让「用户突然回来」时能更快收手（粒度 = 这一部跑完）。
	detailBackfillGap = 300 * time.Millisecond

	// detailBackfillBudget 兜底预算：设置项没配 / 配成 0 时用这个。
	detailBackfillBudget = 30 * time.Minute

	// detailBackfillMinPending 是「攒够多少部没抓过详情的才值得开工」。
	//
	// 存量补完之后，这条循环每轮醒来都会发现「候选 0 部」而空跑一次
	// （本地 SQL，代价很小，但一天 144 轮全是白醒）。更重要的是**新片入库的节奏**：
	// 榜单 / 影库同步每轮只带进来几部，为三五部就开一轮 30 分钟的活，
	// 会跟用户、跟别的后台链反复抢上游通道 —— 而详情回填本来就不急。
	//
	// 所以攒着：**候选不足这个数就整轮跳过**（连预算都不开始）。
	// 取 200：实测存量那批是一夜 7119 部跑完的（37 部/分钟），
	// 200 部约 6 分钟一轮 —— 既不至于「为几部开一轮」，也不会让新片等太久。
	//
	// 代价（有意）：候选长期停在 199 部时它就一直不动。那种情况只可能出现在
	// 「上游持续少量入库」，而那时**别的链（hydrate 队列）会先处理用户点开的那几部**，
	// 详情页并不缺数据。
	detailBackfillMinPending = 200
)

// detailBackfillLoop 给**从没抓过详情**的影片补一次详情。
//
// # 为什么需要它
//
// 库里 15007 部里 **12813 部的 `raw_json` 是空的** —— 也就是从没抓过详情。
// 榜单刷新与影库同步入库的只有 number/title/cover（列表接口不给详情），
// 于是那批片**缺全部元数据**：演员、简介、导演、片商、系列、评分、时长、标签、
// 预告、剧照。详情页点开只有一张封面和一行标题。
//
// # 为什么不能挂在别处
//
// 它**只能**是后台循环，两个理由：
//
//  1. 一次详情 + 补缺链是几十秒到几分钟，挂在详情页那条路上会让用户干等
//     （hydrate 队列已经承担了「用户点开的那一部」，它一次一部、优先级更高）；
//  2. **绝不能挂在「写侧车」那一步同步抓** —— sidecar.go 的注释写着，那会在
//     后台事件里打 JAVDB 的限流通道，一次批量推送就能触发封号。
//
// # 四道闸门（照抄 summaryBackfillLoop 那一套，外加一道「攒够才开工」）
//
//  1. **默认开**（`jav_detail_backfill_enabled`，2026-10-07 由用户要求从「默认关」改的）：
//     存量那批实测约 3 小时（7119 部 / 37 部每分钟）。原来默认关的理由是
//     「该由用户看过说明再决定」，但那个理由站不住 —— 回填**只影响显示**
//     （演员/简介/剧照/评分），不补的后果就是详情页长期是空的；
//     而下面三道闸门已经足够保守，不会跟用户的浏览抢通道。
//     想省上游配额的人可以随时关掉，下一轮就停；
//  2. **上游闲着**（`sweepUpstreamIdle`）：通道凉了才开工；
//  3. **用户不在用**（`UserActiveWithin`）：一轮跑到一半用户来了立刻收手；
//  4. **攒够才开工**（`detailBackfillMinPending`）：候选不足 200 部就整轮跳过。
//     存量补完之后这条循环每 10 分钟醒一次，不加这道闸门就是每天空跑 144 轮、
//     或者「为榜单带进来的三五部新片开一轮 30 分钟的活」。
//
// 外加**每轮时间预算**（设置项，默认 30 分钟）：到点收手，剩下的留给下一轮。
//
// # 记账
//
// **判据是 `raw_json` 本身**（抓成功就写进去了），但**失败要单独记一笔**：
// `detail_attempts + 1`，到上限就不再进候选。
//
// 为什么不「失败不记账」：上游**根本没有**这部片时（国产/素人，实测真库里
// 那 12813 部里占比不小）它会永远留在候选里，每轮白打一次上游，
// 而「还剩 M 部」这个进度数**永远不会归零** —— 用户分不清「补完了」与「卡住了」。
// 这与简介补缺那边「失败不记账」不同：那条失败多是限流（该重试），
// 这条失败多是「上游没有」（重试无意义）。
func (s *Service) detailBackfillLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	ticker := time.NewTicker(detailBackfillTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if !s.Enabled() || s.movies == nil {
			continue
		}
		if s.settings == nil || !s.settings.Bool(settings.KeyJavDetailBackfillEnabled) {
			continue
		}
		client, err := s.javdbClient()
		if err != nil {
			continue
		}
		// 两条判据语义不同（通道凉没凉 / 人在不在），都要满足，见 loops.go 顶部那段。
		if time.Since(client.LastUsedAt()) < sweepUpstreamIdle {
			continue
		}
		if s.UserActiveWithin(userActivityWindow) {
			continue
		}

		// **攒够才开工**：候选不足 detailBackfillMinPending 就整轮跳过
		// （连预算都不开始）。存量补完之后这里每天都会醒 144 次，
		// 不加这道闸门就是「为几部新片开一轮 30 分钟的活」——见常量那段的说明。
		if !s.detailBackfillReady(ctx) {
			continue
		}

		budget := time.Duration(s.settings.Int(settings.KeyJavDetailBackfillBudgetMin)) * time.Minute
		if budget <= 0 {
			budget = detailBackfillBudget
		}
		s.detailBackfillOnce(ctx, budget)
	}
}

// detailBackfillReady 报告「攒够没」——候选数够不够开一轮。
//
// 抽出来是为了能单独测：闸门写在循环体里的话，用例只能把循环整个跑起来
// （要等 10 分钟的 ticker），而这条判据恰恰是「存量补完之后每天空跑 144 轮」
// 那个毛病的唯一防线。
//
// 查不出来（库出错）时**当成不足**：宁可这轮不跑，也不要拿一个错数去开一轮。
func (s *Service) detailBackfillReady(ctx context.Context) bool {
	if s == nil || s.movies == nil {
		return false
	}
	pending, err := s.movies.CountPendingDetail(ctx)
	if err != nil {
		s.logWarn("jav detail backfill count failed", "err", err)
		return false
	}
	return pending >= detailBackfillMinPending
}

// detailBackfillOnce 跑一轮详情回填，最多花 budget 那么久。
func (s *Service) detailBackfillOnce(ctx context.Context, budget time.Duration) {
	deadline := time.Now().Add(budget)
	done := 0
	stopped := false

	for {
		if time.Now().After(deadline) {
			stopped = true
			break
		}
		if err := ctx.Err(); err != nil {
			return
		}
		// 用户回来了立刻收手：这一轮剩下的留给下一轮（与 summaryBackfillLoop 同）。
		if s.UserActiveWithin(userActivityWindow) {
			stopped = true
			break
		}

		ids, err := s.movies.PendingDetailMovieIDs(ctx, detailBackfillBatch)
		if err != nil {
			s.logWarn("jav detail backfill query failed", "err", err)
			break
		}
		if len(ids) == 0 {
			break // 补完了
		}

		for _, id := range ids {
			if time.Now().After(deadline) {
				stopped = true
				break
			}
			if ctx.Err() != nil {
				return
			}
			if s.UserActiveWithin(userActivityWindow) {
				stopped = true
				break
			}

			// **走 ingestMovieDetailOnly，不走 IngestMovie**：补缺链（简介 / 中文标题）
			// 要打 4~6 个外站、最坏 3 分钟一部，12813 部按它跑是**天级**的活；
			// 而这一步要的是「把 JAVDB 那份详情落库」—— 演员/导演/时长/评分/标签/
			// 剧照/预告全在里面。简介那批由 summaryBackfillLoop 另外慢慢补。
			if _, err := s.ingestMovieDetailOnly(ctx, id); err != nil {
				// 失败**记一笔**（到上限就不再挑它，见 detailMaxAttempts 的注释）——
				// 上游根本没有这部片时，不记就是「每轮白打一次、进度永远不归零」。
				// 记 info 而不是 error：冷门片上游 404 是常态，不是故障。
				s.logInfo("jav detail backfill failed", "id", id, "err", err)
				if berr := s.movies.BumpDetailAttempts(ctx, id); berr != nil {
					s.logWarn("jav detail backfill bump failed", "id", id, "err", berr)
				}
				continue
			}
			done++
			// 每部之间歇一下。它同时也是「用户回来了」的检查点粒度。
			select {
			case <-ctx.Done():
				return
			case <-time.After(detailBackfillGap):
			}
		}
	}

	remaining, err := s.movies.CountPendingDetail(ctx)
	if err != nil {
		// 数不出来不该把这一轮的成果藏起来：报「还剩未知」也要报。
		s.logWarn("jav detail backfill count failed", "err", err)
		remaining = -1
	}
	s.logInfo("jav detail backfill done", "filled", done, "remaining", remaining, "stopped", stopped)
	// remaining < 0 表示数不出来 —— 那种情况不报通知（宁可少报，别报一个假数）。
	if remaining >= 0 {
		s.notifyBackfill(done, remaining, stopped)
	}
}

// ————————————————————— 侧车元数据回写 —————————————————————

const (
	// sidecarSyncInterval 多久回写一轮。
	//
	// 取 1 小时（比 summaryBackfillLoop 的 24 小时密得多）：这条循环**不打上游**，
	// 一轮的代价只有本地磁盘 IO，而「用户刚推完一部、点开详情补到了演员，
	// 侧车立刻跟上」这件事越快越好 —— 那是用户能直接看见的效果。
	sidecarSyncInterval = time.Hour
	// sidecarSyncTick 醒来看看够不够一轮的间隔。
	sidecarSyncTick = 10 * time.Minute
)

// sidecarSyncLoop 把库里**已经有的**元数据回写进本地侧车 json，并顺手补上同目录
// nfo 里缺的元素。
//
// # 为什么需要它
//
// 侧车 json 是**推送那一刻的快照**（sidecar.go 的 writeSidecar 只读本地库、不抓上游），
// 而写它的时候库里可能还没有演员 —— 实测用户挂载目录里 76 份侧车有 22 份
// `actors: []`。库里后来补齐了，侧车却只写一次，**永远不会回写**。
//
// nfo 同理：它是从**本地那份 json** 生成的（见 emby.BuildNFO 的调用点），
// 所以侧车不回写，nfo 里就永远缺演员/导演/时长/评分。
//
// # 与其它后台循环的三处不同
//
//  1. **不打上游**：整条链只读库 + 写本地文件。所以没有限流/封号风险，
//     与「不在写侧车时回头抓上游」那条铁律不冲突（那条禁的是**抓上游**）。
//  2. **不看用户活动**：避让闸门（UserActiveWithin / sweepUpstreamIdle）是为了
//     「别跟用户抢上游通道」。这条不碰上游，用户在用的时候正是最该补齐的时候。
//  3. **走整批那条路**：遍历媒体库目录里的侧车，按番号查库回写 —— 一次遍历覆盖
//     所有部，而不是「按库里的番号逐个 Walk 目录」（几千部 × 几千个文件，跑不完）。
//
// 遍历**只覆盖本地已有的侧车**：那份 json 还在网盘上（推送过但没同步下来）的
// 这一轮够不着，等同步下来自然会被下一轮扫到。
//
// # 记账
//
// 用**单独一列** `sidecar_synced_at`（迁移 0051），不能复用 `enriched_at` ——
// 那个是简介补缺链（要打 4~6 个外站）的候选判据，抢过来会让简介补缺静默失效。
func (s *Service) sidecarSyncLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	var lastRun time.Time
	ticker := time.NewTicker(sidecarSyncTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if !s.Enabled() || s.movies == nil {
			continue
		}
		if !lastRun.IsZero() && time.Since(lastRun) < sidecarSyncInterval {
			continue
		}
		if !s.sidecarSyncEnabled() {
			continue
		}
		lastRun = time.Now()

		s.sidecarSyncOnce(ctx)
	}
}

// RunSidecarSyncNow 立刻跑一轮存量回写（**同步**，跑完才返回）。
//
// 存在的理由与 `strmscrape.JavWallOnlineScrapeByTask` 逐字相同：正主
// `sidecarSyncOnce` 是未导出的，而 `internal/app` 那个真机联调测试（全链条那一条）
// 要能把「每小时那一趟」手动走一遍并**拿到统计**，否则那一段只能靠等。
//
// ⚠️ **不要挂到 HTTP 上** —— 它是「几千部 × 几千个文件」的整批遍历，中间那层反代
// 等不了（与在线刮削那条同一条纪律，见 javwall_online.go 里 502 那段）。
//
// 返回的是 `SidecarSyncResult`（扫到/改写/番号表），失败时 err 非空。
// 没注入 sink（比如没接 strm 模块）时返回零值 —— 与 sidecarSyncOnce 同一条取向。
func (s *Service) RunSidecarSyncNow(ctx context.Context) (SidecarSyncResult, error) {
	s.mu.Lock()
	sync := s.sidecarSyncSink
	s.mu.Unlock()
	if sync == nil {
		return SidecarSyncResult{}, nil
	}
	res, err := sync(ctx, func(number string) (map[string]any, bool) {
		return s.sidecarSyncFields(ctx, number)
	})
	if err != nil {
		return res, err
	}
	// 标题那一条通道**不在** SyncSidecarsFromRepo 里（它的字段清单刻意没有 title，
	// 见下面 sidecarSyncOnce 第 ③ 段的长注释）—— 所以放在这里补跑一遍。
	// 放在这个函数里而不是 `sidecarSyncOnce` 里，是因为它是**这条路的一部分**：
	// 手动那一趟（真机联调测试）与每小时那一趟拿到的统计必须一致。
	res.TitleFixed = s.syncSidecarTitles(ctx, res.Numbers)
	return res, nil
}

// syncSidecarTitles 把「库里那栏中文标题」推给已经存在的侧车（**替换**通道，
// 顺带把 nfo 的 `<title>` / `<sorttitle>` 一起换掉）。返回真的改动了几份。
func (s *Service) syncSidecarTitles(ctx context.Context, numbers []string) int {
	s.mu.Lock()
	sink := s.titleZHSink
	s.mu.Unlock()
	if sink == nil {
		return 0
	}
	fixed := 0
	// 同一个番号只推一次。**不能指望调用方去重**：`SyncSidecarsFromRepo` 现在
	// 是按 `seenNumber` 去过重的，但那是**它**的实现细节 —— 而这里的 sink
	// （`ApplySidecarTitleZHByNumber`）每调一次就**整目录 Walk 一遍**去找侧车，
	// 一个重复番号就是白走一趟全库。去重放在这条路上，代价是几行，收益是
	// 「不管上游给什么，这里都不会重复劳动」。
	done := make(map[string]struct{}, len(numbers))
	for _, number := range numbers {
		if ctx.Err() != nil {
			break
		}
		if _, dup := done[number]; dup {
			continue
		}
		done[number] = struct{}{}
		movie, err := s.movies.GetByNumber(ctx, number)
		if err != nil || movie == nil {
			continue
		}
		// 判据与单部那条通道**同一个** `sidecarTitleZH`（「这一部现在显示的那份标题
		// 是不是中文」）—— 两处各写一遍，「什么时候推标题」迟早出现两套答案。
		zh := sidecarTitleZH(movie)
		if zh == "" {
			continue
		}
		if changed, terr := sink(number, zh); terr != nil {
			s.logWarn("写本地侧车中文标题失败", "number", number, "err", terr)
		} else if changed {
			fixed++
		}
	}
	return fixed
}

// sidecarSyncOnce 跑一轮回写（后台循环那条；统计只进日志）。
func (s *Service) sidecarSyncOnce(ctx context.Context) {
	res, err := s.RunSidecarSyncNow(ctx)
	if err != nil {
		s.logWarn("jav sidecar sync walk failed", "err", err)
		return
	}
	if res.Scanned == 0 && res.Written == 0 {
		return // 没注入 sink（零值）或这一轮没事可做：与原来的早退同一条取向
	}

	// ② 记账：**扫到侧车的那些**记一笔。
	//
	// 为什么只记扫到的：没扫到的分两种 ——「从没推送过」（将来推送时写的是当时的库，
	// 本来就是新的，记不记都行）与「推送过但本地还没同步下来」（那份 json 还在网盘上，
	// **不能记**，记了就永远不会再补）。库里分不出这两种，所以一律不记，等它同步下来
	// 自然会被下一轮扫到。
	synced := 0
	for _, number := range res.Numbers {
		movie, gerr := s.movies.GetByNumber(ctx, number)
		if gerr != nil || movie == nil {
			continue
		}
		if merr := s.movies.MarkSidecarSynced(ctx, movie.ID); merr != nil {
			s.logWarn("jav sidecar sync mark failed", "movie", movie.ID, "err", merr)
			continue
		}
		synced++
	}

	// ③ 标题那一栏单独走的那一趟**已经在 `RunSidecarSyncNow` 里跑完了**（统计是
	//    `res.TitleFixed`）。为什么它不在 `SyncSidecarsFromRepo` 里、为什么必须补这一趟：
	//
	// `SyncSidecarsFromRepo` 走的是 `writeFieldsIntoFile`，而那个函数的字段清单
	// （`sidecarFieldsFor`）里**刻意没有 `title`** —— 标题那条通道是「无条件替换」，
	// 判据与「只补空」不同，两套塞一个函数里必然互相带偏（见 `SidecarTitleByNumber`
	// 那段注释）。代价是：**已经存在的侧车**的 `title` / `nfo <title>` 没有任何一条路
	// 会去修正，除非那一部恰好再被补缺链推一次。
	//
	// 真机后果（2026-10-17 全量审计，556 个目录 / 536 份侧车）：
	//   - 16 份 `json 标题是中文、nfo <title> 还是日文`（冻结在旧状态）；
	//   - 48 份 json 标题**至今是日文** —— 其中 27 份**库里 `title_zh` 已经是中文**，
	//     也就是「译文在库里躺了很久，侧车从没收到过」。
	// 两批都只靠「每小时那一趟」就能修好，不需要用户点任何按钮。
	//
	// 判据与单部那条通道**同一个** `sidecarTitleZH`（「这一部现在显示的那份标题
	// 是不是中文」），走完 `writeFieldIntoFile` 之后 nfo 的 `<title>`/`<sorttitle>`
	// 也会跟着换（那条 switch 里 `case "title"` 就是为这件事加的）。nfo 那条幂等，
	// 所以每轮重复跑不会白刷 mtime。

	// ④ 补缺链刚补到的那批（有 sidecar_synced_at 为空、但侧车不在本地）留给下一轮；
	//    这里只报告，不发通知 —— 它是后台的慢活，通知会变成噪声。
	if res.Scanned > 0 || res.Written > 0 || res.TitleFixed > 0 {
		s.logInfo("jav sidecar sync done", "scanned", res.Scanned, "written", res.Written,
			"marked", synced, "title_fixed", res.TitleFixed)
	}
}

// magnetSweepLoop 给影库里**一颗磁链都没有**的片去上游问一遍，**一天一轮、只在空闲时跑**。
//
// 为什么要它：详情页现在「先显示本地、缺的后台补」，而磁链那档在本地为空时
// 只能排一件活去抓 —— 打开的每一部都要等一趟上游。实测真库 8770 部里
// **6454 部没有磁链**，等用户一部部点开太慢；这里提前把它铺上，点开时本地就有。
//
// 四条规矩（前三条与 reviewSweepLoop 逐字同源，那一套是被真实使用打磨过的）：
//
//  1. **一天最多开始一轮**（下面那个 24 小时判断）；
//  2. **只在空闲时跑**：上游闲着、且用户不在用（userActivityWindow）才开工；
//     跑的中途用户来了立刻收手；
//  3. **把结论记进台账**（jav_magnet_sweeps）—— **「这部确实没有磁链」也是结论**，
//     不记的话那 6454 部每天都会被重新问一遍；失败/连不上**不记**，下一轮还会来；
//  4. **与铺评论错开**（magnetSweepOffset）：两条循环都一天一轮、都抢同一条上游
//     限流通道，同时开工只会互相拖慢。隔几小时再跑，各自都能跑满。
//
// **只补空的**：候选条件是「磁链表里零行」，本地已经有磁链的一律不碰
// （用户明确要求：不为空的不抓）。
func (s *Service) magnetSweepLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	// ⚠️ 两条循环都是「启动后第一个 tick 就开工」，不刻意错开的话会**同时**开跑，
	// 一起抢同一条上游限流通道，谁都跑不快（见常量里那段）。
	// 所以第一轮**额外等 magnetSweepOffset** 才开始，之后照 24 小时一轮。
	started := time.Now()
	var lastRun time.Time
	ticker := time.NewTicker(magnetSweepTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if !s.Enabled() {
			continue
		}
		if lastRun.IsZero() {
			if time.Since(started) < magnetSweepOffset {
				continue // 第一轮等到错开窗口之后再开
			}
		} else if time.Since(lastRun) < magnetSweepInterval {
			continue
		}
		client, err := s.javdbClient()
		if err != nil {
			continue
		}
		// 两条判据，语义不同，**不要合并**：
		//   - 上游通道自己凉了吗（LastUsedAt 含后台自己的请求）；
		//   - 用户在不在用（UserActiveWithin 只被 HTTP 请求推动）。
		// 见 userActivityWindow 那段注释：2026-09-30 之前只有第一条，而它是错的。
		if time.Since(client.LastUsedAt()) < sweepUpstreamIdle {
			continue
		}
		if s.UserActiveWithin(userActivityWindow) {
			continue
		}
		lastRun = time.Now()

		total := 0
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			ids, err := s.magnets.PendingSweepMovieIDs(ctx, magnetSweepBatch)
			if err != nil {
				s.logWarn("jav pending magnet sweep failed", "err", err)
				break
			}
			if len(ids) == 0 {
				break // 铺完了
			}
			for _, id := range ids {
				select {
				case <-ctx.Done():
					return
				default:
				}
				// 用户来了就立刻收手，这一批剩下的不铺了。
				if s.UserActiveWithin(userActivityWindow) {
					s.logInfo("jav magnet sweep paused (user active)", "done", total)
					return
				}
				// Magnets 内部「本地一颗都没有才去上游抓」，而候选本来就是零行的，
				// 所以这里一定会真的问一趟；问完记账走 ingestMagnets 那条路。
				if _, err := s.Magnets(ctx, id, false); err != nil {
					var ae *domain.AppError
					if errors.As(err, &ae) && ae.Code == domain.CodeNotFound {
						// 上游说「这部没有磁链」—— 正常结论，记账走过了，不是失败。
						total++
						continue
					}
					s.logWarn("jav magnet sweep failed", "id", id, "err", err)
				} else {
					total++
				}
			}
		}
		if total > 0 {
			s.logInfo("jav magnet sweep done", "movies", total)
		}
	}
}

// ————————————————————— 评论铺底 —————————————————————

// reviewSweepLoop 给影库里还没抓过评论的片补评论，**一天一轮，只在空闲时段铺**。
//
// 为什么需要它：「评论区分享」与「分享者分享过的影片」这两档**只能看到已经抓过
// 评论的影片** —— 而评论以前只在**点开某部片的详情**时才抓。影库四千多部片，
// 实际有评论的常年只有几十部，于是点开一个分享者，列出来的影片少得莫名其妙。
// 算法没错，是手上没数据。
//
// 两条规矩，都是为了**绝不拖慢正常使用**：
//
//  1. **一天最多开始一轮**（reviewSweepInterval）。醒来只做一件很便宜的事：
//     看看够不够 24 小时、现在闲不闲。
//  2. **只在空闲时铺**：铺评论和用户共用同一条限流通道（对的，对上游的总速率
//     必须有上限），所以上游闲着、且**用户不在用**才开工；一轮跑到一半用户来了
//     也立刻收手 —— 你点开一部片时，绝不会排在后台的请求后面。
//
// 被用户打断的那一轮不补时：剩下的明天再说，反正这是个慢慢长的后台活。
func (s *Service) reviewSweepLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	var lastRun time.Time
	ticker := time.NewTicker(reviewSweepTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		// 番号功能被关掉就不该再往上打 —— 这一档本来就不给看了。
		if !s.Enabled() {
			continue
		}
		// 一天一轮。lastRun 在**开始**时就记：被打断也算用过这一天，
		// 不然后半夜会反复重试。
		//
		// ⚠️ **已知取舍（2026-09-30 记下，未改）**：`paused (user active)` 那条路是
		// `return`，而 lastRun 已经置位 —— 于是「半途被打断」= 这一天作废。
		// 旧闸门从来没生效过（见 userActivityWindow 的注释），所以这条语义从没被真实
		// 使用验过；换成有效的闸门之后，最常见的场景恰恰是「用户白天一直在用 →
		// 每轮都在半途被打断」。
		//
		// 为什么先不改：把它改成「只在正常收尾时置位」会让后半夜反复重试，
		// 而这三条循环**都抢同一条上游通道** —— 重试本身就会把用户的请求挤后。
		// 真出现「连续几天补缺全停」再动，届时改法是给 paused 分支单列一个更短的
		// 重开间隔（而不是删掉这行）。
		if !lastRun.IsZero() && time.Since(lastRun) < reviewSweepInterval {
			continue
		}
		client, err := s.javdbClient()
		if err != nil {
			continue
		}
		// 现在不闲就先不开这一轮，等下一个 tick —— 一天里总有闲的时候。
		// 两条判据的语义不同（通道 vs 人），见 sweepUpstreamIdle 那段。
		if time.Since(client.LastUsedAt()) < sweepUpstreamIdle {
			continue
		}
		if s.UserActiveWithin(userActivityWindow) {
			continue
		}
		lastRun = time.Now()

		// 一轮里分批铺，铺到没有待铺的、或用户来了为止。
		total := 0
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			ids, err := s.reviews.PendingSweepMovieIDs(ctx, reviewSweepBatch)
			if err != nil {
				s.logWarn("jav pending review sweep failed", "err", err)
				break
			}
			if len(ids) == 0 {
				break // 铺完了
			}
			for _, id := range ids {
				select {
				case <-ctx.Done():
					return
				default:
				}
				// 用户来了就立刻收手，这一批剩下的不铺了。
				if s.UserActiveWithin(userActivityWindow) {
					s.logInfo("jav review sweep paused (user active)", "done", total)
					return
				}
				// ensureReviews 内部会在真的问过上游之后 MarkSwept，所以这里只管调。
				if err := s.ensureReviews(ctx, id, true); err != nil {
					// 上游不通是常态（限流、被挡）。没记账 → 它还排在队首，
					// 明天那一轮会先接着它来。
					s.logWarn("jav review sweep failed", "id", id, "err", err)
				} else {
					total++
				}
			}
		}
		if total > 0 {
			s.logInfo("jav review sweep done", "movies", total)
		}
	}
}

// ————————————————————— 媒体库定时同步 —————————————————————

// libraryPollerLoop 到点全量同步媒体库。
//
// 触发方式有两套，**时间点优先**：
//
//   - 「每天这些时刻」列表（设置页的主入口，`jav_library_times`）；
//   - cron 表达式（`jav_library_cron`，老配置的兼容保留，只有时间点为空时才看）。
//
// 优先顺序必须与 config.go 的 nextRunAt 完全一致 —— 那里算出来的是界面上
// 显示的「下次触发」，两边判断不同就会出现「显示 12:00、实际 14:00」。
//
// 形态逐条照 internal/tgsubscribe/websearch_poller.go：两道启动闸 →
// ticker 心跳 → **每 tick 重读设置**（用户在设置页改完，下一 tick 就按新值算，
// 不用重启）→ 表达式变了才重建 Spec → 同一分钟不重复触发。
func (s *Service) libraryPollerLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	var (
		cronKey string
		spec    cronspec.Spec
		nextAt  time.Time
		lastKey string
	)
	ticker := time.NewTicker(cronTick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()

		if !s.settings.Bool(settings.KeyJavLibrarySyncEnabled) {
			continue
		}

		// —— 时间点那一路 ——
		//
		// 写法和订阅调度一模一样：拿当前分钟去比列表。ticker 是 30 秒一跳，
		// 同一分钟里跳两次由 lastKey 挡住。
		//
		// 日历式的「算好 nextAt 再等」在这里没有额外好处：时间点最多就是
		// 一天几十个，逐 tick 比一次字符串比维护 nextAt 的失效逻辑简单得多，
		// 而且用户改完设置在下一跳就生效，不用等旧的 nextAt 到点。
		if daily := s.timeList(settings.KeyJavLibraryTimes); len(daily) > 0 {
			if !hasClock(daily, now.Hour(), now.Minute()) {
				continue
			}
			key := now.Format("200601021504")
			if key == lastKey {
				continue
			}
			lastKey = key
			s.runLibrarySync(ctx, "schedule")
			continue
		}

		// —— cron 那一路（时间点为空时的兼容路径）——
		expr := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLibraryCron))
		if expr != cronKey {
			parsed, err := cronspec.Parse(expr)
			if err != nil {
				// 运行时宽容：表达式写坏了当作「永不触发」继续跑，
				// 不因为用户手抖填错一个字符就停掉整个循环。
				s.markSyncStatus("error", "定时刷新计划的 cron 表达式无效："+expr)
				continue
			}
			spec, cronKey = parsed, expr
			nextAt = time.Time{}
		}
		if nextAt.IsZero() {
			t, ok := spec.Next(now)
			if !ok {
				s.markSyncStatus("error", "该 cron 表达式在可预见的时间内不会触发")
				continue
			}
			nextAt = t
		}
		if now.Before(nextAt) {
			continue
		}

		key := now.Format("200601021504")
		if key == lastKey {
			continue
		}
		lastKey = key
		if t, ok := spec.Next(now); ok {
			nextAt = t
		} else {
			nextAt = time.Time{}
		}

		s.runLibrarySync(ctx, "schedule")
	}
}

// ————————————————————— 订阅调度 —————————————————————

// subscriptionLoop 处理两组互不相干的订阅调度。
//
//   - 「订阅配置」：到点**检查全部订阅**（刷新命中数据），**不推送**。
//     有每日检查时间时按时间点触发；没有时才按「检查间隔（分钟）」反复触发。
//   - 「自动同步在线订阅」：到点**推送**（等价于订阅页的「执行订阅」）。
//
// 分成两组是刻意的：检查是只读的、便宜的、可以频繁跑；推送会真往网盘塞任务、
// 占配额、可能触发风控。绑在一个开关上，用户就没法「先让它每小时检查一遍
// 看看匹配得对不对，但先别推」。
func (s *Service) subscriptionLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	var (
		lastCheckKey    string
		lastPushKey     string
		lastIntervalRun time.Time
	)
	ticker := time.NewTicker(cronTick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()

		hm := now.Format("15:04")
		minKey := now.Format("200601021504")

		// —— 检查 ——
		//
		// 排队而不是跑：一轮检查可能几十分钟（演员订阅几百部，逐部打上游），
		// 同步跑会把整个 tick 循环占住。见 check_queue.go。
		//
		// `s.checkPending() > 0` 是**积压门控**：上一轮还没跑完时跳过这一次触发。
		// 队列本身会按订阅去重（同一订阅不会排两遍），但每轮都白扫一遍
		// jav_subscriptions 没意义，而且积压时再排一批会让「谁先跑」变得难解释。
		if s.settings.Bool(settings.KeyJavSubCheckEnabled) && s.checkPending() == 0 {
			daily := s.timeList(settings.KeyJavSubDailyTimes)
			switch {
			case len(daily) > 0:
				// 设了每日检查时间就以它为准，「检查间隔」被忽略 ——
				// 源码界面上那句提示写的就是这件事。
				if containsString(daily, hm) && minKey != lastCheckKey {
					lastCheckKey = minKey
					s.enqueueAllChecks(ctx)
				}
			default:
				interval := time.Duration(s.settings.Int(settings.KeyJavSubCheckIntervalMin)) * time.Minute
				if interval <= 0 {
					continue
				}
				if lastIntervalRun.IsZero() || now.Sub(lastIntervalRun) >= interval {
					lastIntervalRun = now
					s.enqueueAllChecks(ctx)
				}
			}
		}

		// —— 推送 ——
		if s.settings.Bool(settings.KeyJavSubSyncEnabled) {
			if times := s.timeList(settings.KeyJavSubSyncTimes); containsString(times, hm) && minKey != lastPushKey {
				lastPushKey = minKey
				s.pushAllSubscriptions(ctx)
			}
		}
	}
}

// enqueueAllChecks 把全部启用的订阅排进检查队列（**不跑**，立刻返回）。
//
// 以前这里是 `checkAllSubscriptions`：同步一条条跑完才返回，于是一个 tick 里
// 几十条订阅要跑几十分钟，把整个 tick 循环占住。现在只排队，跑是 checkLoop 的事
// （见 check_queue.go）—— 触发类型仍是 "scheduled"，与用户手点的 "manual" 分开。
//
// 日志说的是**真的排上了几条**：在跑/在队的会被去重挡掉，所以它可能小于订阅总数。
func (s *Service) enqueueAllChecks(ctx context.Context) {
	subs, err := s.subs.ListActive(ctx)
	if err != nil {
		s.logWarn("jav list active subscriptions failed", "err", err)
		return
	}
	queued := 0
	for _, sub := range subs {
		if s.enqueueCheck(sub.ID, "scheduled") {
			queued++
		}
	}
	// 措辞别写「done」：这时一轮都还没跑。被去重挡掉几条也如实说出来。
	s.logInfo("jav scheduled check queued", "subscriptions", len(subs), "queued", queued)
}

// pushAllSubscriptions 对全部启用的订阅执行一次推送。
//
// 并发度由设置控制，默认 2 —— 照搬源码的 PUSH_CONCURRENCY = Semaphore(2)：
// 同时往同一个网盘提交超过两个离线任务正是触发风控的典型姿势。
func (s *Service) pushAllSubscriptions(ctx context.Context) {
	// 这一轮「几点执行的」以**开始**时刻为准：一轮要跑好几分钟（每颗之间还有随机
	// 停顿），拿结束时刻说「14:30 执行了推送任务」会与用户看到的调度时间对不上。
	started := time.Now()
	subs, err := s.subs.ListActive(ctx)
	if err != nil {
		s.logWarn("jav list active subscriptions failed", "err", err)
		return
	}
	limit := s.settings.Int(settings.KeyJavSubConcurrency)
	if limit <= 0 {
		limit = 2
	}
	if limit > 5 {
		limit = 5
	}

	// 每轮每订阅推几部。1 就是源码的行为（一轮一部）；默认 5 见 registry 里的注释。
	batch := s.settings.Int(settings.KeyJavSubPushBatch)
	if batch <= 0 {
		batch = 1
	}

	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var pushed, skipped, failed int
	// failedSubs 是**真失败**的那几条（订阅名 + 原因），给通知正文用。
	// 只留前几条：通知是要一眼扫完的，十几条堆进去等于没写。
	var failedSubs []string

	for _, sub := range subs {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(sub *domain.JavSubscription) {
			defer wg.Done()
			defer func() { <-sem }()

			// 一轮里连着推 batch 部（提交之间自带随机停顿，见 pushBatch）。
			out := s.pushBatch(ctx, sub, batch)
			mu.Lock()
			defer mu.Unlock()
			pushed += out.Pushed
			// 三种结论分开数（判断顺序不能反）：**有真失败就按失败算**，
			// 哪怕这一轮也推出去过几部；都没推出去且没失败才是「无事可做」。
			// 这三者的区别就是通知里那行字的区别，混了用户就得去猜。
			switch {
			case out.Failed:
				failed++
				failedSubs = append(failedSubs, failedNote(sub, out.Reason))
			case out.Pushed == 0:
				skipped++
			}
			if out.Reason != "" {
				s.logInfo("jav auto push skipped", "sub", sub.ID, "reason", out.Reason,
					"pushed", out.Pushed, "idle", !out.Failed && out.Pushed == 0, "failed", out.Failed)
			}
		}(sub)

		// 订阅之间随机间隔，把并发提交在时间上摊开 —— 与源码的
		// sub_interval_min / sub_interval_max 是同一件事。
		s.paceSleep(ctx)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	if err := s.settings.UpdateSilent(ctx, map[string]string{
		settings.KeyJavSubLastPushAt: time.Now().Format(time.RFC3339),
	}); err != nil {
		s.logWarn("jav record last push time failed", "err", err)
	}
	s.logInfo("jav scheduled push done", "pushed", pushed, "skipped", skipped, "failed", failed)
	// 无人值守的一轮，结果要发到通知中心 —— 界面上没人盯着它跑完。
	s.notifyScheduledPush(started, pushed, skipped, failed, failedSubs)
}

// failedNote 把一条失败的订阅写成通知正文里的一行（太长就截断）。
func failedNote(sub *domain.JavSubscription, reason string) string {
	name := strings.TrimSpace(sub.TargetName)
	if name == "" {
		name = "订阅 #" + strconv.FormatInt(sub.ID, 10)
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "未知原因"
	}
	if r := []rune(reason); len(r) > 40 {
		reason = string(r[:40]) + "…"
	}
	return name + "： " + reason
}

// paceSleep 在两次推送之间睡一段随机时长。
func (s *Service) paceSleep(ctx context.Context) {
	lo := s.settings.Int(settings.KeyJavSubIntervalMinSec)
	hi := s.settings.Int(settings.KeyJavSubIntervalMaxSec)
	if lo <= 0 && hi <= 0 {
		return
	}
	if hi < lo {
		hi = lo
	}
	secs := lo
	if hi > lo {
		secs = lo + rand.Intn(hi-lo+1)
	}
	if secs <= 0 {
		return
	}
	timer := time.NewTimer(time.Duration(secs) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// ————————————————————— 投递对账 —————————————————————

// attemptSweeperLoop 兜底对账停在 running 的投递尝试。
//
// 事件回写是主路径，但事件会因为进程重启而丢。一条永远停在 running 的尝试
// 会让 HasRunningAttempt 恒为真 —— 那条订阅此后**再也推不出任何东西**，
// 而界面上只显示「已有推送在等待网盘下载」。这个循环就是防那种死锁。
//
// 判定用的是「跑了太久」，不看网盘的真实状态：查网盘要账号凭据、要配额，
// 而且不同驱动的查询接口千差万别。一个足够长的超时能覆盖绝大多数情况，
// 而误判的代价只是「本来会成功的推送被记成超时」—— 比永久卡死轻得多。
func (s *Service) attemptSweeperLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	// 内置下载器要拉完整个种子才算完，给 6 小时；网盘离线上限通常也在几小时量级。
	const stuckAfter = 6 * time.Hour

	ticker := time.NewTicker(sweepTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()

		running, err := s.attempts.ListRunning(ctx)
		if err != nil {
			s.logWarn("jav list running attempts failed", "err", err)
			continue
		}
		for _, a := range running {
			if now.Sub(a.CreatedAt) < stuckAfter {
				continue
			}
			if err := s.attempts.Finish(ctx, a.ID, domain.JavAttemptFailed,
				"等待网盘下载超时"); err != nil {
				s.logWarn("jav finish stuck attempt failed", "attempt", a.ID, "err", err)
			}
			if a.PushRecordID > 0 {
				if err := s.records.MarkFailed(ctx, a.PushRecordID, "等待网盘下载超时"); err != nil {
					s.logWarn("jav mark record failed", "record", a.PushRecordID, "err", err)
				}
			}
			s.logInfo("jav attempt timed out", "sub", a.SubscriptionID, "attempt", a.ID)
		}

		// —— 顺带清僵尸运行记录 ——
		//
		// 检查挪到后台之后，正常情况下每一轮都会走到 runs.Finish，这个集合应当是空的。
		// 它非空只有两种可能：进程被杀在跑的中途，或者**从前那种同步接口被前端 abort**
		// （那种情况下 Finish 写不进去，行会永远停在 running —— 2026-10-02 排查
		// 「检查经常超时」时，失败的那几次恰恰在库里查不出来，就是这么来的）。
		//
		// 判据用 checkBudget（比链的物理上限宽），所以不会误伤真正在跑的那一轮：
		// 那种行是**进程内存里**的活，本进程刚建的，started_at 不会超。
		runs, rerr := s.runs.ListRunning(ctx)
		if rerr != nil {
			s.logWarn("jav list running runs failed", "err", rerr)
			continue
		}
		for _, run := range runs {
			if now.Sub(run.StartedAt) < checkBudget {
				continue
			}
			if err := s.runs.Finish(ctx, run.ID, domain.JavRunFailed, 0, 0,
				"检查未完成（进程中断或请求被中断）"); err != nil {
				s.logWarn("jav finish stuck run failed", "run", run.ID, "err", err)
				continue
			}
			s.logInfo("jav run timed out", "sub", run.SubscriptionID, "run", run.ID)
		}
	}
}

// ————————————————————— 工具 —————————————————————

// timeList 读一个 HH:MM 时间点列表。
func (s *Service) timeList(key string) []string {
	return s.stringList(key)
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// hasClock 判断「这个时刻」在不在时间点列表里。
//
// 不走 `now.Format("15:04")` 再比字符串：设置页允许存 8:05 这种不补零的写法，
// 而 Format 出来的是 08:05 —— 一比就对不上，表现是「设了 8:05，从来没在 8:05 跑过」。
// parseClock 两边都认。
func hasClock(list []string, hour, minute int) bool {
	for _, raw := range list {
		if h, m, ok := parseClock(raw); ok && h == hour && m == minute {
			return true
		}
	}
	return false
}

// markSyncStatus 记一次同步状态，供设置页显示。
func (s *Service) markSyncStatus(status, message string) {
	if s.settings == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.settings.UpdateSilent(ctx, map[string]string{
		settings.KeyJavLibrarySyncStatus:  status,
		settings.KeyJavLibrarySyncMessage: message,
	}); err != nil {
		s.logWarn("jav mark sync status failed", "err", err)
	}
}

// ————————————————————— 剧情简介后台回填 —————————————————————

const (
	// summaryBackfillInterval 一天一轮：这是个慢慢长起来的后台活，
	// 而两家源都有反爬（jav321 连打会 301），抢着跑只会两头不讨好。
	summaryBackfillInterval = 24 * time.Hour
	// summaryBackfillBatch 每批几部。一部的开销是 1~2 次请求（jav321 是搜索 + 详情），
	// 加上同站 defaultGap(1.2s)，一批 40 部大概两三分钟 —— 够长但不至于占满一整天的窗口。
	summaryBackfillBatch = 40
	// summaryBackfillTick 醒来看看够不够一轮的间隔。与评论铺开同一个节奏。
	summaryBackfillTick = 10 * time.Minute
)

// summaryBackfillLoop 给影库里**还没有简介**的片去别的站补一段。
//
// 为什么需要它：JAVDB 的 summary 大面积是空的（实测用户库 8574 部里只有 435 部有），
// 而这批片的 nfo 里「剧情简介」就永远空着。`IngestMovie` 里已经挂了一处补缺
// （以后每次抓详情都会顺手补），但**存量那几千部不会自己再被详情过一次** ——
// 这个循环专门扫尾巴。
//
// 三条规矩照抄评论铺开那一套（那一套是被真实使用打磨过的）：
//
//  1. **一天最多开始一轮**；
//  2. **只在空闲时跑**：上游闲着、且用户不在用（userActivityWindow）才开工，
//     一轮跑到一半用户来了立刻收手；
//  3. **成功才记账**：补到了写 `summary_source`，问过但没有也写（空串表示"问过"）——
//     两者都不会再被挑中。**失败不记账**：失败多半是限流，记了就再也不会试。
//
// 避让判据的来历见 userActivityWindow 与 sweepUpstreamIdle 那两段注释：
// 2026-09-30 之前这里用的是 `LastUsedAt` + 30 秒，实测**一次都没生效过**。
//
// ⚠️ 本循环是**全项目仅有的两个补缺链入口之一**（另一个是 hydrate 队列）——
// 用户点出来的路径 2026-09-30 起全部不跑补缺链了（见 catalog.go 里那几处注释）。
// 所以这条循环是「简介 / 中文标题」能不能慢慢补齐的**唯一希望**，它被避让闸门
// 挡掉是可以的（明天再来），但它自己不能因为没人开工而废掉 —— 改动这里时留意。
func (s *Service) summaryBackfillLoop(ctx context.Context, gate <-chan struct{}) {
	if !startupwait.Ready(ctx, gate) {
		return
	}
	if !startupwait.Delay(ctx, startupDelayAfterAuth) {
		return
	}

	var lastRun time.Time
	ticker := time.NewTicker(summaryBackfillTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if !s.Enabled() || s.movies == nil {
			continue
		}
		if !lastRun.IsZero() && time.Since(lastRun) < summaryBackfillInterval {
			continue
		}
		client, err := s.javdbClient()
		if err != nil {
			continue
		}
		// 两条判据，语义不同，见 sweepUpstreamIdle 那段注释。
		if time.Since(client.LastUsedAt()) < sweepUpstreamIdle {
			continue
		}
		if s.UserActiveWithin(userActivityWindow) {
			continue
		}
		if len(s.enrichers(RouteDefault)) == 0 {
			continue
		}
		lastRun = time.Now()

		total, hit := 0, 0
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			ids, err := s.movies.PendingSummaryMovieIDs(ctx, summaryBackfillBatch)
			if err != nil {
				s.logWarn("jav pending summary backfill failed", "err", err)
				break
			}
			if len(ids) == 0 {
				break // 都问过一遍了
			}
			for _, id := range ids {
				select {
				case <-ctx.Done():
					return
				default:
				}
				// 用户来了立刻收手，这一批剩下的明天再说。
				if s.UserActiveWithin(userActivityWindow) {
					s.logInfo("jav summary backfill paused (user active)", "done", total)
					return
				}
				found, err := s.backfillSummary(ctx, id)
				if err != nil {
					// 不记账 → 下轮还从它开始。
					s.logWarn("jav summary backfill failed", "id", id, "err", err)
					continue
				}
				total++
				if found {
					hit++
				}
			}
		}
		if total > 0 {
			s.logInfo("jav summary backfill done", "checked", total, "filled", hit)
		}
	}
}

// backfillSummary 给一部片补简介。返回是否真的补到了。
//
// 番号从**库里那行**取（`number` 字段），不解析标题 —— 影库里 title 可能被用户改过。
//
// 这是**后台**那条每小时回填循环的入口：动记账（enriched_at / summary_attempts）、
// 用默认预算（enrichBudget）。判据与内核都在 backfill.go 的 backfillMovie 里 ——
// 与「在线刮削」那条路（BackfillLibraryMovie）**共用同一个内核**，
// 所以两处补出来的东西不会分家。
func (s *Service) backfillSummary(ctx context.Context, movieID string) (bool, error) {
	movie, err := s.movies.Get(ctx, movieID)
	if err != nil {
		return false, err
	}
	if movie == nil {
		return false, nil
	}
	// 路由档位：这条是**后台路**，靠库里的 `Type`（后台挑出来的都是抓过详情的，
	// 所以 type 可信 —— 与在线刮削那条拿不到 type 的路正好相反，见 RouteInput）。
	// 番号形状仍然优先（FC2 前缀 / 欧美点分型 不靠 type 也认得出）。
	route := RouteOf(RouteInput{
		Number:    strings.TrimSpace(movie.Number),
		MovieType: strings.TrimSpace(movie.Type),
	})
	return s.backfillMovie(ctx, movie, route, enrichBudget, true)
}

// missingForMovie 看这部片缺哪些**可补**的字段。
//
// 时长与导演只有 javbus 有，简介两家有 —— 缺什么都不影响这一次查找，
// 能补到几项就补几项。
func missingForMovie(m *domain.JavMovie, hasActors bool) synopsis.Missing {
	return synopsis.Missing{
		Summary: strings.TrimSpace(m.Summary) == "",
		// 中文标题：库里还没有就去要一个（与「补缺」的其它项不同，它**另存一列**，
		// 不动现有的 title —— 见 synopsis.FieldPatch.TitleZH）。
		TitleZH:     strings.TrimSpace(m.TitleZH) == "",
		ReleaseDate: strings.TrimSpace(m.ReleaseDate) == "",
		Duration:    m.Duration <= 0,
		Director:    strings.TrimSpace(m.DirectorName) == "",
		Maker:       strings.TrimSpace(m.MakerName) == "",
		// 演员只在**一个都没有**时才补（不是合并两边的演员表：同名不同人、
		// 顺序也会乱，那是另一件事，这一版不做）。
		Actors: !hasActors,
		Tags:   len(m.Tags) == 0,
	}
}

// applyPatch 把补到的字段写进影片记录。**只动 patch 里真有的那几项**，
// 其余保持库里原样（那正是 synopsis.Enrich「只填缺的」的延续）。
//
// 演员是关联表（jav_movie_actors），所以单独走一次 ReplaceMovieActors ——
// 只在**一个都没有**时才做（missingForMovie 已经判过）。
//
// # `title_zh` 那一栏有一条额外规矩：**中文不被非中文顶掉**（2026-10-17）
//
// 这一栏的语义是「**另存的中文标题**」，而补缺链那几家（dmm / missav / airav /
// avsox / freejavbt / javbus）给的标题**多半是日文**，走的却是同一个字段。
// 于是「库里本来有中文、这一轮补到一份日文」时，无条件覆盖等于**把中文扔掉**：
// 库里那一列变日文、侧车那条判据（`sidecarTitleZH`）随之判不出中文，
// nfo 也就再也修不回来 —— 真机 ABF-387 就是这个形状。
//
// 所以判据与 `sidecarTitleZH` **同一条**（`sidecarTitleZHFrom`）：
// 新来的那份能过闸（AI 译文 / 本身是中文）才覆盖；过不了闸而库里那份已经是
// 可用的中文，就**留着库里那份**。两边都判不出中文时照常写入（那正是要拿去翻译的原文）。
//
// ⚠️ 丢掉那份日文**不损失信息**：日文原名本来就在 `Title` / `OriginTitle` 两栏里，
// 而这一栏的读者（侧车 / nfo 的 `<title>`）要的是能读的中文。
func applyPatch(m *domain.JavMovie, p synopsis.FieldPatch, linked []*domain.JavActor) {
	if p.TitleZH != "" {
		// 新来的这份能当译文用吗？
		if sidecarTitleZHFrom(p.TitleZH, p.Source) != "" || sidecarTitleZH(m) == "" {
			m.TitleZH = p.TitleZH
			m.TitleZHSource = p.Source
		}
	}
	if p.Summary != "" {
		m.Summary = p.Summary
		m.SummarySource = p.Source
	}
	if p.ReleaseDate != "" {
		m.ReleaseDate = p.ReleaseDate
	}
	if p.DurationMin > 0 {
		m.Duration = p.DurationMin
	}
	if p.Director != "" {
		m.DirectorName = p.Director
	}
	if p.Maker != "" && strings.TrimSpace(m.MakerName) == "" {
		m.MakerName = p.Maker
	}
	if len(p.Tags) > 0 {
		m.Tags = p.Tags
	}
	if len(p.Actors) > 0 && len(linked) == 0 {
		// 补到的演员在别站只有名字（javbus 的 `/star/xxx` 里那串是它自己的 id，
		// 与 JAVDB 的演员 id 不是一套）——所以**只记名字、不建关联**：
		// 拿别站的 id 去建关联会让头像与演员页指到错误的人。
		// 这里只把名字拼进标签之外的地方没有意义，所以演员这一项在有 id 的源
		// 出现之前**不动**（missing 那边也只在完全没有时才来，见 missingForMovie）。
		_ = p.Actors
	}
}
