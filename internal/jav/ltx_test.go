package jav

import (
	"context"
	"strings"
	"testing"

	"litepan/internal/domain"
	"litepan/internal/jav/javbus"
	"litepan/internal/jav/quality"
)

// ————————————————————— LTX 挑选策略 —————————————————————
//
// 一个订阅级的 `ltx_mode`，三条语义：
//   - ""      与升级前逐字节一致；
//   - prefer  有 LTX 就挑 LTX，没有就退回原来的挑法；
//   - only    只推 LTX；一颗都没有时**这一轮什么都不推**（Idle，不是失败）。
//
// LTX 的判据是「链接自带的文件名、展示名、或评论正文里带 LTX」（见 quality.LTXMarked），
// 不参与打分 —— 所以下面每条用例都刻意让 LTX 那颗**分数更低**，
// 好证明「挑中它」是策略起的作用、不是排序碰巧。

// ltxSub 造一条开了评论区链接 + 勾了破解（LTX 策略的两条前提）的影片订阅。
func ltxSub(mode string) SubscriptionInput {
	return SubscriptionInput{
		TargetType: "movie", TargetID: "m1", TargetName: "SSIS-001",
		DownloadMode: "strict", Enabled: true, TargetAccountID: 7,
		IncludeCommentLinks: true,
		Qualities:           []string{"uncensored"},
		LTXMode:             mode,
	}
}

// 4K 的普通版 + 1080p 的 LTX 版：默认挑 4K，prefer / only 该挑 LTX。
func ltxPair() []javbus.Magnet {
	return []javbus.Magnet{
		magnet(strings.Repeat("a", 40), "SSIS-001 2160p 破解 8GB", "8GB"),
		magnet(strings.Repeat("b", 40), "SSIS-001 1080p 破解_LTX 3GB", "3GB"),
	}
}

// TestLTXOffKeepsOldBehavior 空串 = 不启用，挑法与升级前一致（清晰度优先）。
func TestLTXOffKeepsOldBehavior(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", ltxPair())
	view := seedSubWithCandidate(t, f, ltxSub(""))

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("推送应当成功，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], strings.Repeat("a", 40)) {
		t.Errorf("不启用 LTX 时应当照旧挑 4K 那颗，got %v", off.calls)
	}
}

// TestLTXPreferPicksLTX 「LTX 优先」：哪怕分数更低也挑 LTX。
func TestLTXPreferPicksLTX(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", ltxPair())
	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModePrefer))

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("推送应当成功，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], strings.Repeat("b", 40)) {
		t.Errorf("LTX 优先应当挑 LTX 那颗，got %v", off.calls)
	}
}

// TestLTXPreferFallsBack 池里一颗 LTX 都没有时退回原来的挑法 —— 用户原话
// 「如果没有 LTX 资源，就还保持以前那种方法选择」。
func TestLTXPreferFallsBack(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", []javbus.Magnet{
		magnet(strings.Repeat("a", 40), "SSIS-001 1080p 破解 3GB", "3GB"),
		magnet(strings.Repeat("b", 40), "SSIS-001 2160p 破解 8GB", "8GB"),
	})
	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModePrefer))

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("没有 LTX 时应当退回原来的挑法并推送成功，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], strings.Repeat("b", 40)) {
		t.Errorf("退回原挑法应当挑 4K 那颗，got %v", off.calls)
	}
}

// TestLTXPreferIgnoresUnqualifiedLTX 那颗 LTX **不合格**（体积低于下限）时不能再
// 把整池收窄成它自己。
//
// 这是「先分组后筛合格」那个顺序的守门用例：顺序反了，池子会被这颗不合格的 LTX
// 收窄、随后被筛空 → 订阅报「没有符合推送条件的资源」，而旁边明明有一颗合格的普通资源。
func TestLTXPreferIgnoresUnqualifiedLTX(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", []javbus.Magnet{
		magnet(strings.Repeat("a", 40), "SSIS-001 2160p 破解 8GB", "8GB"),
		// 带 LTX 但只有 1GB，低于下面设的 2GB 下限。
		magnet(strings.Repeat("b", 40), "SSIS-001 1080p 破解_LTX 1GB", "1GB"),
	})
	in := ltxSub(domain.JavLTXModePrefer)
	in.MinSizeMB = intPtr(2048)
	view := seedSubWithCandidate(t, f, in)

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("不合格的 LTX 不该把整池收窄空，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], strings.Repeat("a", 40)) {
		t.Errorf("应当退到合格的普通资源，got %v", off.calls)
	}
}

