package jav

import (
	"context"
	"errors"
	"strings"
	"testing"

	"litepan/internal/jav/javdb"
)

// 这一组用例钉住「未登录时还能不能用」。
//
// 背景（2026-12-06 实测）：JAVDB 移动 API 的**每一个**端点都要 authorization 了，
// 而官网 HTML 页面匿名可读。用户的心智模型是「只有 TOP250 要登录」，
// 这几条降级就是把这个模型兑现的地方 —— 任何一条断了，用户看到的就是
// 「所有页面都打不开」（这正是这次反馈的原话）。

func authDenied() error {
	return &javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError}
}

// TestHotRankingFallsBackToSite 钉住「未登录时榜单页还能显示」。
func TestHotRankingFallsBackToSite(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.hotErr = authDenied()
	f.db.siteRankResult = []javdb.Movie{
		{ID: "a1", Number: "IDPC-015", Title: "甲"},
		{ID: "a2", Number: "ABP-984", Title: "乙"},
	}

	res, err := f.svc.Ranking(context.Background(), RankingQuery{Kind: RankingDaily, Type: "0", Page: 1})
	if err != nil {
		t.Fatalf("未登录时应当走官网页面而不是报错: %v", err)
	}
	if len(res.Movies) != 2 {
		t.Fatalf("应当拿到官网那两条，got %d", len(res.Movies))
	}
	// 类型要翻成官网的 slug：0 → censored。
	if len(f.db.siteRankCalls) != 1 || f.db.siteRankCalls[0] != "daily|censored" {
		t.Errorf("官网请求参数 = %v, want [daily|censored]", f.db.siteRankCalls)
	}
	// 无码档要翻成 uncensored —— 那批内容混进「有码」格子是查不出来的错。
	f.db.siteRankCalls = nil
	if _, err := f.svc.Ranking(context.Background(), RankingQuery{Kind: RankingMonthly, Type: "1", Page: 2}); err != nil {
		t.Fatalf("Ranking: %v", err)
	}
	if len(f.db.siteRankCalls) != 1 || f.db.siteRankCalls[0] != "monthly|uncensored" {
		t.Errorf("无码档参数 = %v, want [monthly|uncensored]", f.db.siteRankCalls)
	}
}

// TestHotRankingSiteFallbackFailureKeepsUpstreamError 钉住「两条路都失败时的报错」。
//
// 官网也挂时要报 API 那条错（它带「請登錄帳號」→ 已翻成可行动的文案），
// 不能报成「空榜单」—— 那会让用户以为站上真的没有片。
func TestHotRankingSiteFallbackFailureKeepsUpstreamError(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.hotErr = authDenied()
	f.db.siteRankErr = errors.New("官网页面返回 HTTP 403")

	_, err := f.svc.Ranking(context.Background(), RankingQuery{Kind: RankingDaily, Page: 1})
	if err == nil {
		t.Fatal("两条路都失败时应当报错")
	}
	if !strings.Contains(err.Error(), "登录") {
		t.Errorf("错误信息应当说清是登录问题，got %v", err)
	}
}

// TestActorRankFallsBackToSite 钉住演员榜同样有降级（它也要登录了）。
func TestActorRankFallsBackToSite(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.actorRankErr = authDenied()
	f.db.siteActorRes = []javdb.Actor{
		{ID: "83V", Name: "桃園憐奈", AvatarURL: "https://c0.jdbstatic.com/avatars/83/83V.jpg"},
	}

	res, err := f.svc.Ranking(context.Background(), RankingQuery{Kind: RankingActor, Type: "0", Page: 1})
	if err != nil {
		t.Fatalf("未登录时演员榜应当走官网: %v", err)
	}
	if len(res.Actors) != 1 || res.Actors[0].Name != "桃園憐奈" {
		t.Fatalf("应当拿到官网那位演员，got %+v", res.Actors)
	}
	if len(f.db.siteActorCalls) != 1 || f.db.siteActorCalls[0] != "0" {
		t.Errorf("官网演员榜参数 = %v, want [0]", f.db.siteActorCalls)
	}
}

