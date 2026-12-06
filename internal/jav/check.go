package jav

import (
	"context"
	"strings"
	"time"

	"litepan/internal/domain"
	"litepan/internal/jav/quality"
)

// matcherVersion 会写进每次运行记录。改匹配规则时把它一起改掉，
// 这样「同一份候选为什么上个月是匹配的、这个月不是」有据可查。
const matcherVersion = "v1"

// CheckResult 是一次订阅检查的结论。
type CheckResult struct {
	RunID int64 `json:"run_id"`
	// MatchedCount 是**磁链**粒度的命中数（同一部片的多条磁链各算一次），
	// 用来看「这一轮有多少条资源可用」。
	MatchedCount int `json:"matched_count"`
	// MatchedMovies 是**影片**粒度的命中数：符合当前条件的影片有几部。
	//
	// 订阅卡片上那个「检：N」用的是它 —— 用户问的是「有几部」，不是「几条磁链」。
	// 演员订阅尤其明显：一部片挂五条磁链，用户看到的应该是 1 部。
	MatchedMovies int             `json:"matched_movies"`
	RejectedCount int             `json:"rejected_count"`
	Movies        int             `json:"movies"`
	Candidates    []CandidateView `json:"candidates"`
	Message       string          `json:"message"`
}

// CandidateView 是一条候选的对外形态。
type CandidateView struct {
	ID          int64    `json:"id"`
	MovieID     string   `json:"movie_id"`
	MovieNumber string   `json:"movie_number"`
	MovieTitle  string   `json:"movie_title"`
	MagnetName  string   `json:"magnet_name"`
	MagnetURI   string   `json:"magnet_uri"`
	SizeText    string   `json:"size_text"`
	SizeBytes   int64    `json:"size_bytes"`
	ReleaseDate string   `json:"release_date"`
	QualityTags []string `json:"quality_tags"`
	Score       []int64  `json:"resource_score"`
	Matched     bool     `json:"matched"`
	PushOK      bool     `json:"push_ok"`
	PreDownload bool     `json:"predownload"`
	Attempted   bool     `json:"attempted"`
	Reasons     []string `json:"rejection_reasons"`
	ReasonsText []string `json:"rejection_reasons_text"`
	// Resolution 是档位名（高清/超清），参与排序与洗版判定。
	Resolution string `json:"resolution"`
	// ResolutionBadge 是角标文案：4K / UHD / HD。与磁链卡片用的是同一套
	// （quality.Tags.ResolutionBadge），免得同一个档位在两处显示得不一样。
	ResolutionBadge string `json:"resolution_badge"`
	Uncensored      bool   `json:"uncensored"`
	Subtitle        bool   `json:"subtitle"`
	SourceLabel     string `json:"source_label"`
	CodecLabel      string `json:"codec_label"`
	// FromComment 表示这颗资源来自**影片评论区的用户分享**，而不是 JAVBUS 磁链表。
	// 候选弹窗上标一下 —— 那个弹窗回答的正是「为什么挑了这颗」，
	// 而「它是评论里来的、条件被放宽过」是这个答案的一半。
	FromComment bool `json:"from_comment"`
	// LTX 表示这颗资源是 LTX 修复版。
	// 与 Uncensored / Subtitle 一样是「这颗资源是什么」的角标，不参与打分。
	// 判据见 quality.LTXMarked：链接自带的文件名、展示名、或评论正文任一命中。
	LTX bool `json:"ltx"`
}

// CheckSubscription 跑一轮订阅检查。
//
// 逐条对应源码 subscriptions.SubscriptionCheckService.run_check：
// 解析目标 → 判影片 → 判磁链 → 落候选 → 预下载兜底 → 刷新状态。
//
// ⚠️ **这是个后台入口，不许接在 HTTP 处理器上。**
//
// 它内部的写库（磁链 Upsert、候选 Create、runs.Finish、MarkChecked）全部吃调用方
// 这个 ctx。从前它挂在同步接口上，而这一轮实测 7 秒~707 秒、远超前端 90 秒的请求
// 超时（web/src/api/client.ts 的 defaultRequestTimeoutMs）—— 前端一 abort，
// ctx 就取消，**后面的写库全废**：候选落不下去、`last_checked_at` 不更新，
// 而 run 行是用同一个 ctx 建的、Finish 也写不进去，于是库里留一堆
// `status='running'` 的僵尸行，「超时」在库里根本看不出来。
//
// 现在只有两个调用方，都从**不随请求取消**的 ctx 进来：
//   - checkLoop（check_queue.go，用户点「检查」与调度器都走它）；
//   - 单测与外部脚本的同步调用（它们自己控制 ctx）。
//
// HTTP 层只调 CheckSubscriptionAsync / CheckStatus。
func (s *Service) CheckSubscription(ctx context.Context, id int64, trigger string) (*CheckResult, error) {
	sub, err := s.subs.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	runID, err := s.runs.Create(ctx, &domain.JavRun{
		SubscriptionID: id,
		TriggerType:    orDefault(trigger, "manual"),
		MatcherVersion: matcherVersion,
	})
	if err != nil {
		return nil, err
	}

	res, movies, err := s.runCheck(ctx, sub, runID)
	if err != nil {
		_ = s.runs.Finish(ctx, runID, domain.JavRunFailed, 0, 0, err.Error())
		_ = s.subs.MarkError(ctx, id, err.Error())
		return nil, err
	}

	if ferr := s.runs.Finish(ctx, runID, domain.JavRunCompleted, res.MatchedCount, res.RejectedCount, ""); ferr != nil {
		s.logWarn("jav finish run failed", "run", runID, "err", ferr)
	}
	res.RunID = runID
	// 订阅上存的是**影片数**（卡片上「检：N」读的就是它）；运行记录里那对
	// 匹配/拒收数仍然是磁链粒度，两者不冲突，各答各的问题。
	if merr := s.subs.MarkChecked(ctx, id, time.Now(), res.MatchedMovies); merr != nil {
		s.logWarn("jav mark checked failed", "sub", id, "err", merr)
	}
	if rerr := s.refreshStatus(ctx, sub, movies); rerr != nil {
		s.logWarn("jav refresh status failed", "sub", id, "err", rerr)
	}
	return res, nil
}

