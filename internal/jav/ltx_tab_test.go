package jav

import (
	"context"
	"errors"
	"testing"

	"litepan/internal/domain"
	"litepan/internal/jav/javdb"
)

// TestLocalListLTXOnly 钉住 LTX tab 的筛选语义：只列**有 LTX 链接**的影片。
//
// 判据是 `jav_magnets.source = 'ltx'`。这里造两部片：一部有 LTX 磁链、
// 一部只有普通磁链 —— 后者绝不能出现在 LTX tab 里（否则那个 tab 就是「影库」）。
func TestLocalListLTXOnly(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	withLTX := &domain.JavMovie{ID: "m-ltx", Number: "SSIS-001", Title: "有 LTX"}
	withoutLTX := &domain.JavMovie{ID: "m-plain", Number: "SSIS-002", Title: "没 LTX"}
	for _, mv := range []*domain.JavMovie{withLTX, withoutLTX} {
		if err := f.svc.movies.Upsert(ctx, mv); err != nil {
			t.Fatalf("seed movie: %v", err)
		}
	}
	add := func(movie *domain.JavMovie, btih, source string) {
		ok := f.svc.saveMagnet(ctx, movie, movie.Number, source, domain.JavMagnet{
			Fingerprint: btih, Btih: btih, Name: movie.Number + " " + source,
			Magnet: "magnet:?xt=urn:btih:" + btih, HasSize: true, SizeBytes: 1 << 30,
		})
		if !ok {
			t.Fatalf("seed magnet: %s", btih)
		}
	}
	add(withLTX, "1111111111111111111111111111111111111111", domain.JavSourceLTX)
	add(withoutLTX, "2222222222222222222222222222222222222222", "javbus")

	items, total, err := f.svc.LocalList(ctx, domain.JavMovieFilter{LTXOnly: true, Limit: 50})
	if err != nil {
		t.Fatalf("LocalList: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("只该有 1 部，got total=%d items=%d", total, len(items))
	}
	if items[0].Number != "SSIS-001" {
		t.Errorf("应当是那部有 LTX 的，got %q", items[0].Number)
	}

	// 不筛时两部都在 —— 顺带证明不是「把影库弄坏了」。
	all, allTotal, err := f.svc.LocalList(ctx, domain.JavMovieFilter{Limit: 50})
	if err != nil {
		t.Fatalf("LocalList(all): %v", err)
	}
	if allTotal != 2 || len(all) != 2 {
		t.Errorf("不筛时应当有 2 部，got total=%d items=%d", allTotal, len(all))
	}
}

// TestLocalListLTXOnlyWithOtherFilters 钉住「LTX 与其它筛选能叠加」。
//
// LTX tab 用的是影库那一整套筛选（类型/年份/排序），筛选条件之间必须是与关系。
func TestLocalListLTXOnlyWithOtherFilters(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	a := &domain.JavMovie{ID: "a", Number: "SSIS-001", Title: "甲", Type: "0"}
	b := &domain.JavMovie{ID: "b", Number: "SSIS-002", Title: "乙", Type: "1"}
	for _, mv := range []*domain.JavMovie{a, b} {
		if err := f.svc.movies.Upsert(ctx, mv); err != nil {
			t.Fatalf("seed: %v", err)
		}
		f.svc.saveMagnet(ctx, mv, mv.Number, domain.JavSourceLTX, domain.JavMagnet{
			Fingerprint: mv.ID + "-fp", Btih: "3333333333333333333333333333333333333333",
			Magnet: "magnet:?xt=urn:btih:3333333333333333333333333333333333333333",
		})
	}

	items, total, err := f.svc.LocalList(ctx, domain.JavMovieFilter{LTXOnly: true, Type: "1", Limit: 50})
	if err != nil {
		t.Fatalf("LocalList: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].Number != "SSIS-002" {
		t.Fatalf("LTX + type=1 应当只剩乙，got total=%d %+v", total, items)
	}
}

// TestSearchLTXOnlyUsesLocalLTXLibrary 钉住「LTX 页的搜索范围 = LTX 页那一整个清单」。
//
// 用户 2026-12-08 的要求：LTX tab 的搜索栏，搜索范围只在 LTX 页的所有影片里。
//
// 2026-12-10 改实现为**直接查本地** has_ltx 库，不再「上游搜完再按 has_ltx 收窄」。
// 改的理由（NAS 上实测出来的形态，见 v3.1.9 发布说明）：上游一次一共只给几十条，
// 那几十条若都不带 LTX，页面就成了「找到 41 条 · 已显示 0 · 没有找到相关内容」——
// 数字与结论自相矛盾；而同一条关键词在本地 LTX 库里明明有 23 部匹配。
// 根因是上游返回的那批**必然**是「本已有 has_ltx 标记的片」，收窄带不进任何新结果，
// 却把范围限制在上游给的那几十条里。
//
// 这条用例同时钉住三件事：
//   - source 是本地：这条路不打上游，连 searchErr 都影响不到它；
//   - 本地 LTX 库里匹配、而上游根本没返回的那部也必须命中（防回归的核心）；
//   - 不带 LTXOnly 的搜索照旧走上游、照旧不按 LTX 收窄（影库那条没被改坏）。
func TestSearchLTXOnlyUsesLocalLTXLibrary(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	// 上游只会给这一部，而且它没有 LTX 链接。
	f.db.searchResult = []javdb.Movie{
		{ID: "p1", Number: "SSIS-102", Title: "石原 无 LTX"},
	}
	// 本地另有一部带 LTX 的，标题里含同一个关键词 —— 上游那趟根本带不回它。
	seed := &domain.JavMovie{ID: "w1", Number: "SSIS-201", Title: "石原 有 LTX"}
	if err := f.svc.movies.Upsert(ctx, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := f.svc.movies.MarkHasLTX(ctx, "w1"); err != nil {
		t.Fatalf("MarkHasLTX: %v", err)
	}

	res, err := f.svc.Search(ctx, SearchParams{Keyword: "石原", LTXOnly: true, Page: 1})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if res.Source != SourceLocal {
		t.Fatalf("LTX 页的搜索应当直接查本地，source = %q", res.Source)
	}
	if res.Notice != "" {
		t.Errorf("这条路不打站点，不该有「在线站点不可用」那类提示，got %q", res.Notice)
	}
	if res.Total != 1 || len(res.Items) != 1 {
		t.Fatalf("只该命中本地那部有 LTX 的，got total=%d items=%d", res.Total, len(res.Items))
	}
	if res.Items[0].Number != "SSIS-201" {
		t.Errorf("应当命中本地 LTX 库里的 SSIS-201，got %q", res.Items[0].Number)
	}

	// 上游挂着也照样搜得到 —— 这是「不打上游」最直接的证据。
	f.db.searchErr = errors.New("connect timeout")
	again, err := f.svc.Search(ctx, SearchParams{Keyword: "石原", LTXOnly: true, Page: 1})
	if err != nil {
		t.Fatalf("上游挂着也不该报错: %v", err)
	}
	if again.Total != 1 || len(again.Items) != 1 {
		t.Errorf("上游挂着时也该命中 1 部，got total=%d items=%d", again.Total, len(again.Items))
	}

	// 不带 LTXOnly：照旧走上游、照旧不按 LTX 收窄。
	f.db.searchErr = nil
	all, err := f.svc.Search(ctx, SearchParams{Keyword: "石原", Page: 1})
	if err != nil {
		t.Fatalf("Search(all): %v", err)
	}
	if all.Source != SourceUpstream {
		t.Errorf("影库那条搜索应当走上游，source = %q", all.Source)
	}
	if all.Total != 1 {
		t.Errorf("影库那条不该按 LTX 收窄，应当 1 部，got %d", all.Total)
	}
}

// TestFilterLTXOnly 钉住内存里那道收窄工具本身。
//
// 注意它**已经不在搜索主链上了**：LTX tab 的搜索现在直接走 List 的 SQL 过滤
// （见 searchLTXLocal），不再「先拿上游几百条再内存收窄」。留着这个函数是给
// 需要「手上已有一批影片、只想挑出带 LTX 的」的调用方，以及这条例行用例。
func TestFilterLTXOnly(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	a := &domain.JavMovie{ID: "a1", Number: "A-001", Title: "有"}
	b := &domain.JavMovie{ID: "b1", Number: "B-001", Title: "无"}
	for _, mv := range []*domain.JavMovie{a, b} {
		if err := f.svc.movies.Upsert(ctx, mv); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := f.svc.movies.MarkHasLTX(ctx, "a1"); err != nil {
		t.Fatalf("MarkHasLTX: %v", err)
	}

	got := f.svc.filterLTXOnly(ctx, []*domain.JavMovie{a, b, nil})
	if len(got) != 1 || got[0].ID != "a1" {
		t.Fatalf("只该留下 a1，got %+v", got)
	}
	// 空输入不 panic，也不去查库。
	if empty := f.svc.filterLTXOnly(ctx, nil); len(empty) != 0 {
		t.Errorf("空输入不该有输出，got %+v", empty)
	}
}
