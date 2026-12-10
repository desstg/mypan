package jav

import (
	"context"
	"errors"
	"testing"

	"litepan/internal/domain"
	"litepan/internal/jav/ltx"
	"litepan/internal/settings"
)

// 这一组用例钉住「LTX 目录驱动入库」（ltx_catalog.go）。
//
// 那条后台循环会把 LTX 站上**已确认、而我们库里还没有**的片慢慢拉回来。
// 它是唯一一条会改动影库内容的后台活，所以边界必须钉死：
//   - 只收已确认的（待确认/缺资源/等待中的站方不给链接）；
//   - 已有的片不重建（只补链接）；
//   - 扫描线落库，重启接着走；
//   - 翻到末页要归零，下一轮从头开始。

func mkItem(code, title string) ltx.Item {
	return ltx.Item{
		Code:  code,
		Title: title,
		Date:  "2024-01-02",
		Maker: "TEST",
		Cover: "https://c0.jdbstatic.com/covers/xx/xx.jpg",
		Link:  "magnet:?xt=urn:btih:" + "a000000000000000000000000000000000000001",
	}
}

// TestLTXCatalogStepCreatesMovieAndLinks 钉住主路径。
func TestLTXCatalogStepCreatesMovieAndLinks(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	f.svc.testLTXCatalog = func(context.Context, int, int) (ltx.QueryResult, error) {
		return ltx.QueryResult{Total: 1, Items: []ltx.Item{mkItem("SSIS-999", "新片")}}, nil
	}

	res, err := f.svc.LTXCatalogStep(ctx)
	if err != nil {
		t.Fatalf("LTXCatalogStep: %v", err)
	}
	if res.Created != 1 || res.Confirmed != 1 {
		t.Fatalf("应当新建 1 部，got %+v", res)
	}
	if res.Links == 0 {
		t.Errorf("链接应当落库，got %+v", res)
	}

	movie, err := f.svc.movies.GetByNumber(ctx, "SSIS-999")
	if err != nil || movie == nil {
		t.Fatalf("新片应当已入库: %v", err)
	}
	if movie.ID != "SSIS-999" || movie.Title != "新片" {
		t.Errorf("元数据不对: %+v", movie)
	}
	mags, err := f.svc.magnets.ListByMovie(ctx, movie.ID)
	if err != nil || len(mags) == 0 {
		t.Fatalf("磁链应当落库: %v", err)
	}
	if mags[0].Source != domain.JavSourceLTX {
		t.Errorf("来源应当是 ltx，got %q", mags[0].Source)
	}
	// has_ltx 必须置位 —— 列表页那个 tab 就靠它。
	list, total, err := f.svc.LocalList(ctx, domain.JavMovieFilter{LTXOnly: true, Limit: 10})
	if err != nil {
		t.Fatalf("LocalList: %v", err)
	}
	if total != 1 || len(list) != 1 {
		t.Errorf("LTX 筛选应当命中这部新片，got total=%d", total)
	}
}

// TestLTXCatalogStepSkipsUnconfirmed 钉住「只收已确认」。
//
// 待确认/缺资源/等待中的条目站方不给链接，收进来只是一排空卡片。
func TestLTXCatalogStepSkipsUnconfirmed(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	pending := mkItem("SSIS-111", "待确认")
	pending.Pending = true
	missing := mkItem("SSIS-222", "缺资源")
	missing.Missing = true
	f.svc.testLTXCatalog = func(context.Context, int, int) (ltx.QueryResult, error) {
		return ltx.QueryResult{Total: 2, Items: []ltx.Item{pending, missing}}, nil
	}

	res, err := f.svc.LTXCatalogStep(ctx)
	if err != nil {
		t.Fatalf("LTXCatalogStep: %v", err)
	}
	if res.Confirmed != 0 || res.Created != 0 {
		t.Errorf("未确认的条目不该入库，got %+v", res)
	}
	if _, err := f.svc.movies.GetByNumber(ctx, "SSIS-111"); err == nil {
		t.Error("待确认的片不该被建出来")
	}
}

