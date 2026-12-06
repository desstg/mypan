package jav

import (
	"context"
	"testing"

	"litepan/internal/domain"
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
