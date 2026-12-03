package jav

// LTX 链接的后台预热。
//
// # 为什么要后台跑
//
// 查一部片的 LTX 链接要经 trawl 走一遍浏览器（握手 + 查询，热会话约 1 秒，
// 冷启动要过盾十几秒）。把它挂在「打开详情」这个请求上，实测整条详情 23 秒、
// `?refresh=1` 时 40 秒 —— 用户看到的就是「打不开 / 特别慢」。
//
// 而那一步的数据与「用户点开哪部片」无关，完全可以预铺。所以：
//
//	详情页     → 只读缓存（LTXLinksCached），命中就用、没命中排队列
//	ltxWarmLoop → 消费队列，慢慢查，查完写进同一份缓存
//
// 与 magnetSweepLoop / reviewSweepLoop 是同一个思路，区别只在于
// **队列是详情页喂的**，不是它自己扫库 —— 只查用户真看过的片，
// 不给全库 5000 部平白多打一轮上游。

import (
	"context"
	"strings"
	"litepan/internal/domain"
	"errors"
	"time"

	"litepan/internal/jav/ltx"
)

const (
	// ltxWarmTick 两次扫描队列之间的间隔。
	//
	// 队列是「用户点过的片」，量很小（一个人一次翻十部就算多），
	// 所以间隔不用太密；2 秒足够让刚点开的那部在切到「LTX 链接」tab 前就备好。
	ltxWarmTick = 2 * time.Second

	// ltxWarmRoundBudget 一轮最多跑多久。
	//
	// 与 hydrateLoop 同一种保护：队列里堆了几十部时不至于一直占着 trawl
	// （它只有一个浏览器池，占太久别的请求会排队）。
	ltxWarmRoundBudget = 90 * time.Second

	// ltxWarmBackoff 查失败后的退避。
	//
	// 失败多半是「trawl 没起 / 代理断了」，那时连续重试只会一直打日志。
	// 退避一次就能让日志安静下来，而用户下次打开详情还会重新排队。
	ltxWarmBackoff = 2 * time.Minute
)

// ltxWarmLoop 消费详情页排进来的 LTX 查询队列。
//
// 三道闸门与会打上游的那些循环一致：启动闸门 → 上游空闲 → 用户不在用。
// 后两条是必要的：trawl 只有 1 个浏览器池，用户在翻页时抢它的会很卡。
func (s *Service) ltxWarmLoop(ctx context.Context, gate <-chan struct{}) {
	if gate != nil {
		select {
		case <-ctx.Done():
			return
		case <-gate:
		}
	}
	ticker := time.NewTicker(ltxWarmTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		// 没配 trawl 就别空转：队列会一直堆，但配置好之后自然会消化。
		if !s.ltxEnabled() {
			continue
		}
		// 用户正在用 → 让路。与 magnetSweepLoop 同一个判据：
		// trawl 只有一个浏览器池，抢它的会让用户正在看的页面变卡。
		if s.UserActiveWithin(userActivityWindow) {
			continue
		}
		if !s.ltxWarmOnce(ctx, ltxWarmRoundBudget) {
			// 这一轮有失败：退避，别连着打。
			select {
			case <-ctx.Done():
				return
			case <-time.After(ltxWarmBackoff):
			}
			continue
		}
		// 队列空了 → 顺带铺一轮全库（见 ltxSweepOnce）。
		//
		// 「用户点过的先铺、空闲时再铺全库」是这个循环的分工：
		// 上面那条把用户刚点开的片秒级备好；这里趁没人用，慢慢把剩下的补上。
		// 5500 部 × 约 1 秒 ≈ 1.5 小时跑完一轮，之后每部每天重查一次
		// （站方的「待确认 → 已确认」是随时变的）。
		s.ltxSweepOnce(ctx, ltxSweepBatch, ltxSweepBudget)
	}
}

// ————————————————————— 全库兜底扫描 —————————————————————