// TestLTXCatalogStepReusesExistingMovie 钉住「已有的片不重建」。
//
// 重建会把 JAVDB 抓回来的详情（简介/演员/评分）覆盖成 LTX 站那份残缺数据。
func TestLTXCatalogStepReusesExistingMovie(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	existing := &domain.JavMovie{ID: "javdb-id", Number: "SSIS-333", Title: "JAVDB 的标题", Summary: "简介"}
	if err := f.svc.movies.Upsert(ctx, existing); err != nil {
		t.Fatalf("seed: %v", err)
	}
	f.svc.testLTXCatalog = func(context.Context, int, int) (ltx.QueryResult, error) {
		return ltx.QueryResult{Total: 1, Items: []ltx.Item{mkItem("SSIS-333", "LTX 站的标题")}}, nil
	}

	res, err := f.svc.LTXCatalogStep(ctx)
	if err != nil {
		t.Fatalf("LTXCatalogStep: %v", err)
	}
	if res.Created != 0 {
		t.Errorf("已有的片不该算新建，got %+v", res)
	}
	got, err := f.svc.movies.GetByNumber(ctx, "SSIS-333")
	if err != nil || got == nil {
		t.Fatalf("GetByNumber: %v", err)
	}
	if got.ID != "javdb-id" || got.Title != "JAVDB 的标题" || got.Summary != "简介" {
		t.Errorf("已有元数据被覆盖了: %+v", got)
	}
	// 但链接要补上（这是这一轮的产出）。
	mags, _ := f.svc.magnets.ListByMovie(ctx, "javdb-id")
	if len(mags) == 0 {
		t.Error("应当给已有的片补上 LTX 链接")
	}
}

// TestLTXCatalogStepAdvancesAndResets 钉住扫描线：翻到底归零，否则接着往后走。
func TestLTXCatalogStepAdvancesAndResets(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	var offsets []int
	f.svc.testLTXCatalog = func(_ context.Context, offset, limit int) (ltx.QueryResult, error) {
		offsets = append(offsets, offset)
		switch offset {
		case 0:
			return ltx.QueryResult{Total: 3, Items: []ltx.Item{mkItem("A-1", "一"), mkItem("A-2", "二")}}, nil
		case 2:
			return ltx.QueryResult{Total: 3, Items: []ltx.Item{mkItem("A-3", "三")}}, nil
		default:
			return ltx.QueryResult{Total: 3}, nil
		}
	}

	res, err := f.svc.LTXCatalogStep(ctx)
	if err != nil {
		t.Fatalf("step1: %v", err)
	}
	if res.Done {
		t.Error("还没翻到底，不该 Done")
	}
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavLTXCatalogOffset); got != "2" {
		t.Errorf("扫描线应当推进到 2，got %q", got)
	}

	res, err = f.svc.LTXCatalogStep(ctx)
	if err != nil {
		t.Fatalf("step2: %v", err)
	}
	if !res.Done {
		t.Error("这一页收尾应当 Done（2+1 >= 3）")
	}
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavLTXCatalogOffset); got != "0" {
		t.Errorf("翻到底之后扫描线应当归零，got %q", got)
	}
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] != 2 {
		t.Errorf("取页顺序不对: %v", offsets)
	}
}

// TestLTXCatalogStepRateLimitedDoesNotAdvance 钉住「限流不推扫描线」。
//
// 推了的话那一页就永远漏掉了（站方限流期间返回的是错的 offset 语义）。
func TestLTXCatalogStepRateLimitedDoesNotAdvance(t *testing.T) {
	f := newCatalogFixture(t)
	f.svc.testLTXCatalog = func(context.Context, int, int) (ltx.QueryResult, error) {
		return ltx.QueryResult{}, &ltx.ErrRateLimited{RetryAfter: 60}
	}
	if _, err := f.svc.LTXCatalogStep(context.Background()); err == nil {
		t.Fatal("应当把限流当错误返回给调用方")
	}
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavLTXCatalogOffset); got != "" && got != "0" {
		t.Errorf("限流时扫描线不该推进，got %q", got)
	}
}

// TestLTXCatalogStepWithoutTrawlMustNotPanic 是**血的教训**（2026-12-06）。
//
// `ltxClient()` 在没配 trawl 时回的是 (nil, nil) —— 那是设计：这一档整体不可用，
// 别的功能照常。我第一版没判 nil 就直接 `client.Items(...)`，于是后台循环开跑
// 一分钟后 nil 指针 panic，而 **panic 在 goroutine 里会带走整个进程**：
// 全新实例启动 60 秒后进程直接消失，日志里只剩一段 panic 栈。
//
// 所以这条用例守两件事：不 panic、且回一个「配置缺失」的哨兵错误让循环静默跳过。
func TestLTXCatalogStepWithoutTrawlMustNotPanic(t *testing.T) {
	f := newCatalogFixture(t) // 没有 trawl 设置
	res, err := f.svc.LTXCatalogStep(context.Background())
	if !errors.Is(err, errLTXNotConfigured) {
		t.Fatalf("应当回 errLTXNotConfigured，got %v (res=%+v)", err, res)
	}
}

