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

// TestSearchLTXOnlyKeepsOnlyLTX 钉住「LTX 页的搜索也只在 LTX 那批里搜」。
//
// 用户 2026-12-08 的要求：LTX tab 的搜索栏，搜索范围只在 LTX 页的所有影片里。
//
// 这条走的是**本地回落**那条路（不打上游）：fixture 没有可用的 javdb client，
// Search 会落到 searchLocal → movies.List(LTXOnly)。而那条落回**必须带着**
// LTXOnly 往下传 —— 漏了的话上游一挂，用户在 LTX 页里就会看到全库的搜索结果。
//
// 上游那条路（filterLTXOnly）由 filterLTXOnly 直接钉，见下一条。
func TestSearchLTXOnlyKeepsOnlyLTX(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()

	// 上游先给两部，落库。
	f.db.searchResult = []javdb.Movie{
		{ID: "w1", Number: "SSIS-101", Title: "甲 中文字幕"},
		{ID: "p1", Number: "SSIS-102", Title: "乙 中文字幕"},
	}
	if _, err := f.svc.Search(ctx, SearchParams{Keyword: "中文字幕", Page: 1}); err != nil {
		t.Fatalf("seed search: %v", err)
	}
	// 只有 w1 有 LTX 链接（另外把它写成有 LTX 的那一部）。
	if err := f.svc.movies.MarkHasLTX(ctx, "w1"); err != nil {
		t.Fatalf("MarkHasLTX: %v", err)
	}

	// 上游那条路：搜索命中 500 条之后，在内存里按 has_ltx 收窄。
	res, err := f.svc.Search(ctx, SearchParams{Keyword: "中文字幕", LTXOnly: true, Page: 1})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if res.Source != SourceUpstream {
		t.Fatalf("这条用例要的是上游那条路，source = %q", res.Source)
	}
	if res.Total != 1 || len(res.Items) != 1 {
		t.Fatalf("LTX 页的搜索只该剩 1 部，got total=%d items=%d", res.Total, len(res.Items))
	}
	if res.Items[0].Number != "SSIS-101" {
		t.Errorf("应当只剩有 LTX 链接的那部，got %q", res.Items[0].Number)
	}

	// 不带 LTXOnly 时两部都在 —— 顺带证明影库那条搜索没被改坏。
	all, err := f.svc.Search(ctx, SearchParams{Keyword: "中文字幕", Page: 1})
	if err != nil {
		t.Fatalf("Search(all): %v", err)
	}
	if all.Total != 2 {
		t.Errorf("不带 LTXOnly 时应当搜到 2 部，got %d", all.Total)
	}

	// 上游挂了 → 回落本地，也必须保住 LTXOnly（否则 LTX 页里会冒出全库结果）。
	f.db.searchErr = errors.New("connect timeout")
	fallback, err := f.svc.Search(ctx, SearchParams{Keyword: "中文字幕", LTXOnly: true, Page: 1})
	if err != nil {
		t.Fatalf("回落不该报错: %v", err)
	}
	if fallback.Source != SourceLocal {
		t.Fatalf("应当回落到本地，source = %q", fallback.Source)
	}
	if fallback.Total != 1 {
		t.Errorf("回落也只在 LTX 范围内，应当 1 部，got %d", fallback.Total)
	}
}

// TestFilterLTXOnly 钉住内存里那道收窄（上游搜索命中之后用它）。
//
// 它与 searchLocal 里的 `LTXOnly` 是**两条不同的路**：一个在 SQL（回落），
// 一个在内存（上游拿回几百条之后）。两处判据必须同一个 —— 都读 has_ltx。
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