func (s *Service) runCheck(ctx context.Context, sub *domain.JavSubscription, runID int64) (*CheckResult, []*domain.JavMovie, error) {
	movies, listID, err := s.resolveTargetMovies(ctx, sub)
	if err != nil {
		return nil, nil, err
	}

	bm, ba, bl := s.blacklistCriteria(ctx)
	criteria := criteriaOf(sub, bm, ba, bl)

	res := &CheckResult{Movies: len(movies), Candidates: []CandidateView{}}
	// 预下载兜底用：记住每部影片里「匹配上但推不了」的最优候选。
	bestRejected := map[string]*domain.JavCandidate{}

	// 本轮已经落过的资源指纹。唯一索引是 (check_run_id, resource_fingerprint)，
	// 撞上时 INSERT 会报错、那条候选就丢了 —— 而**谁留下**取决于两条路的先后。
	// 评论那一条排在磁链之后，所以「既在 JAVBUS 又在评论里」的那颗留下的是 JAVBUS 版。
	//
	// 键必须是 ResourceFingerprint（唯一索引建在它上），不是 MagnetFingerprint。
	seenFP := map[string]struct{}{}

	// 开「评论区链接」时，先按订阅解析一次推送目标、看它支不支持 ed2k。
	//
	// 一次检查只算一次（不是每条候选一次）：Capabilities 是**纯本地查表**
	// （offlinedownload/service.go 的 Capabilities → driver.OfflineDownloadCapabilities），
	// 不发任何网盘请求，但也没必要在一个循环里调几百遍。
	//
	// 判出来是为了「提前知道推不动」：能推 ed2k 的今天只有 115，内置下载器与
	// 另外几个驱动都只认 magnet / http。不预判的话，每条 ed2k 都会在推动时
	// 被 chooseProvider 拒掉、留一条失败记录、还占掉几次重试名额。
	ed2kOK := true
	if sub.IncludeCommentLinks {
		ed2kOK = s.targetSupportsEd2k(ctx, sub)
	}

	for _, mv := range movies {
		actorIDs, aerr := s.actorIDsOf(ctx, mv.ID)
		if aerr != nil {
			s.logWarn("jav load movie actors failed", "movie", mv.ID, "err", aerr)
		}

		movieOK, movieReasons := quality.MovieOK(criteria, quality.MovieInfo{
			ID: mv.ID, Number: mv.Number, ReleaseDate: mv.ReleaseDate, Categories: mv.Tags,
		}, actorIDs, listID)
		// 影片粒度单独记一个数：卡片上那句「检：N」问的是**符合条件的有几部片**，
		// 不是有几条磁链 —— 同一部片挂五条磁链，用户看到的还应该是 1 部。
		if movieOK {
			res.MatchedMovies++
		}

		// ⚠️ **影片就不合格时，整部跳过，连磁链都不去抓。**
		//
		// 一条磁链要成为候选，前提是它所属的影片先合格（`buildCandidate` 里
		// `Matched: movieOK`、`PushOK: movieOK && pushOK`）—— 所以影片不合格时
		// 抓磁链**一个候选都不会多**，纯属白烧上游请求。
		//
		// 而这是**演员订阅耗时的大头**：实测「鮫島」一轮 189 秒里约 140 秒在这里
		// （296 部逐部打 JAVDB + JAVBUS，走 500ms 限流）。演员订阅的日期窗
		// 默认只开到当年 1 月 1 日，一部高产演员的作品表里**大多数片子都在窗外** ——
		// 也就是说这 140 秒里绝大部分是在给「永远不会被推的片」问磁链。
		//
		// 跳过的是**本轮的抓取**，不是数据：本地已经有磁链的片照旧走下面那一段
		// （`ensureMagnets` 本地有就不打上游），所以已有候选的呈现方式一个字节都没变。
		// 评论区那条路也在跳过范围外 —— 它只读本地库、一个请求都不发，
		// 而且「评论里有人分享过」恰恰更常出现在这些老片上（见下面那段注释）。
		//
		// 判据与 emit 里的 `cand.Matched` 同源（都是 movieOK），所以不会出现
		// 「这里跳过了、那边其实还能出候选」的分家。
		//
		// ⚠️ **连带影响：影片不合格的片不再产生「被拒」候选行**，于是运行记录里
		// 那个 rejected_count 会明显变小（实测「鮫島」从 3279 掉到 0）。
		// 它只是**磁链粒度的拒收数**，界面上从来没有展示过（只有 `matched_count`
		// 被前端读，见 types/jav.ts），所以这个变化对用户可见的部分没有影响 ——
		// 但查日志时别把它当成「检查坏了」。
		candidateOK := movieOK || sub.IncludeCommentLinks
		if candidateOK {
			emit := func(mg *domain.JavMagnet, allowUnknown bool) {
				cand := s.buildCandidate(criteria, sub, mv, mg, movieOK, movieReasons, allowUnknown)
				if cand == nil {
					return
				}
				// 目标网盘推不了 ed2k 的那批：仍然落成候选（用户要在候选弹窗里
				// 看到「评论区有这条」），但标成推不了 —— 自动推送就不挑它，
				// 也不会在推送记录里留下一串「网盘不支持」的失败记录。
				if !ed2kOK && uriScheme(mg.Magnet) == javKindEd2k {
					cand.PushOK = false
					cand.RejectionReasons = append(cand.RejectionReasons, quality.ReasonTargetUnsupported)
				}
				if _, dup := seenFP[cand.ResourceFingerprint]; dup {
					return
				}
				seenFP[cand.ResourceFingerprint] = struct{}{}
				// 候选必须挂在**本轮**运行上：唯一索引是 (check_run_id, 指纹)，
				// 挂错 run 会让重跑检查时全部撞唯一键、一条也写不进去。
				cand.CheckRunID = runID
				if _, cerr := s.candidates.Create(ctx, cand); cerr != nil {
					// 内存去重之后这里再撞唯一键已不是常态，可能是真的写库故障 ——
					// 记一条，别再像从前那样静默丢掉。
					s.logWarn("jav create candidate failed", "sub", sub.ID, "movie", mv.ID, "err", cerr)
					return
				}
				if cand.Matched {
					res.MatchedCount++
					if !cand.PushOK {
						if cur, ok := bestRejected[mv.ID]; !ok || betterCandidate(cand, cur) {
							bestRejected[mv.ID] = cand
						}
					}
				} else {
					res.RejectedCount++
				}
			}

			magnets, merr := s.ensureMagnets(ctx, mv)
			if merr != nil {
				// 一部片抓不到磁链不该中断整轮检查：演员订阅里有几百部，
				// 其中几部两个来源都没有资源是常态。
				s.logWarn("jav ensure magnets failed", "movie", mv.ID, "code", mv.Number, "err", merr)
				// 但**开了评论区链接之后不能再整部跳过** —— 磁链抓不到是常态，
				// 而评论里有人分享过恰恰是这些片子里更常见的事。评论那一轮只读本地库，
				// 一个上游请求都不发，跳过它等于白白丢掉这批候选。
				if !sub.IncludeCommentLinks {
					continue
				}
				magnets = nil
			}

			for _, mg := range magnets {
				// 磁链表那条路：语义一个字节都不动（两个来源的条目在这里形状一致，
				// 来源站名只留在 jav_magnets.source 上，不进候选表）。
				//
				// ⚠️ 但**元数据缺失怎么判**要按来源分（2026-12-07 补）：
				// `jav_magnets` 里躺着的不只是 JAVDB 的磁链，还有 LTX 资源库
				// 后台慢慢落进来的行（`source='ltx'`，见 ltx_catalog.saveCatalogLinks）
				// 与评论合成的行。那两类**天生没有文件数 / 分辨率角标**——
				// 一律按 `PromptOK`（缺就拒）判的话，库里那些 LTX 行永远是
				// `PushOK=false`，于是「仅 LTX」的订阅在 trawl 打不开时整轮空转，
				// 而盘上明明躺着已经入库的 LTX 链接。
				//
				// 判据与下面 commentMagnets / ltxMagnets 那两处**同一个**（allowUnknown），
				// 免得同一条链接换个来源就换了结论。
				emit(mg, sourceOfMagnet(mg) != "")
			}

			// 评论区那条路。
			//
			// 「仅 LTX」时**也要跑**，但只取标了 LTX 的那些：订阅既然声明只要
			// LTX，评论区里那些 LTX 分享（判据与挑选同源）就都该是候选，
			// 而不该因为「没勾评论区链接」被整体挡在外面。
			//
			// 注意这与「评论区链接」开关是**叠加**关系，不是替代：
			//   - 勾了开关 → 评论里所有链接都进（普通 + LTX）
			//   - 没勾开关但选了「仅 LTX」→ 只进评论里的 LTX
			//   - 两者都没有 → 评论区完全不参与
			if sub.IncludeCommentLinks || sub.LTXMode == domain.JavLTXModeOnly {
				for _, mg := range s.commentMagnets(ctx, mv, sub.LTXMode == domain.JavLTXModeOnly && !sub.IncludeCommentLinks) {
					// 评论那条路：缺的元数据跳过不判。
					emit(mg, true)
				}
			}

			// LTX 资源库（详情页「LTX 链接」那一档）也进候选池。
			//
			// 只在订阅真的需要 LTX 时才去取（ltx_mode 非空）：那一档要走 trawl
			// 过盾，一部片首次要十几秒，普通订阅不该为它付这个代价。
			//
			// 「仅 LTX」同样要取 —— 它的字面意思就是「只推 LTX」，而这一站
			// 是 LTX 最纯的来源；不取的话它只能从评论区里捞，经常整轮空转。
			//
			// ⚠️ **库里已经有 LTX 链接的片不再去问上游**（2026-12-07 补）：
			// 那批链接是后台目录循环（`ltxCatalogLoop` → `saveCatalogLinks`）落到
			// `jav_magnets` 里的，上面那段 `magnets` 已经把它们全 emit 进池了。
			// 再打一次 trawl 拿到的是同一批东西，代价却是每部十几秒 + 一次风控
			// 风险 —— 演员订阅几百部时这一条就是「整轮跑不完」与「跑得完」的差别。
			//
			// 判据就在手上（不用查库、不用新字段）：这一部的磁链行里只要有
			// 一条来自 LTX 库（source=ltx）或名字本身带 LTX，就算「库里已有」。
			// 判据与候选打标签那一步同源（见 buildCandidate 的 LTX 那一条），
			// 所以不会出现「这里说已有、那边却说不是 LTX」。
			//
			// 拿不到的代价是「LTX 站新加的那几条要等后台目录循环补进来」——
			// 那本来就是它 24 小时在干的事，而这里是订阅的实时性，值得换。
			if sub.LTXMode != "" && !hasStoredLTX(magnets) {
				for _, mg := range s.ltxMagnets(ctx, mv) {
					// LTX 库那条路：与评论一样缺元数据（没有文件数/角标），
					// 所以同样跳过不判。
					emit(mg, true)
				}
			}
		}
	}

	// 预下载：一部片匹配上了、但没有任何合格磁链时，把其中最优的那颗标成
	// 「待用户确认」。这是「预下载」模式的意义 —— 先把这个相对最优的资源
	// 摆在用户面前，而不是因为他没设对体积上限就什么都不给。
	if sub.PreDownload {
		for movieID, cand := range bestRejected {
			if err := s.candidates.MarkPreDownload(ctx, cand.ID, true); err != nil {
				s.logWarn("jav mark predownload failed", "candidate", cand.ID, "movie", movieID, "err", err)
			}
		}
	}

	views, err := s.listCandidates(ctx, domain.JavCandidateFilter{
		CheckRunID: runID, Limit: 200,
	})
	if err == nil {
		res.Candidates = views
	}
	if res.MatchedCount == 0 {
		res.Message = "这一轮没有匹配到任何资源"
	}
	return res, movies, nil
}