const (
	// ltxSweepBatch 一次从库里取几部去查。
	//
	// 20 是权衡：一次查 20 个番号只发**一个** trawl 请求（query 接口本来
	// 就支持 wantCodes 批量），比一部一个请求省太多；而 20 部的响应也不大。
	ltxSweepBatch = 20

	// ltxSweepBudget 一次扫描最多占多久。
	//
	// 必须远小于 ltxWarmTick 的间隔感受：用户一回来就该立刻收手
	// （循环里每部都查一次 UserActiveWithin）。
	ltxSweepBudget = 120 * time.Second

	// ltxSweepRecheckAfter 一部片查过之后多久再重查。
	//
	// 站方的「待确认 → 已确认」是随时变的，而确认之后才有链接。
	// 一天一次足够：再密也只是重复打人家的站。
	ltxSweepRecheckAfter = 24 * time.Hour

	// ltxSweepGap 是**批次之间的间隔**。
	//
	// ⚠️ 2026-12-03 加，起因是一次真实事故：群晖库 14318 部，后台一轮接一轮
	// 无间隔地打，LTX 站回「请求过于频繁，请一分钟后再试」，而代码不理会
	// retry_after 继续打 —— 最终把 trawl 拖到 OOM（Exited 137），
	// 用户点「测试连接」直接 504。
	//
	// 4 秒一批（每批 20 部）= 每分钟 15 个请求。14318 部约 48 分钟扫完一轮，
	// 慢是慢，但不会打垮站方，也不会把自己唯一的浏览器池拖死。
	ltxSweepGap = 4 * time.Second

	// ltxSweepBatchesPerRound 是**一轮最多跑几批**。
	//
	// 与 ltxSweepGap 一起构成节奏：一轮最多 20 批（400 部、约 80 秒），
	// 跑完就退出，等下一个 tick 再来。这样「用户随时可能进来」这件事
	// 不会被一整轮长任务挡住太久。
	ltxSweepBatchesPerRound = 20

	// ltxSweepRateBackoff 是站点限流但**没给 retry_after** 时的兜底等待。
	ltxSweepRateBackoff = 5 * time.Minute
)

// ltxSweepOnce 取一批「还没查过 / 查得太旧」的片子去问 LTX 站。
//
// 与 magnetSweepLoop 同一个思路，但**判据是「查过没有」而不是「有没有链接」**：
//   - 磁链那条看的是 `mag_jav` 零行（因为磁链表有数据就是有）；
//   - 这里看的是「上一次查的时间」—— 一条链接都没有也可能是查过了
//     （那部片 LTX 站确实没收录），不能因此每轮都重查。
//
// 只存**已确认**的：QueryCodes 已经把 pending/missing/waiting 过滤掉了
// （见 ltx/items.go），所以走到 saveLTXMagnets 的都是站方确认过的。
func (s *Service) ltxSweepOnce(ctx context.Context, batch int, budget time.Duration) {
	// 限流退避还没到期：这一轮直接跳过（见 ErrRateLimited 的注释）。
	if until := s.ltxSweepPausedUntil(); !until.IsZero() && time.Now().Before(until) {
		return
	}
	if batch <= 0 {
		batch = ltxSweepBatch
	}
	deadline := time.Now().Add(budget)
	// n 数这一轮跑了几批（用于 ltxSweepBatchesPerRound 的上限判断，
	// 也用于限流日志里报进度）。
	n := 0
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if time.Now().After(deadline) {
			return
		}
		// 用户来了就立刻收手，剩下的下次再铺。
		if s.UserActiveWithin(userActivityWindow) {
			return
		}

		movies, err := s.movies.PendingLTXSweep(ctx, batch, ltxSweepRecheckAfter)
		if err != nil {
			s.logWarn("jav ltx sweep query failed", "err", err)
			return
		}
		if len(movies) == 0 {
			return // 全库都查过了
		}

		// 一批一次查询：LTX 的 query 接口支持 wantCodes 批量，
		// 20 个番号只花一次 trawl 往返。
		codes := make([]string, 0, len(movies)*2)
		for _, m := range movies {
			if v := strings.TrimSpace(m.Number); v != "" {
				codes = append(codes, v)
			}
			if v := strings.TrimSpace(m.NumberLetter); v != "" {
				codes = append(codes, v)
			}
		}
		if len(codes) == 0 {
			return
		}

		started := time.Now()
		shares, err := s.LTXLinks(ctx, codes...)
		if err != nil {
			// —— 限流 ——
			//
			// ⚠️ 这是 2026-12-03 那次事故的直接原因，必须**立刻停一轮**：
			// 站点明确回了「请一分钟后再试」并给了 retry_after，继续打只会
			// 让窗口越来越长，最终把 trawl 拖到 OOM（群晖实测：trawl 被杀，
			// 用户点「测试连接」就 504）。
			//
			// 本机 416 部 30 秒扫完，看不出问题；群晖 14318 部要打 700 多轮，
			// 必然触发。尊重 retry_after 是唯一正确的做法。
			var rl *ltx.ErrRateLimited
			if errors.As(err, &rl) {
				wait := rl.RetryAfter
				if wait <= 0 {
					wait = ltxSweepRateBackoff
				}
				// 按 retry_after 退化到「这一轮不再扫」，并把等待时长记到
				// s.ltxSweepPauseUntil —— 下一轮 tick 醒来若还没到点就直接跳过。
				s.ltxMu.Lock()
				s.ltxSweepPauseUntil = time.Now().Add(wait)
				s.ltxMu.Unlock()
				s.logWarn("jav ltx sweep rate-limited, pausing",
					"wait", wait.String(), "movies_done", n)
				return
			}
			if errors.Is(err, ltx.ErrNeedVerify) {
				s.logWarn("jav ltx sweep needs verification", "err", err.Error())
			} else {
				s.logWarn("jav ltx sweep failed", "err", err.Error())
			}
			return
		}
		// 无论查到没查到，都要**记账**：不然下一轮还会取到同一批。
		s.markLTXChecked(ctx, movies)
		n++
		s.logInfo("jav ltx sweep ok",
			"movies", len(movies), "links", len(shares),
			"elapsed_ms", time.Since(started).Milliseconds())

		// —— 每轮批数上限 ——
		//
		// 一轮扫满预算（120 秒）意味着连着打了上百个请求。改成「一轮最多几批」，
		// 剩下的留到下一轮 tick —— 有节奏地铺，而不是一口气把人家站点打疼。
		if n >= ltxSweepBatchesPerRound {
			s.logInfo("jav ltx sweep round done", "batches", n)
			return
		}

		// —— 批次之间的间隔 ——
		//
		// 站点没有公开的 QPS 限制，实测「打快了就限流」。4 秒一批 ≈ 每分钟 15 个
		// 请求，对 14318 部来说约 48 分钟扫完一轮 —— 慢，但不会把站方和 trawl 打垮。
		select {
		case <-ctx.Done():
			return
		case <-time.After(ltxSweepGap):
		}
	}
}