// TestLTXOnlyWithNoLTXIsIdle 「仅 LTX」但一颗都没有：不推、不报错、不留失败记录。
//
// 用户原话是「暂时不选择，不推送，直到有 LTX 资源才推送」。落到代码上必须走
// (nil, 原因) 那条返回 —— 返回 error 会被 pushBatch 当成「整条订阅推不动」。
func TestLTXOnlyWithNoLTXIsIdle(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", []javbus.Magnet{
		magnet(strings.Repeat("a", 40), "SSIS-001 2160p 破解 8GB", "8GB"),
	})
	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModeOnly))

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("没有 LTX 时不该返回 error（那会被当成推送失败），got %v", err)
	}
	if res.OK {
		t.Fatal("没有 LTX 时不该推送")
	}
	if !strings.Contains(res.Message, "LTX") {
		t.Errorf("提示里应当说清是在等 LTX，got %q", res.Message)
	}
	// 关键：**一个字节都没送到网盘**，也没留下推送记录与尝试。
	if len(off.calls) != 0 {
		t.Errorf("不该提交离线任务，got %v", off.calls)
	}
	records, total, err := f.svc.PushRecords(ctx, domain.JavPushRecordFilter{})
	if err != nil {
		t.Fatalf("PushRecords: %v", err)
	}
	if total != 0 {
		t.Errorf("不该留下推送记录，got %d: %+v", total, records)
	}
}

// TestLTXOnlyPicksLTXWhenItAppears 有 LTX 时正常推。
func TestLTXOnlyPicksLTXWhenItAppears(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", ltxPair())
	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModeOnly))

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("有 LTX 时应当推送，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], strings.Repeat("b", 40)) {
		t.Errorf("仅 LTX 应当挑 LTX 那颗，got %v", off.calls)
	}
}

// TestLTXSubscribeMoviePicksLTX 「执行订阅」（演员/清单订阅里点某一部）走的是另一条
// 挑选路径（SubscribeMovie → SQL PickBest），这里单独钉一次，免得两条路挑出不同的那颗。
func TestLTXSubscribeMoviePicksLTX(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", ltxPair())
	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModePrefer))

	res, err := f.svc.SubscribeMovie(ctx, view.ID, "m1")
	if err != nil {
		t.Fatalf("SubscribeMovie: %v", err)
	}
	if !res.OK {
		t.Fatalf("推送应当成功，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], strings.Repeat("b", 40)) {
		t.Errorf("LTX 优先在单部这条路也该挑 LTX 那颗，got %v", off.calls)
	}
}

// TestLTXSubscribeMovieOnlyIsIdle 单部推送在「仅 LTX」且没有 LTX 时同样必须是
// Idle 口径 —— OK:false + 一句话，**不能报错**（报错会被上层当成整条订阅推不动）。
func TestLTXSubscribeMovieOnlyIsIdle(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", []javbus.Magnet{
		magnet(strings.Repeat("a", 40), "SSIS-001 2160p 破解 8GB", "8GB"),
	})
	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModeOnly))

	res, err := f.svc.SubscribeMovie(ctx, view.ID, "m1")
	if err != nil {
		t.Fatalf("没有 LTX 时不该返回 error，got %v", err)
	}
	if res.OK {
		t.Fatal("没有 LTX 时不该推送普通资源")
	}
	if !strings.Contains(res.Message, "LTX") {
		t.Errorf("提示里应当说清是在等 LTX，got %q", res.Message)
	}
	if len(off.calls) != 0 {
		t.Errorf("不该提交离线任务，got %v", off.calls)
	}
}