// sourceOfMagnet 把「磁链形状的东西」的 Source 归一到候选表认的取值。
//
// jav_magnets 那一列存的是来源站的标签（'javdb' / 'javbus'，见 catalog.go 的
// ingestMagnets），评论合成的那个存 domain.JavSourceComment，LTXI 库合成的
// 存 domain.JavSourceLTX。候选表这边认三种：空串 = 磁链表，以及 comment / ltx。
// 站名要摁成空串 —— 不然后端各处 `Source == domain.JavSourceComment` 的判断
// 看着对、前端拿到的却是 "javdb"，两边对不上。
//
// 站名**不进候选表**是有意的：候选表那个字段的语义是「这颗资源从哪条**渠道**
// 来的」（它决定记录页的来源标签与侧车的 from_comment），不是「从哪个站抓的」。
// 想知道站名就看 jav_magnets.source —— 那边才是磁链自己的归属。
func sourceOfMagnet(mg *domain.JavMagnet) string {
	src := strings.TrimSpace(mg.Source)
	switch {
	case strings.EqualFold(src, domain.JavSourceComment):
		return domain.JavSourceComment
	case strings.EqualFold(src, domain.JavSourceLTX):
		return domain.JavSourceLTX
	}
	return ""
}

// hasStoredLTX 报告「这一部的磁链行里已经有一条 LTX 链接」。
//
// 判据与 buildCandidate 给候选打 ltx 标签那一条**同源**：
//   - 来源是 LTX 资源库（`source=ltx`，站方事实，名字里未必带标记 ——
//     实测 `IPX-811_restored_Jasna_0.11.3.mp4` 就没有）；
//   - 或者名字/磁链本身带 LTX（quality.LTXMarked）。
//
// 为什么值得单独一个函数：订阅检查那条链上「要不要再打一次 trawl」全靠它，
// 而 trawl 是整条链路里最贵的一步（每部首次十几秒 + 要过盾）。判据散在
// 两处的话，迟早出现「这里说没有、于是白打一次上游，那边说本来就有」。
func hasStoredLTX(magnets []*domain.JavMagnet) bool {
	for _, mg := range magnets {
		if mg == nil {
			continue
		}
		if sourceOfMagnet(mg) == domain.JavSourceLTX {
			return true
		}
		if quality.LTXMarked(mg.Magnet, mg.Name, mg.CommentText, false) {
			return true
		}
	}
	return false
}