// TestLTXCatalogRoundSkipsWhenNotConfigured 钉住「没配 trawl 时循环安静跳过」。
//
// 这个状态是默认状态，不能每 10 分钟刷一条 warn。
func TestLTXCatalogRoundSkipsWhenNotConfigured(t *testing.T) {
	f := newCatalogFixture(t)
	if err := f.svc.ltxCatalogRound(context.Background()); err != nil {
		t.Fatalf("未配置时不该当错误报出来，got %v", err)
	}
}

// TestLTXCatalogRoundReturnsErrorOnFailure 钉住「取页失败要让循环知道」。
//
// 循环靠这个返回值决定「记一条 + 退避 10 分钟」；如果被吞成 nil，它会以
// 3 页/轮的节奏一直打一个坏地址（那就是上次把 trawl 拖死的形态）。
func TestLTXCatalogRoundReturnsErrorOnFailure(t *testing.T) {
	f := newCatalogFixture(t)
	f.svc.testLTXCatalog = func(context.Context, int, int) (ltx.QueryResult, error) {
		return ltx.QueryResult{}, errors.New("trawl 502")
	}
	if err := f.svc.ltxCatalogRound(context.Background()); err == nil {
		t.Fatal("取页失败时应当把错误交回循环（让它退避），不能吞掉")
	}
}

// TestLTXCatalogIdleRespectsUserActivity 钉住「用户在用就不跑」。
func TestLTXCatalogIdleRespectsUserActivity(t *testing.T) {
	f := newCatalogFixture(t)
	// 没有用户活动 → 该跑。
	if !f.svc.ltxCatalogIdle() {
		t.Error("没人用的时候应当可以跑")
	}
	f.svc.TouchUserActivity()
	if f.svc.ltxCatalogIdle() {
		t.Error("用户刚活动过，不该抢 trawl")
	}
}

// TestLTXCatalogHeadPageDoesNotAdvanceProgress 钉住「头部那一页不动扫描线」。
//
// 2026-12-10 的改动：每轮第一页固定扫目录**头部**（offset 0）去捞新条目，
// 剩下的页才推进深度线。站点的新条目加在目录最前面，而扫描线是从头往后
// 单调推进、走到 total 才归零 —— 站点 7572 条、每轮 150 条，要 50 轮才轮到
// 看一眼头部，表现就是「LTX 页很多天没有新内容」。
//
// 这条用例同时钉住两件事：
//   - 头部那一页**不许写扫描线**（写了会把深度扫描拽回 0，历史库永远补不完）；
//   - 头部那一页是真入库（不是空转）。
func TestLTXCatalogHeadPageDoesNotAdvanceProgress(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	f.svc.setLTXCatalogProgress(ctx, 500)

	var offsets []int
	f.svc.testLTXCatalog = func(_ context.Context, off, _ int) (ltx.QueryResult, error) {
		offsets = append(offsets, off)
		return ltx.QueryResult{Total: 2000, Items: []ltx.Item{mkItem("NEW-001", "新片")}}, nil
	}

	// 头部那一页：offset 0，不推进。
	if _, err := f.svc.runCatalogPage(ctx, 0, false); err != nil {
		t.Fatalf("头部页: %v", err)
	}
	if got := f.svc.ltxCatalogProgress(); got != 500 {
		t.Errorf("头部页不该改扫描线，got %d（原来 500）", got)
	}
	if m, err := f.svc.movies.GetByNumber(ctx, "NEW-001"); err != nil || m == nil {
		t.Errorf("头部页应当把新片入库: %v", err)
	}

	// 深度那一页：按扫描线取，并往后推进（这一页只给了 1 条 → 500+1）。
	if _, err := f.svc.runCatalogPage(ctx, 500, true); err != nil {
		t.Fatalf("深度页: %v", err)
	}
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] != 500 {
		t.Errorf("应当先 offset=0 再 offset=500，got %v", offsets)
	}
	if got := f.svc.ltxCatalogProgress(); got != 501 {
		t.Errorf("深度页应当推进到 501，got %d", got)
	}
}