// TestLTXSharedLinkBodyUnion 同一条链接被两条评论贴过时，正文要**并起来**再判。
//
// 真库里 6 组是这种形态：最新那条只写「楼下的，我发上来了」，LTX 写在上一条里。
// 只留最新那条的正文，就等于把「这个人标了 LTX」整条丢掉 —— 而 `仅 LTX` 会因此
// 静默不推。
func TestLTXSharedLinkBodyUnion(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", nil)
	ed2k := "ed2k://|file|www.98T.la@SSIS-001_restored.mp4|9209816113|" +
		strings.Repeat("e", 32) + "|/"
	seedUserReviews(t, f, 7, "甲",
		// 旧评论：正文写了 LTX。
		&domain.JavReview{ID: 81, MovieID: "m1", CreatedAt: "2024-02-01",
			Content: "重金自购 新版 LTX " + ed2k},
		// 新评论：同一条链接，正文一个字都没提 LTX。
		&domain.JavReview{ID: 82, MovieID: "m1", CreatedAt: "2024-03-01",
			Content: "楼下的，我发上来了 " + ed2k},
	)

	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModeOnly))

	cands, _, err := f.st.JavCandidates.List(ctx, domain.JavCandidateFilter{
		SubscriptionID: view.ID, Limit: 100,
	})
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if len(cands) != 1 {
		t.Fatalf("同一条链接应当只落成一条候选，got %d", len(cands))
	}
	if !hasTagOf(cands[0], domain.JavQualityLTX) {
		t.Errorf("旧评论正文里的 LTX 不该因为新评论没写就丢掉，tags=%v", cands[0].QualityTags)
	}

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("应当推出去，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], "ed2k://") {
		t.Errorf("应当推那颗 ed2k，got %v", off.calls)
	}
}

// TestLTXMarkedOnCommentCandidate 「带 LTX」这个事实可以落在三处：链接自带的
// 文件名、展示名、以及**评论正文**（2026-10-27 用户改口：正文里的也算，不要开关）。
func TestLTXMarkedOnCommentCandidate(t *testing.T) {
	f, _ := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", nil)
	seedUserReviews(t, f, 7, "甲",
		// 链接名里带 LTX → 算。
		&domain.JavReview{ID: 61, MovieID: "m1",
			Content: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + "&dn=SSIS-001%20LTX_restored.mp4"},
		// 链接名里没有、正文写了 LTX → 也算（这条就是改口之后的行为）。
		&domain.JavReview{ID: 62, MovieID: "m1",
			Content: "这个是 LTX 修复版 magnet:?xt=urn:btih:" + strings.Repeat("b", 40) + "&dn=SSIS-001.mp4"},
		// 两处都没有 → 不算。
		&domain.JavReview{ID: 63, MovieID: "m1",
			Content: "普通版 magnet:?xt=urn:btih:" + strings.Repeat("c", 40) + "&dn=SSIS-001.mp4"},
	)

	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModePrefer))

	cands, _, err := f.st.JavCandidates.List(ctx, domain.JavCandidateFilter{
		SubscriptionID: view.ID, Limit: 100,
	})
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if len(cands) != 3 {
		t.Fatalf("三条评论应当各出一条候选，got %d", len(cands))
	}
	for _, c := range cands {
		got := hasTagOf(c, domain.JavQualityLTX)
		// 只有最后一颗（btih 全 c）两处都没写 LTX。
		want := !strings.Contains(c.MagnetURI, strings.Repeat("c", 40))
		if got != want {
			t.Errorf("候选 %q 的 LTX 标记 = %v，期望 %v（链接名 / 展示名 / 正文任一命中都算）",
				c.MagnetName, got, want)
		}
		// 它**不参与打分**：三元组的长度与内容都不该因为 LTX 变。
		if len(c.ResourceScore) != 3 {
			t.Errorf("ResourceScore 应当仍是三元组，got %v", c.ResourceScore)
		}
	}
}

// TestLTXBodyOnlyIsPicked 正文里写了 LTX 的片子，在「仅 LTX」下要真的被推出去。
//
// 这是改口之后的端到端守门：候选打标签、挑选、推送三处都得认这个结论，
// 而正文只在这条路上存在（jav_push_records 不存正文）。
func TestLTXBodyOnlyIsPicked(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	seedMovie(t, f, "m1", "SSIS-001", "甲", []javbus.Magnet{
		magnet(strings.Repeat("a", 40), "SSIS-001 2160p 破解 8GB", "8GB"),
	})
	// 用户 2026-10-27 给的那类评论：正文写「最新 LTX 模型」，链接名保持原样。
	seedUserReviews(t, f, 7, "甲", &domain.JavReview{ID: 71, MovieID: "m1",
		Content: "高金自购最新LTX模型敬请取用 ed2k://|file|www.98T.la@SSIS-001_restored.mp4|10386185950|" +
			strings.Repeat("d", 32) + "|/"})

	view := seedSubWithCandidate(t, f, ltxSub(domain.JavLTXModeOnly))

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("正文标了 LTX 的片子应当被推出去，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], "ed2k://") {
		t.Errorf("应当推那颗 ed2k（不是磁链表那颗普通版），got %v", off.calls)
	}
}