// buildCandidate 把一颗磁链判成一个候选。两条路（磁链表 / 评论区）共用它。//
// allowUnknown：缺的元数据（分辨率角标、体积、文件数）是「跳过不判」还是「拒收」。
// 磁链表里来自上游站（javdb / javbus）的条目传 false（与从前逐字节一致）；
// 评论合成的与 LTX 资源库的传 true —— 那两类天生没有角标与文件数
// （见 quality.PromptOKCommentLink）。
//
// 返回 nil 表示这颗磁链连候选都不该产生（没有指纹、没有链接）。
func (s *Service) buildCandidate(
	criteria quality.Criteria,
	sub *domain.JavSubscription,
	movie *domain.JavMovie,
	mg *domain.JavMagnet,
	movieOK bool,
	movieReasons []string,
	allowUnknown bool,
) *domain.JavCandidate {
	if strings.TrimSpace(mg.Magnet) == "" {
		return nil
	}

	// 注意这里只喂 mg.Name，**不含评论正文** —— 而详情页的「评论区分享」
	// 那一档是拿 Name + Comment 一起判的（shares.go 的 toCommentShareView）。
	// 这个不一致是刻意的：Name 会原样成为推给网盘的文件名/目录名，
	// 把整段评论塞进去等于把它带进网盘。代价是「中字」这种只写在正文里的
	// 标记在候选这条路上认不出来 —— 也正因如此 subtitle 必须走「跳过」。
	tags := quality.DetectTags(mg.Name, mg.HasHD, mg.HasSub)
	sizeBytes, hasSize := mg.SizeBytes, mg.HasSize
	if !hasSize {
		sizeBytes, hasSize = quality.ParseSizeBytes(mg.SizeText)
	}

	pushOK, pushReasons := quality.PromptOK(criteria, tags, sizeBytes, hasSize, mg.FileCount, mg.HasFiles)
	if allowUnknown {
		pushOK, pushReasons = quality.PromptOKCommentLink(criteria, tags, sizeBytes, hasSize)
	}

	fp := quality.ResourceFingerprint(mg.Btih, mg.Magnet, mg.Name)
	reasons := make([]string, 0, len(movieReasons)+len(pushReasons))
	// 影片不合格在前：用户先要看到「这部片不该被推」，再看「这颗磁链不够好」。
	reasons = append(reasons, movieReasons...)
	reasons = append(reasons, pushReasons...)

	tagList := make([]string, 0, 6)
	// 来源先算出来：下面的 LTX 判定与 Source 字段都用它，各算一次迟早会算出不一样。
	resSource := sourceOfMagnet(mg)
	for _, t := range []struct {
		on   bool
		name string
	}{
		{tags.Uncensored, domain.JavQualityUncensored},
		{tags.UHD, domain.JavQualityUHD},
		{tags.HD, domain.JavQualityHD},
		{tags.Subtitle, domain.JavQualitySubtitle},
		{tags.Edited, domain.JavQualityEdited},
		// LTX 的判据见 quality.LTXMarked：链接自带的文件名（磁链 dn= / ed2k 第 3 个
		// 字段）、展示名、以及**评论正文**（只对评论来源成立）。正文也算是因为实测
		// 大量分享者只在正文写「最新 LTX 模型」、链接名保持原样（用户 2026-10-27
		// 改口，且明确不加开关）。mg.CommentText 由 commentMagnets 一路上填过来，
		// 磁链表那条路是空串。
		// 正文与展示名另有**否定闸**（「求 LTX」「不是 LTX」判否，见 quality.ltxNegated），
		// 链接自带的文件名不受它影响 —— 那是发布者对文件的标注，正文推翻不了。
		// 它不参与打分，只在挑选那一步被 ltx_mode 读（见 push.go 的 pickCandidate）。
		//
		// 来源是 **LTX 资源库**时**无条件为真**：那一站收录的全是 LTX 修复版，
		// 文件名里未必带 `_LTX_`（例如 `IPX-811_restored_Jasna_0.11.3.mp4`），
		// 靠名字判会漏掉一大半。这是站方事实，比任何名字推断都硬。
		{resSource == domain.JavSourceLTX || quality.LTXMarked(mg.Magnet, mg.Name, mg.CommentText, resSource == domain.JavSourceComment), domain.JavQualityLTX},
	} {
		if t.on {
			tagList = append(tagList, t.name)
		}
	}

	return &domain.JavCandidate{
		SubscriptionID:      sub.ID,
		MovieID:             movie.ID,
		MagnetFingerprint:   mg.Fingerprint,
		MagnetName:          mg.Name,
		MagnetURI:           mg.Magnet,
		SizeText:            mg.SizeText,
		SizeBytes:           sizeBytes,
		HasSize:             hasSize,
		FileCount:           mg.FileCount,
		HasFiles:            mg.HasFiles,
		ReleaseDate:         movie.ReleaseDate,
		QualityTags:         tagList,
		ResourceFingerprint: fp,
		// 来源跟着「磁链形状」的那个东西走：JAVBUS 抓来的 Source 是 "javbus"，
		// 评论合成的那个是 "comment"（见 commentMagnets）；归一成候选表认的两种。
		Source: sourceOfMagnet(mg),
		// 分数用**新解析出来的** size，而不是库里的列：库里那份可能因为
		// 上游改版而缺失，而这里解析出来的与 pushOK 用的是同一个值 ——
		// 两处用不同的体积算，会出现「都说合格了但分数是 0」的矛盾。
		ResourceScore:    quality.ResourceScore(tags, sizeBytes),
		Matched:          movieOK,
		PushOK:           movieOK && pushOK,
		RejectionReasons: reasons,
	}
}

// betterCandidate 判断 a 是否比 b 更优，用于预下载兜底挑最优。
func betterCandidate(a, b *domain.JavCandidate) bool {
	return quality.CompareRankKey(
		quality.RankKey(tagsOf(a), a.SizeBytes, a.MagnetURI),
		quality.RankKey(tagsOf(b), b.SizeBytes, b.MagnetURI),
	) > 0
}

// tagsOf 从候选里恢复质量标签。
//
// 候选表里存的是标签名数组，这里再解析一次名称拿到完整的 Tags。
// 之所以不单独存一份 Tags：那会让「名称 → 标签」的规则有两份事实来源。
func tagsOf(c *domain.JavCandidate) quality.Tags {
	hasHD := containsTag(c.QualityTags, domain.JavQualityHD)
	hasSub := containsTag(c.QualityTags, domain.JavQualitySubtitle)
	return quality.DetectTags(c.MagnetName, hasHD, hasSub)
}

func containsTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

// isLTXCandidate 报告这条候选是不是 LTX 修复版。
//
// 判据走候选表里的标签名（检查那一刻由 quality.LTXMarked 写下的），不拿名字重算 ——
// 与 tagsOf 那条「名称 → 标签只有一份事实来源」相反，这里的标签本来就是从名字
// 算出来的**一个事实**，不是可以从名字重新推导的质量档位（它不影响打分）。
// 重算还多两个坏处：候选的 MagnetName 可能被后续的清洗改过；而**评论正文根本没被存进
// 候选表**（见 domain.JavMagnet.CommentText），重算会漏掉「只在正文里标 LTX」那些。
func isLTXCandidate(c *domain.JavCandidate) bool {
	return c != nil && containsTag(c.QualityTags, domain.JavQualityLTX)
}

// ————————————————————— 目标解析 —————————————————————

// resolveTargetMovies 按订阅类型解析出要检查的影片集合。
//
// 第二个返回值是清单 id，只有清单订阅非空 —— 匹配器要靠它判清单黑名单。
func (s *Service) resolveTargetMovies(ctx context.Context, sub *domain.JavSubscription) ([]*domain.JavMovie, string, error) {
	switch sub.TargetType {
	case domain.JavTargetMovie, domain.JavTargetOnline:
		return s.resolveMovieTarget(ctx, sub)

	case domain.JavTargetActor:
		return s.resolveActorTarget(ctx, sub)

	case domain.JavTargetList:
		return s.resolveListTarget(ctx, sub)

	default:
		return nil, "", domain.Errorf(domain.CodeValidation, "未知的订阅类型：%s", sub.TargetType)
	}
}

// localTargetMovies 只从本地解析订阅覆盖的影片，**不打上游**。
//
// 给状态刷新这类「顺手重算一下」的路径用：为一个状态数字去抓一次 JAVDB
// 不值得，而且事件回调里做网络请求会把总线拖慢。
// 本地解析不出来时返回空集合，调用方据此跳过判定。
func (s *Service) localTargetMovies(ctx context.Context, sub *domain.JavSubscription) ([]*domain.JavMovie, string) {
	switch sub.TargetType {
	case domain.JavTargetMovie, domain.JavTargetOnline:
		if mv, err := s.movies.Get(ctx, sub.TargetID); err == nil {
			return []*domain.JavMovie{mv}, ""
		}
	case domain.JavTargetActor:
		if movies, err := s.movies.ListMoviesByActor(ctx, sub.TargetID); err == nil {
			return movies, ""
		}
	case domain.JavTargetList:
		ids, err := s.lists.ListIDs(ctx, sub.TargetID)
		if err != nil {
			return nil, sub.TargetID
		}
		out := make([]*domain.JavMovie, 0, len(ids))
		for _, id := range ids {
			if mv, merr := s.movies.Get(ctx, id); merr == nil {
				out = append(out, mv)
			}
		}
		return out, sub.TargetID
	}
	return nil, ""
}