// ltxSweepPausedUntil 读「限流退避到什么时候」（零值 = 没在退避）。
func (s *Service) ltxSweepPausedUntil() time.Time {
	s.ltxMu.Lock()
	defer s.ltxMu.Unlock()
	return s.ltxSweepPauseUntil
}

// markLTXChecked 记下这批片子「刚查过 LTX」。
//
// 存进 jav_magnets 的 fetched_at 不合适（没有链接的片子不会产生行），
// 所以单独用一个轻量的记录：复用已有的 magnet sweeps 台账语义太绕，
// 这里直接在 configs 之外的内存 map + 库里的一个时间戳列。
//
// 实现上走 `JavMovieRepository.MarkLTXChecked`（见 domain 接口）；
// 它只写一个 `ltx_checked_at` 时间列，不产生额外表。
func (s *Service) markLTXChecked(ctx context.Context, movies []*domain.JavMovie) {
	if len(movies) == 0 {
		return
	}
	ids := make([]string, 0, len(movies))
	for _, m := range movies {
		if m != nil && strings.TrimSpace(m.ID) != "" {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	if err := s.movies.MarkLTXChecked(ctx, ids); err != nil {
		s.logWarn("jav mark ltx checked failed", "count", len(ids), "err", err)
	}
}

// ltxWarmOnce 跑一轮。返回 false 表示这一轮遇到失败（调用方据此退避）。
func (s *Service) ltxWarmOnce(ctx context.Context, budget time.Duration) bool {
	batch := s.takeLTXQueue()
	if len(batch) == 0 {
		return true
	}
	deadline := time.Now().Add(budget)
	ok := true
	for _, codes := range batch {
		if time.Now().After(deadline) {
			// 超预算：剩下的塞回队列，下一轮再跑（不是丢弃）。
			s.requeueLTX(codes)
			continue
		}
		started := time.Now()
		shares, err := s.LTXLinks(ctx, codesWithDummy(codes)...)
		if err != nil {
			// ErrNeedVerify 不清队列：那是「trawl 会话需要重建」，与这一部无关。
			if !errors.Is(err, ltx.ErrNeedVerify) {
				s.logWarn("jav ltx warm failed",
					"codes", joinCodes(codes),
					"elapsed_ms", time.Since(started).Milliseconds(),
					"err", err.Error())
			}
			ok = false
			continue
		}
		s.logInfo("jav ltx warm ok",
			"codes", joinCodes(codes),
			"links", len(shares),
			"elapsed_ms", time.Since(started).Milliseconds())
	}
	return ok
}

// requeueLTX 把没跑到的番号塞回队列。
func (s *Service) requeueLTX(codes []string) {
	key := ltxCacheKeyOf(codes)
	if key == "" {
		return
	}
	s.ltxQueueMu.Lock()
	defer s.ltxQueueMu.Unlock()
	if s.ltxQueue == nil {
		s.ltxQueue = make(map[string][]string)
	}
	if _, dup := s.ltxQueue[key]; !dup {
		s.ltxQueue[key] = codes
	}
}

// codesWithDummy 只是让可变参数调用更直白（Go 支持切片展开，这里保留是为了可读）。
func codesWithDummy(codes []string) []string { return codes }

// joinCodes 把番号拼成一行给日志看。
func joinCodes(codes []string) string {
	out := ""
	for i, c := range codes {
		if i > 0 {
			out += ","
		}
		out += c
	}
	return out
}