// TestSearchFallsBackToSite 钉住「未登录时搜索还有结果」。
func TestSearchFallsBackToSite(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.searchErr = authDenied()
	f.db.siteSearchRes = []javdb.Movie{{ID: "X1bYJ", Number: "SSIS-338", Title: "丙"}}

	res, err := f.svc.Search(context.Background(), SearchParams{Keyword: "SSIS-338", Page: 1})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("应当拿到官网那条，got %d", len(res.Items))
	}
	if res.Source != SourceSite {
		t.Errorf("source 应当是 %q（让界面知道这是官网一页，不是全站），got %q", SourceSite, res.Source)
	}
	if res.Notice == "" {
		t.Error("官网降级要带一句说明，否则用户不知道看到的是「一页」而不是全部")
	}
	if len(f.db.siteSearchCalls) != 1 || f.db.siteSearchCalls[0] != "SSIS-338|1" {
		t.Errorf("官网搜索参数 = %v, want [SSIS-338|1]", f.db.siteSearchCalls)
	}
}

// TestIngestFallsBackToSiteForMetadata 钉住**刮削**这条链在未登录时也能跑。
//
// 详情 API 是刮削的地基（番号/标题/封面/片商/演员都从它来），它现在要登录；
// 官网详情页匿名给同样的元数据，所以这里必须降级 —— 否则「未登录」就等于
// 「刮削整体不可用」，那正是这次的反馈。
func TestIngestFallsBackToSiteForMetadata(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	f.db.movieErr = authDenied()
	f.db.siteMovieRes = javdb.Movie{
		ID: "X1bYJ", Number: "SSIS-338", Title: "最棒的小三沼澤",
		CoverURL:    "https://tp.spfcas.com/rhe951l4q/covers/x1/X1bYJ.jpg",
		ReleaseDate: "2022-03-08", Duration: 150, MakerName: "S1 NO.1 STYLE",
		Actors: []javdb.Actor{{ID: "Av2e", Name: "三上悠亞"}},
	}

	got, err := f.svc.IngestMovie(ctx, "X1bYJ")
	if err != nil {
		t.Fatalf("未登录时刮削应当走官网详情页: %v", err)
	}
	if got.Number != "SSIS-338" || got.ID != "X1bYJ" {
		t.Fatalf("元数据没落库: %+v", got)
	}
	if len(f.db.siteMovieCalls) != 1 || f.db.siteMovieCalls[0] != "X1bYJ" {
		t.Errorf("应当抓一次官网详情页，got %v", f.db.siteMovieCalls)
	}
	if got.Title == "" || got.CoverURL == "" {
		t.Errorf("标题/封面应当解出来: %+v", got)
	}
}

// TestIngestDoesNotFallBackOnNotFound 钉住「只有身份错误才换路」：
// 上游说这部片不存在时，去官网抓同一部也只是白打一次外站。
func TestIngestDoesNotFallBackOnNotFound(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.movieErr = &javdb.APIError{Status: 404, Message: "资源未找到", Action: "ResourceNotFound"}

	if _, err := f.svc.IngestMovie(context.Background(), "nope"); err == nil {
		t.Fatal("404 应当原样报错")
	}
	if len(f.db.siteMovieCalls) != 0 {
		t.Errorf("404 不该触发官网降级，got %v", f.db.siteMovieCalls)
	}
}

// TestSearchSitePageIsNotLastPage 钉住「未登录时搜索能翻页」。
//
// 官网搜索页不报总数，total 只能估。估错的表现很具体（2026-12-06 实测）：
// 第一页给满 20 条、total 也写 20，前端 `items.length < total` 立刻为假 ——
// **滚到底就停，永远翻不到第二页**，而用户看到的是「搜出来的结果就这么点」。
func TestSearchSitePageIsNotLastPage(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.searchErr = authDenied()
	full := make([]javdb.Movie, htmlSearchPageSize)
	for i := range full {
		full[i] = javdb.Movie{ID: "id" + itoa(int64(i)), Number: "SSIS-" + itoa(int64(100+i)), Title: "t"}
	}
	f.db.siteSearchRes = full

	res, err := f.svc.Search(context.Background(), SearchParams{Keyword: "SSIS", Page: 1})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if res.Source != SourceSite {
		t.Fatalf("应当走官网搜索页，got %q", res.Source)
	}
	if res.Total <= len(res.Items) {
		t.Errorf("满页时 total(%d) 应当大于本页条数(%d)，否则前端不会继续翻页", res.Total, len(res.Items))
	}
}