func (s *Service) resolveMovieTarget(ctx context.Context, sub *domain.JavSubscription) ([]*domain.JavMovie, string, error) {
	// 本地有完整记录就直接用；只有摘要（没有 raw_json）或压根没有时才抓。
	if mv, err := s.movies.Get(ctx, sub.TargetID); err == nil && strings.TrimSpace(mv.RawJSON) != "" {
		return []*domain.JavMovie{mv}, "", nil
	}
	// ⚠️ 用户路径**只抓详情，不跑补缺链**（2026-09-30 定的规矩，见 catalog.go 的
	// ingestMovieDetailOnly）。这里以前调的是 IngestMovie（带补缺）—— 那条链要打
	// 4~6 个外站、整条 24~126 秒，而订阅检查是**用户点出来的**路径。
	//
	// 从「本地没有完整记录」才走到这里看，影片订阅点一次「检查」就会先等一条
	// 一两分钟的补缺链。检查现在挪到后台了（见 check_queue.go），
	// 但让用户在后台任务里白等这件事本身仍然没有道理：
	// 补缺是 summaryBackfillLoop / hydrate 队列的活，它们会自己补上。
	mv, err := s.ingestMovieDetailOnly(ctx, sub.TargetID)
	if err != nil {
		return nil, "", err
	}
	return []*domain.JavMovie{mv}, "", nil
}

const (
	// actorFilmographyPageSize 搜索一页拉多少条。
	//
	// **上游对搜索每页硬顶 50 条，写 60 也只给 50**（与 catalog.go 的
	// searchUpstreamPageSize 同一条实测结论）。这里写实际值，免得下面那句
	// 「这一页不满就到底了」看起来还成立 —— 真正的判据是空页，见下。
	actorFilmographyPageSize = 50

	// actorFilmographyMaxPages 作品表最多翻几页（50×8 = 400 部）。
	//
	// 封顶是为了**扫描**不至于无休止：一页一次搜索请求。终止条件是空页，
	// 所以普通演员根本碰不到这个上限，只有高产演员才用得上。
	// 贵的那部分（逐部抓详情）另有预算，见下。
	//
	// ⚠️ 2026-10-02 从 20 降到 8：实测「鮫島」有 842 部、翻满 20 页要 16.4 秒，
	// 而这一轮后面还有几百部的磁链要判。20 页只对极少数高产演员用得上，
	// 换来的却是每轮固定多十几秒 —— 而订阅要的是「新片别漏太久」，
	// 400 部足够覆盖绝大多数演员的近期作品。被截断时**记一条 info**（见下），
	// 别让它像从前那样静默少扫。
	actorFilmographyMaxPages = 8

	// actorFilmographyIngestBudget 每轮给「新影片抓详情」这件事的**时间**预算。
	//
	// 详情是这里唯一贵的东西：一部一次上游请求，实测约 0.5 秒（无码片的磁链接口
	// 回的是 64 字节的空响应，很快），但上游慢起来没有上限。
	//
	// 以前这里按**条数**封顶（60 部），注释里写着「60 部 ≈ 60 秒」——
	// 那个换算只在「一部一秒」时成立，而真实情况两头都可能偏（实测 0.5 秒，
	// 慢的时候几秒）。按时间封顶才是「一轮别跑太久」这个意图的直接表达。
	//
	// 因此本地缺得多时也**不会一轮补完**，分几轮补齐；稳态下（没有新片）
	// 这个预算花不掉。到点只记 info（见下），不是错误。
	actorFilmographyIngestBudget = 40 * time.Second
)

// resolveActorTarget 解析演员订阅覆盖的影片。
//
// 候选集合来自**本地的演员关联表**，而那条关联只有在「抓过某部片的详情」时
// 才建立（搜索/榜单返回里**根本没有 actors 字段** —— 实测过，只有
// /v4/movies/{id} 才带）。所以这里必须自己去把详情补齐，否则：
//
//   - 本地一部都没关联 → 候选集恒为空，演员订阅什么都不会推；
//   - 本地只关联了零星几部（比如用户恰好点进去看过的那几部）→ 候选集就
//     只有那几部，日期窗口能砍不能加，改条件看不出任何变化。
//
// 与源码的一处有意分歧：源码只在「本地一部都没有」时才去拉作品表，那等于
// 演员订阅在第一次之后**永远不会发现新片** —— 而发现新片正是订阅的全部意义。
// 这里改成每轮都刷：搜索翻页只认空页（每页一次请求，便宜），详情只给
// 「还没关联上、且从没抓过详情」的那些抓（贵，另有每轮预算）。
func (s *Service) resolveActorTarget(ctx context.Context, sub *domain.JavSubscription) ([]*domain.JavMovie, string, error) {
	if err := s.refreshActorFilmography(ctx, sub); err != nil {
		// 上游不通不该让整轮检查失败：用本地已有的那批复算，只是发现不了新片。
		s.logWarn("jav refresh actor filmography failed",
			"actor", sub.TargetName, "id", sub.TargetID, "err", err)
	}
	movies, err := s.movies.ListMoviesByActor(ctx, sub.TargetID)
	if err != nil {
		return nil, "", err
	}
	return movies, "", nil
}