// TestLTXModeRoundTrip 订阅上的 ltx_mode 存得进、读得回，且同一目标不会被二次创建。
func TestLTXModeRoundTrip(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	view := createSub(t, f, ltxSub(domain.JavLTXModeOnly))
	if view.LTXMode != domain.JavLTXModeOnly {
		t.Fatalf("视图里的 LTXMode = %q", view.LTXMode)
	}
	stored, err := f.st.JavSubscriptions.Get(ctx, view.ID)
	if err != nil {
		t.Fatalf("get subscription: %v", err)
	}
	if stored.LTXMode != domain.JavLTXModeOnly {
		t.Errorf("库里的 ltx_mode = %q，期望 only", stored.LTXMode)
	}

	// 改回不启用（前提也一起去掉）：归一成空串并落库。
	in := ltxSub("")
	in.ID = view.ID
	in.IncludeCommentLinks = false
	in.Qualities = []string{"hd"}
	updated, err := f.svc.UpdateSubscription(ctx, in)
	if err != nil {
		t.Fatalf("UpdateSubscription: %v", err)
	}
	if updated.LTXMode != "" {
		t.Errorf("取消前提后 LTXMode 应当回落成空串，got %q", updated.LTXMode)
	}
}

// hasTagOf 判候选的质量标签里有没有某一项。
func hasTagOf(c *domain.JavCandidate, want string) bool {
	return c != nil && containsTag(c.QualityTags, want)
}

// ————————————————————— 库里的 LTX 标签（2026-12-07） —————————————————————
//
// 这三条钉的是「LTX 已经在库里了」这一类事实怎么被订阅用上。
// 背景：LTX 资源库现在是**后台目录循环**慢慢落库的（ltxCatalogLoop →
// saveCatalogLinks），落到 `jav_magnets` 里就是 `source='ltx'` 的行。那些行
// **天生没有文件数与分辨率角标**（LTX 站不给），于是以前在磁链表那条路上
// 一律被判不合格 —— 「仅 LTX」的订阅在 trawl 打不开时整轮空转，
// 而盘上明明躺着已经入库的 LTX 链接。

// TestLTXOnlyPushesStoredLTXLinkWithoutBadges 库里那条 LTX 链接没有任何角标，
// 「仅 LTX」也要能把它推出去。
//
// 反过来说：这条用例在「磁链表一律按 PromptOK 判」的老代码上必然失败
// （缺文件数 + 缺体积 → 不合格），所以它是那次改动的判据。
func TestLTXOnlyPushesStoredLTXLinkWithoutBadges(t *testing.T) {
	f, off := fixtureWithPush(t)
	ctx := context.Background()

	// 不打 JAVBUS：这一部片上游一条磁链都没有，唯一的数据就是库里那条 LTX 行。
	seedMovie(t, f, "m1", "ABC-123", "甲", nil)
	mv := mustMovie(t, f, "m1")

	btih := strings.Repeat("c", 40)
	if !f.svc.saveMagnet(ctx, mv, mv.Number, domain.JavSourceLTX, domain.JavMagnet{
		Fingerprint: btih, Btih: btih,
		Name:   "ABC-123_restored_Jasna_0.11.3.mp4",
		Magnet: "magnet:?xt=urn:btih:" + btih,
		// HasSize / HasFiles 都留 false：这就是后台循环落库时的真实形状。
	}) {
		t.Fatal("seed LTX 磁链失败")
	}

	in := ltxSub(domain.JavLTXModeOnly)
	in.TargetName = "ABC-123"
	// 用户设了「至少 2GB」—— 而库里那条 LTX **没有体积**。
	// 这正是「缺的元数据跳过不判」与「缺就拒」的分水岭：
	// 磁链表那一路以前按「缺就拒」判，于是库里这些 LTX 行永远是 PushOK=false。
	in.MinSizeMB = intPtr(2048)
	view := seedSubWithCandidate(t, f, in)

	res, err := f.svc.AutoPush(ctx, view.ID, false)
	if err != nil {
		t.Fatalf("AutoPush: %v", err)
	}
	if !res.OK {
		t.Fatalf("库里那条 LTX 链接应当被推出去，got %q", res.Message)
	}
	if len(off.calls) != 1 || !strings.Contains(off.calls[0].URLs[0], btih) {
		t.Errorf("应当推库里那条 LTX，got %v", off.calls)
	}
}