// TestSearchSiteEmptyLastPageDoesNotSwitchSource 钉住「翻到底就是到底」。
//
// 第 2 页起官网返回空页，说明没有下一页了 —— 这时要返回**空结果、来源仍是官网**。
// 换成回落到本地库的话，用户一路翻下去会突然看到另一批片，像是搜索错乱。
func TestSearchSiteEmptyLastPageDoesNotSwitchSource(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.searchErr = authDenied()
	f.db.siteSearchRes = nil

	res, err := f.svc.Search(context.Background(), SearchParams{Keyword: "SSIS", Page: 3})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res.Items) != 0 {
		t.Errorf("到底了应当给空结果，got %d 条", len(res.Items))
	}
	if res.Source != SourceSite {
		t.Errorf("到底时来源仍应是 %q（不能换成 %q），got %q", SourceSite, SourceLocal, res.Source)
	}
}

// TestSearchSiteDeepPageFailureDoesNotSwitchSource 钉住「第 2 页之后官网拒绝也不换数据源」。
//
// 实测官网搜索页匿名只给到第 2 页，第 3 页起 302 跳登录。那一刻如果把
// 本地库的结果顶上去，用户一路翻下去会突然看到另一批片 —— 看起来就是搜索错乱。
// 正确做法是：空结果 + 一句「再往下要登录」。
func TestSearchSiteDeepPageFailureDoesNotSwitchSource(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.searchErr = authDenied()
	f.db.siteSearchErr = &javdb.APIError{Status: 302, Message: "官网页面返回 HTTP 302"}

	res, err := f.svc.Search(context.Background(), SearchParams{Keyword: "SSIS", Page: 3})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if res.Source != SourceSite {
		t.Errorf("第 3 页应当仍是官网来源（空结果），got %q", res.Source)
	}
	if len(res.Items) != 0 {
		t.Errorf("应当给空结果，got %d 条", len(res.Items))
	}
	if res.Notice == "" {
		t.Error("应当说明「再往下要登录」")
	}
}

// TestSearchSiteEmptyStillFallsBackToLocal 钉住「官网也没结果时回本地库」。
func TestSearchSiteEmptyStillFallsBackToLocal(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.searchErr = authDenied()
	f.db.siteSearchRes = nil

	res, err := f.svc.Search(context.Background(), SearchParams{Keyword: "SSIS-338", Page: 1})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if res.Source != SourceLocal {
		t.Errorf("官网也没结果时应当回落到本地库，got source=%q", res.Source)
	}
}

// TestMagnetsFallBackToSiteOnAuthError 钉住刮削那条链的降级：
// 未登录时磁链改抓官网详情页（实测那一页匿名给 39 条）。
func TestMagnetsFallBackToSiteOnAuthError(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	f.db.movieResult = javdb.Movie{ID: "m1", Number: "SSIS-338", Title: "标题"}
	if _, err := f.svc.IngestMovie(ctx, "m1"); err != nil {
		t.Fatalf("seed movie: %v", err)
	}

	f.db.magnetByIDErr = authDenied()
	f.db.siteMagnetRes = []javdb.Magnet{{
		Hash:   "7157acdc7ec80b03da994cf1e847ee0e40293d00",
		Name:   "ssis-338-4k.torrent",
		SizeMB: 23820,
		HD:     true,
	}}

	views, err := f.svc.Magnets(ctx, "m1", true)
	if err != nil {
		t.Fatalf("Magnets: %v", err)
	}
	if len(f.db.siteMagnetCalls) == 0 {
		t.Fatal("应当去抓了一次官网详情页")
	}
	if len(views) == 0 {
		t.Fatal("官网那几条磁链应当已经入库并返回")
	}
	if !strings.Contains(views[0].Magnet, "7157acdc7ec80b03da994cf1e847ee0e40293d00") {
		t.Errorf("磁链应当是官网那条，got %q", views[0].Magnet)
	}
}

// TestMagnetsDoNotFallBackOnNetworkError 钉住「只对身份错误降级」。
//
// 网络错误换条路也是同一个网络，降级只会把真实原因藏起来。
func TestMagnetsDoNotFallBackOnNetworkError(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	f.db.movieResult = javdb.Movie{ID: "m1", Number: "SSIS-338", Title: "标题"}
	if _, err := f.svc.IngestMovie(ctx, "m1"); err != nil {
		t.Fatalf("seed movie: %v", err)
	}
	f.db.magnetByIDErr = errors.New("网络错误: i/o timeout")

	_, _ = f.svc.Magnets(ctx, "m1", true)
	if len(f.db.siteMagnetCalls) != 0 {
		t.Errorf("网络错误不该触发官网降级，got %v", f.db.siteMagnetCalls)
	}
}