// refreshActorFilmography 把这个演员的作品表补齐到本地。
//
// 分两步：先翻页搜出作品清单（便宜，一页一次搜索请求），再给**还没关联上的**那些
// 抓详情（贵，一部一次）。第二步之所以只能靠详情，是因为搜索接口返回的
// 影片里根本没有 actors 字段 —— 详情接口才带，而本地那张「演员 → 他的片」
// 的关联表正是靠抓详情建立的。
//
// ⚠️ **日期窗外的片，在这一步就挡掉，连详情都不抓**（2026-10-02 加的）。
// 依据与 runCheck 里那个「影片不合格就不抓磁链」是同一条：窗外的片过不了
// `quality.MovieOK`，抓详情只是建立一条**永远不会被用到**的关联。
//
// 实测这一条是**这一轮最大的开销**：本地没关联上的那些片，一部一次详情请求，
// 而高产演员的作品表里绝大多数都在窗外（真库「鮫島」410 部里 283 部在窗外）。
// 不挡的话 40 秒的详情预算**每一轮都会花光**在它们身上，而真正该发现的新片
// 排在作品表末尾、永远轮不到。
//
// 代价（有意）：**订阅日期窗改宽之后，那些片要等下一轮才会被关联上**。
// 换来的是「本地没关联的片数」每轮真的在减少 —— 从前它永远减不到 0，
// 于是「详情预算永远花光」这件事会一直持续下去。
func (s *Service) refreshActorFilmography(ctx context.Context, sub *domain.JavSubscription) error {
	client, err := s.javdbClient()
	if err != nil {
		return err
	}

	// 已经关联上的先收成集合：只给没关联过的抓详情，否则每轮检查都要把这个
	// 演员的全部作品重新抓一遍。
	linked := map[string]struct{}{}
	if existing, lerr := s.movies.ListMoviesByActor(ctx, sub.TargetID); lerr == nil {
		for _, m := range existing {
			linked[m.ID] = struct{}{}
		}
	}

	// 日期窗：搜索返回里**带 release_date**（详情接口不给新的东西，它也有），
	// 所以窗外那批不必抓详情就能判掉。窗为空时不做任何过滤。
	var from, to string
	if sub != nil {
		from, to = strings.TrimSpace(sub.ReleaseDateFrom), strings.TrimSpace(sub.ReleaseDateTo)
	}
	outOfWindow := func(release string) bool {
		if from == "" && to == "" {
			return false
		}
		d := strings.TrimSpace(release)
		// 上游没给日期：**不挡**（宁可多抓一次，也别因为缺一个字段少一批资源）。
		if d == "" {
			return false
		}
		if from != "" && d < from {
			return true
		}
		if to != "" && d > to {
			return true
		}
		return false
	}

	// 跨页会**重叠**（上游翻页如此，catalog.go 里实测过 6 页 300 条只有 280 个
	// 不同 id），去重后 found 才是真数字。
	seen := make(map[string]struct{}, actorFilmographyPageSize*actorFilmographyMaxPages)

	// ingestStart 是「逐部抓详情」那一段的计时起点（见 actorFilmographyIngestBudget）。
	ingestStart := time.Now()
	// budgetHit / pagesHit 记「这一轮是不是被预算截断了」，末尾一次性说出来。
	// 从前只在 ingested > 0 时记一条，于是「扫到了但没抓完」在日志里看不见 ——
	// 属于「静默变空」那一族：用户报「新片怎么一直不进来」时无从查起。
	budgetHit, pagesHit := false, false

	found, ingested, skippedWindow := 0, 0, 0
	// searchSpent / ingestSpent 分别累计**翻页**与**抓详情**真正花掉的时间。
	//
	// 为什么要分开记：这两段从前**一条日志都没有**，用户报「检查很久」时
	// 完全看不出时间去哪了。第一版只记了「从进循环到出循环」的墙钟，
	// 而两段是**交错**在同一个循环里的 —— 那样记出来的两个数几乎相等，
	// 看着像「两段都很慢」，其实什么也没说明。所以这里逐次累加。
	var searchSpent, ingestSpent time.Duration
	for page := 1; page <= actorFilmographyMaxPages; page++ {
		pageStart := time.Now()
		batch, serr := client.Search(ctx, sub.TargetName, "actor", page, actorFilmographyPageSize)
		searchSpent += time.Since(pageStart)
		if serr != nil {
			// 第一页就失败说明上游不通，整件事没意义；翻到一半失败则用已有的那批。
			if page == 1 {
				return upstreamErr(serr)
			}
			s.logWarn("jav actor filmography page failed",
				"actor", sub.TargetName, "page", page, "err", serr)
			break
		}
		// 到底了没有，**只看空页**。
		//
		// 上游每页硬顶 50 条，写 60 也是 50，所以「这一页不满 pageSize 就是最后一页」
		// 这个判据在**第一页**就成立 —— 一个演员的作品永远只搜得出 50 部。
		// catalog.go 的搜索翻页踩过同一个坑并留了注释，这里是当时漏网的那一处
		// （2026-09-20 用户报「全部影片不止 50 部」时才翻出来）。
		if len(batch) == 0 {
			break
		}

		for _, m := range batch {
			if m.ID == "" {
				continue
			}
			if _, dup := seen[m.ID]; dup {
				continue
			}
			seen[m.ID] = struct{}{}
			found++

			if _, ok := linked[m.ID]; ok {
				continue
			}
			// 日期窗外的：不抓详情（理由见函数注释）。**放在预算判断之前** ——
			// 它不是「这轮没轮到」，而是「这轮不需要」，不该占预算的名额。
			if outOfWindow(m.ReleaseDate) {
				skippedWindow++
				continue
			}
			// 预算用完就只扫不抓：扫描便宜（一页一次请求），把作品表的真实
			// 规模记下来，下一轮接着补。判据是**时间**不是条数，见常量那段注释。
			if time.Since(ingestStart) >= actorFilmographyIngestBudget {
				budgetHit = true
				continue
			}
			// 详情**已经抓过、却没关联到本演员** —— 说明详情里根本没有他。
			// 上游的演员搜索是模糊的，会带出同名的、以及只是合作过的片；再抓一遍
			// 也不会变。不拦住的话同一个演员**每一轮**都会把同样几十部重新抓一次
			// （实测「小松空」每轮重复抓 41 部，永远补不完，白烧上游请求）。
			if existing, gerr := s.movies.Get(ctx, m.ID); gerr == nil && strings.TrimSpace(existing.RawJSON) != "" {
				continue
			}
			itemStart := time.Now()
			if _, ierr := s.IngestMovie(ctx, m.ID); ierr != nil {
				ingestSpent += time.Since(itemStart)
				// 某一部抓不到不该中断整张作品表。
				s.logWarn("jav ingest actor movie failed", "movie", m.ID, "err", ierr)
				continue
			}
			ingestSpent += time.Since(itemStart)
			linked[m.ID] = struct{}{} // 也免得同一个 id 本轮再抓一次
			ingested++
		}

		// 翻到最后一页还满页 —— 说明后面还有，是**页数**截断的。
		if page == actorFilmographyMaxPages && len(batch) >= actorFilmographyPageSize {
			pagesHit = true
		}
	}

	// ⚠️ 实测提醒：`search_ms` 只算**搜索请求本身**，而这一段的墙钟远大于它。
	// 「鮫島」实测 search_ms≈4.8s 而这一段实际约 70 秒 —— 差额是**逐条
	// `IngestMovie` 的限流等待**（`jav_min_interval_ms` 默认 500ms，一部一次；
	// 详情 + 补缺链的多个源又各要等自己的 gap）。
	//
	// 所以**调大 `jav_min_interval_ms` 会成倍拉长一轮检查**，而它不在
	// `ingest_ms` 里（那一段只统计真正抓到详情的 2 部）。查「检查为什么慢」
	// 时先看这两个数、再看这个设置。

	if ingested > 0 {
		s.logInfo("jav actor filmography refreshed",
			"actor", sub.TargetName, "found", found, "ingested", ingested)
	}
	// 窗外的挡掉了多少 —— 这一条是「详情预算为什么花不完」的答案，
	// 也是「改宽日期窗之后要等下一轮」这个代价的可见处。
	if skippedWindow > 0 {
		s.logInfo("jav actor filmography skipped out-of-window",
			"actor", sub.TargetName, "found", found, "skipped", skippedWindow,
			"window", from+"~"+to)
	}
	// 被预算截断要说出来：这一轮没补完，下一轮接着补（本地缺得多时是常态）。
	if budgetHit {
		s.logInfo("jav actor filmography ingest budget hit",
			"actor", sub.TargetName, "found", found, "ingested", ingested,
			"budget", actorFilmographyIngestBudget.String())
	}
	// 翻页花了多久 —— 与上面的 ingested 一起，把「这一轮的时间去哪了」说全。
	// 两段相加 ≈ 这一轮作品表补齐的总耗时（抓详情那段见 budget / ingested）。
	if found > 0 {
		s.logInfo("jav actor filmography scanned",
			"actor", sub.TargetName, "found", found, "ingested", ingested,
			"search_ms", searchSpent.Milliseconds(),
			"ingest_ms", ingestSpent.Milliseconds())
	}
	if pagesHit {
		s.logInfo("jav actor filmography pages capped",
			"actor", sub.TargetName, "found", found, "pages", actorFilmographyMaxPages)
	}
	return nil
}

func (s *Service) resolveListTarget(ctx context.Context, sub *domain.JavSubscription) ([]*domain.JavMovie, string, error) {
	client, err := s.javdbClient()
	if err != nil {
		return nil, "", err
	}

	// 清单成员在本地没有映射关系，只能每次去官网清单页翻页抓。
	//
	// ⚠️ 抓的是**官网 HTML**（javdb.Client.ListPage），不是按清单名搜 —— 那个
	// 参数是模糊匹配影片标题的，用它当清单内容会订到一堆不相干的片（见 service.go）。
	// 也正因如此，**清单订阅必须有真实的清单 id**（TargetID）：没有 id 就无从抓起。
	//
	// 上限 8 页（每页 40 部、320 部）是照搬源码的用意 —— 再长的清单对订阅没有意义，
	// 只会把一轮检查拖成几分钟。
	const maxPages = 8
	const perPage = 40
	ids := make([]string, 0, maxPages*perPage)
	byID := make(map[string]*domain.JavMovie, maxPages*perPage)
	for page := 1; page <= maxPages; page++ {
		batch, _, err := client.ListPage(ctx, sub.TargetID, page)
		if err != nil {
			return nil, "", upstreamErr(err)
		}
		if len(batch) == 0 {
			break
		}
		for _, m := range s.upsertSummaries(ctx, batch) {
			if _, seen := byID[m.ID]; !seen {
				byID[m.ID] = m
			}
			ids = append(ids, m.ID)
		}
		if len(batch) < perPage {
			break
		}
	}

	if err := s.lists.Replace(ctx, sub.TargetID, ids, time.Now()); err != nil {
		s.logWarn("jav replace list movies failed", "list", sub.TargetID, "err", err)
	}

	out := make([]*domain.JavMovie, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if m, ok := byID[id]; ok {
			out = append(out, m)
		}
	}
	return out, sub.TargetID, nil
}