// TestHasStoredLTX 「库里已经有一条 LTX 链接」的判据。
//
// 它决定订阅检查要不要再去打一次 trawl（每部首次十几秒 + 过盾）。判据与
// buildCandidate 打 ltx 标签那一条同源，所以这里逐条钉住三种成立形态，
// 外加「普通磁链不算」这一条 —— 判宽了就等于「随便一部片都不再问 LTX 站」。
func TestHasStoredLTX(t *testing.T) {
	btih := strings.Repeat("d", 40)
	plain := []*domain.JavMagnet{{
		Btih: btih, Name: "ABC-123 1080p", Magnet: "magnet:?xt=urn:btih:" + btih,
	}}
	if hasStoredLTX(nil) || hasStoredLTX(plain) {
		t.Error("没有 LTX 链接时不该判成已有")
	}
	if !hasStoredLTX([]*domain.JavMagnet{{Source: domain.JavSourceLTX,
		Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("e", 40)}}) {
		t.Error("来源是 LTX 资源库就该判成已有（名字里未必带标记）")
	}
	if !hasStoredLTX([]*domain.JavMagnet{{Magnet: "magnet:?xt=urn:btih:" + btih,
		Name: "ABC-123_LTX_U.mp4"}}) {
		t.Error("名字里带 LTX 也算已有")
	}
	// nil 元素不许 panic：ListByMovie 正常不会给 nil，但这条判据在热路径上。
	if hasStoredLTX([]*domain.JavMagnet{nil}) {
		t.Error("nil 元素不该判成已有")
	}
}

// TestWashEligibleKeepsLTXWhenSubWantsLTX 洗版模式下，LTX 候选不吃
// 「库里已是超清且体积更大」那道闸 —— 只在订阅开了 LTX 策略时。
//
// 场景就是用户要的那个：「盘上已经是 4K 普通版，出来一颗 1080p 的 LTX 修复版，
// 我要换成 LTX」。老的洗版判据会把那颗 LTX 直接丢掉（分辨率不到超清），
// 于是「LTX 优先」在升级模式里永远选不到东西。
func TestWashEligibleKeepsLTXWhenSubWantsLTX(t *testing.T) {
	ltxCand := &domain.JavCandidate{
		MovieID: "m1", MagnetName: "ABC-123 1080p", SizeBytes: 3 << 30,
		QualityTags: []string{domain.JavQualityLTX, domain.JavQualityHD},
	}
	plainUHD := &domain.JavCandidate{
		MovieID: "m1", MagnetName: "ABC-123 2160p", SizeBytes: 8 << 30,
		QualityTags: []string{domain.JavQualityUHD, domain.JavQualityHD},
	}
	pool := []*domain.JavCandidate{ltxCand, plainUHD}
	// 库里已经有 4K 20GB 的同一部片。
	lib := map[string]quality.LibraryQuality{"ABC-123": {Resolution: 2, SizeBytes: 20 << 30}}
	codeOf := func(string) string { return "ABC-123" }

	if got := washEligible(pool, lib, codeOf, false); len(got) != 0 {
		t.Errorf("不开 LTX 策略时两颗都该被洗版判据剔掉（1080p / 体积不够），got %d", len(got))
	}
	got := washEligible(pool, lib, codeOf, true)
	if len(got) != 1 || got[0] != ltxCand {
		t.Errorf("开了 LTX 策略应当只留下那颗 LTX，got %d 颗", len(got))
	}
}

// 编译期钉一下：ValidLTXModes 与 domain 里的常量必须同一组取值 ——
// 两边各写一份字面量，改一处漏一处就会「前端能选、后端报非法」。
var _ = func() bool {
	for _, m := range []string{domain.JavLTXModePrefer, domain.JavLTXModeOnly} {
		if _, ok := quality.ValidLTXModes[m]; !ok {
			panic("domain 的 LTX 常量与 quality.ValidLTXModes 不一致：" + m)
		}
	}
	return true
}()