// ensureMagnets 取一部影片的磁链：本地有就用本地的，没有才去抓。
func (s *Service) ensureMagnets(ctx context.Context, mv *domain.JavMovie) ([]*domain.JavMagnet, error) {
	stored, err := s.magnets.ListByMovie(ctx, mv.ID)
	if err != nil {
		return nil, err
	}
	if len(stored) > 0 {
		return stored, nil
	}
	if strings.TrimSpace(mv.Number) == "" {
		return nil, nil
	}
	if err := s.ingestMagnets(ctx, mv); err != nil {
		return nil, err
	}
	return s.magnets.ListByMovie(ctx, mv.ID)
}

func (s *Service) actorIDsOf(ctx context.Context, movieID string) ([]string, error) {
	actors, err := s.movies.ListActors(ctx, movieID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(actors))
	for _, a := range actors {
		ids = append(ids, a.ID)
	}
	return ids, nil
}

// ————————————————————— 状态刷新 —————————————————————

// refreshStatus 重算订阅状态。
//
// 规则逐条对应源码 refresh_status：
//   - 影片订阅**不动状态**。它只有一部片，推完就完了，来回改状态只会让
//     用户看到按钮跳来跳去。
//   - 演员/清单订阅：还有没推完的影片就是 active，全推完了才是 completed。
//   - **paused 永远保留**。这条有历史 bug 背书：源码注释里写着「否则页面会
//     重新渲染成暂停/恢复按钮的暂停键，导致无法恢复」—— 用户暂停了订阅，
//     一轮检查跑完又把它激活，那个暂停按钮就永远点不动了。
//
// movies 是订阅覆盖到的影片集合。它**必须**传进来而不是只靠查「已推/已跳过」
// 的记录：一部都还没推时后者是空集，而空集会被判成「全推完了」——
// 订阅刚建好、第一轮检查跑完就把自己标成 completed，此后再也推不出任何东西。
// 这是实测踩到的。
func (s *Service) refreshStatus(ctx context.Context, sub *domain.JavSubscription, movies []*domain.JavMovie) error {
	if sub.TargetType != domain.JavTargetActor && sub.TargetType != domain.JavTargetList {
		return nil
	}
	if sub.Status == domain.JavSubStatusPaused {
		return nil
	}

	statuses, err := s.movieStatuses(ctx, sub, movies)
	if err != nil {
		return err
	}
	if len(statuses) == 0 {
		// 一部影片都解析不出来（上游挂了、清单是空的）时**不做判定**：
		// 把「暂时看不到影片」当成「全都推完了」会让订阅在没有资源可推的
		// 那一刻永久完成掉。
		return nil
	}
	anyActive := false
	for _, st := range statuses {
		if st == domain.JavSubStatusActive {
			anyActive = true
			break
		}
	}
	if anyActive {
		return s.subs.SetStatus(ctx, sub.ID, domain.JavSubStatusActive)
	}
	return s.subs.MarkCompleted(ctx, sub.ID, time.Now())
}

// movieStatuses 返回该订阅下每部影片的推进状态。
//
// **每部影片都要有一条**：没推过、没跳过的一律是 active。
// 只返回「有结论的」那些会让调用方把「还没开始」误读成「已经结束」。
func (s *Service) movieStatuses(ctx context.Context, sub *domain.JavSubscription, movies []*domain.JavMovie) (map[string]string, error) {
	skips, err := s.skips.List(ctx, sub.ID)
	if err != nil {
		return nil, err
	}

	// 「这部片推成功了没有」按**影片**判定，而不是「本订阅有没有推成功过」。
	//
	// 数据源是推送记录，不是「尝试 + 候选」那条链：详情页那颗是**手动推送**
	// （subscription_id=0、没有候选行），按那条链算完全看不见它 —— 于是手动推送
	// 下载完成了，订阅里这部片还是「订阅中」，状态永远同步不过来。
	// 推送记录覆盖所有投递路径，口径也和卡片上的「推：N」一致。
	pushed, err := s.records.PushedMovieIDs(ctx)
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(movies))
	for _, mv := range movies {
		switch {
		case containsKey(skips, mv.ID):
			out[mv.ID] = "skipped"
		case containsKey(pushed, mv.ID):
			out[mv.ID] = domain.JavSubStatusCompleted
		default:
			out[mv.ID] = domain.JavSubStatusActive
		}
	}
	return out, nil
}

func containsKey(set map[string]struct{}, key string) bool {
	_, ok := set[key]
	return ok
}

// listCandidates 取候选列表。
func (s *Service) listCandidates(ctx context.Context, f domain.JavCandidateFilter) ([]CandidateView, error) {
	rows, _, err := s.candidates.List(ctx, f)
	if err != nil {
		return nil, err
	}
	return s.candidatesToViews(ctx, rows), nil
}

// candidatesToViews 批量转视图，顺带把影片番号/标题查出来。
//
// 一次把这些影片读出来而不是每条候选查一次库：一轮检查动辄几百条候选，
// 逐条查会把一次检查变成几百次 SQL —— 而这里只需要几个字段。
func (s *Service) candidatesToViews(ctx context.Context, rows []*domain.JavCandidate) []CandidateView {
	movieCache := make(map[string]*domain.JavMovie)
	out := make([]CandidateView, 0, len(rows))
	for _, c := range rows {
		mv, ok := movieCache[c.MovieID]
		if !ok {
			if loaded, err := s.movies.Get(ctx, c.MovieID); err == nil {
				mv = loaded
			}
			movieCache[c.MovieID] = mv
		}

		tags := tagsOf(c)
		view := CandidateView{
			ID:          c.ID,
			MovieID:     c.MovieID,
			MagnetName:  c.MagnetName,
			MagnetURI:   c.MagnetURI,
			SizeText:    cleanSizeText(c.SizeText, c.SizeBytes, c.HasSize),
			SizeBytes:   c.SizeBytes,
			ReleaseDate: c.ReleaseDate,
			QualityTags: orEmptyStrings(c.QualityTags),
			Score:       c.ResourceScore,
			Matched:     c.Matched,
			PushOK:      c.PushOK,
			PreDownload: c.PreDownload,
			Attempted:   c.Attempted,
			Reasons:     orEmptyStrings(c.RejectionReasons),
			ReasonsText: reasonsText(c.RejectionReasons),
			Resolution:  tags.ResolutionLabel(),
			// 与磁链卡片同源：名字认不出分辨率时用体积兜底判 4K。
			ResolutionBadge: tags.ResolutionBadge(c.SizeBytes),
			Uncensored:      tags.Uncensored,
			Subtitle:        tags.Subtitle,
			SourceLabel:     quality.SourceLabel(tags.Source),
			CodecLabel:      quality.CodecLabel(tags.Codec),
			FromComment:     c.Source == domain.JavSourceComment,
			LTX:             containsTag(c.QualityTags, domain.JavQualityLTX),
		}
		if mv != nil {
			view.MovieNumber = mv.Number
			view.MovieTitle = mv.Title
		}
		out = append(out, view)
	}
	return out
}

// reasonsText 把拒收原因翻成人话。
//
// 界面上不能直接展示 blacklisted_movie 这种内部字符串 —— 用户看不懂，
// 而「为什么这颗没被推」恰恰是他最需要看懂的一件事。
func reasonsText(reasons []string) []string {
	out := make([]string, 0, len(reasons))
	for _, r := range reasons {
		out = append(out, reasonLabel(r))
	}
	return out
}

func reasonLabel(r string) string {
	switch r {
	case quality.ReasonBlacklistedMovie:
		return "影片在黑名单里"
	case quality.ReasonBlacklistedActor:
		return "演员在黑名单里"
	case quality.ReasonBlacklistedList:
		return "清单在黑名单里"
	case quality.ReasonReleaseUnknown:
		return "不知道上映日期，无法判断是否在区间内"
	case quality.ReasonReleaseTooEarly:
		return "上映日期早于设定的起始日期"
	case quality.ReasonReleaseTooLate:
		return "上映日期晚于设定的结束日期"
	case quality.ReasonCategoryNotMatch:
		return "类别不满足设定"
	case quality.ReasonCategoryExcluded:
		return "命中了排除的类别"
	case quality.ReasonQualityNotMatch:
		return "质量不满足设定"
	case quality.ReasonSizeUnknown:
		return "解析不出体积，无法判断是否在区间内"
	case quality.ReasonBelowMinSize:
		return "体积小于下限"
	case quality.ReasonAboveMaxSize:
		return "体积大于上限"
	case quality.ReasonFileCountUnknown:
		return "文件数未知，无法判断是否超限"
	case quality.ReasonTooManyFiles:
		return "文件数超过上限"
	case quality.ReasonPackNotMovie:
		return "这是合集/打包，不是影片订阅要的那一部"
	case quality.ReasonTargetUnsupported:
		return "目标网盘不支持 ed2k，换一个支持的目标再推"
	default:
		return r
	}
}

// ————————————————————— 对外的读取接口 —————————————————————

// Candidates 列候选，附带影片番号与拒收原因的人话版本。
func (s *Service) Candidates(ctx context.Context, f domain.JavCandidateFilter) ([]CandidateView, int, error) {
	rows, total, err := s.candidates.List(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	return s.candidatesToViews(ctx, rows), total, nil
}

// Runs 列检查历史。
func (s *Service) Runs(ctx context.Context, subscriptionID int64, limit int) ([]*domain.JavRun, error) {
	return s.runs.ListBySubscription(ctx, subscriptionID, limit)
}

// SubMovieView 是演员/清单订阅弹窗里的一部影片。
type SubMovieView struct {
	MovieCard
	Status string `json:"sub_status"`
	// Eligible 是这部片过不过订阅自己的条件（日期窗、清晰度、类别、黑名单…），
	// 判据与 check 里那个 MovieOK 是同一个调用 —— 两处一旦分家，界面上就会出现
	// 「卡片写着待处理、其实永远不会推」。
	//
	// 弹窗列的是**这个订阅覆盖的**全部影片（演员的全部作品 / 清单的全部条目），
	// 不全是符合条件的那批：不符合的也留着，好回答「为什么这部没推」。
	// 界面默认只显示 Eligible 的，另有开关看全部 —— 见 RejectText。
	Eligible bool `json:"eligible"`
	// RejectReasons / RejectText 是拒收原因（原始码 + 人话），与候选卡那对同款。
	RejectReasons []string `json:"reject_reasons"`
	RejectText    []string `json:"reject_text"`
}

// SubscriptionMovies 列出订阅下所有影片及其推进状态。
//
// 只对演员/清单订阅有意义：影片订阅只有一部片，弹窗里没必要列。
// 状态取值 active / completed / skipped，与 check 里的推进判定同源。
//
// **只读本地**（除了本地一部都没有那次）。以前走的是 resolveTargetMovies，
// 于是每点开一次卡片就重刷一遍上游：演员订阅最多 8 页搜索 + 60 次详情抓取，
// 清单订阅最多 8 页列表 —— 几秒到几十秒，而用户只不过想看看列表。
// 把上游刷新的活留给检查那一路（CheckSubscription → runCheck，用户点「检查」
// 或调度器轮到），这里读它刷好的结果。
//
// 本地一部都没有时（通常是刚建好、调度器还没轮到）才回落到上游抓一次：
// 那时候除了抓没有别的能给他看。抓完仍然从本地取，卡片字段才与别处一致。
func (s *Service) SubscriptionMovies(ctx context.Context, id int64) ([]SubMovieView, error) {
	sub, err := s.subs.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	movies, listID := s.localTargetMovies(ctx, sub)
	if len(movies) == 0 {
		if _, _, rerr := s.resolveTargetMovies(ctx, sub); rerr != nil {
			// 抓不动就把上游的错照实抛出去（本地本来就没东西可看），
			// 与这条路径以前的行为一致。
			return nil, rerr
		}
		movies, listID = s.localTargetMovies(ctx, sub)
	}
	statuses, err := s.movieStatuses(ctx, sub, movies)
	if err != nil {
		return nil, err
	}
	inLibrary, _ := s.libraryCodes(ctx)

	// 判「这部过不过本订阅的条件」，与 runCheck 里逐字同源。
	bm, ba, bl := s.blacklistCriteria(ctx)
	criteria := criteriaOf(sub, bm, ba, bl)

	out := make([]SubMovieView, 0, len(movies))
	eligible := 0
	for _, mv := range movies {
		status := statuses[mv.ID]
		if status == "" {
			status = domain.JavSubStatusActive
		}
		_, hit := inLibrary[mv.Number]

		actorIDs, aerr := s.actorIDsOf(ctx, mv.ID)
		if aerr != nil {
			s.logWarn("jav load movie actors failed", "movie", mv.ID, "err", aerr)
		}
		ok, reasons := quality.MovieOK(criteria, quality.MovieInfo{
			ID: mv.ID, Number: mv.Number, ReleaseDate: mv.ReleaseDate, Categories: mv.Tags,
		}, actorIDs, listID)
		if ok {
			eligible++
		}

		out = append(out, SubMovieView{
			MovieCard:     toCard(mv, hit && mv.Number != ""),
			Status:        status,
			Eligible:      ok,
			RejectReasons: orEmptyStrings(reasons),
			RejectText:    reasonsText(reasons),
		})
	}

	// 把现算出来的这个数**写回订阅**，让卡片上的「检」跟弹窗一致。
	//
	// 两边本来是同一个判据、同一份影片集合（都读本地），差的只是**时间**：
	// 卡片上的数是上次检查那一刻的快照，而演员的作品关联表会随浏览 / 抓详情
	// 慢慢长，于是越差越多（实测某演员卡片 191、弹窗 201）。弹窗既然已经算出了
	// 当前的真值，写回去，卡片下次刷新就跟它对上 —— 注意**不动 last_checked_at**，
	// 那一位属于「检查」这件事，不该被一次浏览冒充。
	if eligible != sub.MatchedCount {
		if merr := s.subs.SetMatchedCount(ctx, sub.ID, eligible); merr != nil {
			s.logWarn("jav set matched count failed", "sub", sub.ID, "err", merr)
		}
	}
	return out, nil
}

// SetMovieSkip 跳过 / 取消跳过某部影片。
func (s *Service) SetMovieSkip(ctx context.Context, subscriptionID int64, movieID string, skip bool) error {
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return domain.Errorf(domain.CodeValidation, "影片 id 为空")
	}
	if skip {
		return s.skips.Add(ctx, subscriptionID, movieID)
	}
	return s.skips.Remove(ctx, subscriptionID, movieID)
}
