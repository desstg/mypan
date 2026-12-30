package jav

import (
	"context"
	"strings"
	"time"

	"litepan/internal/domain"
	"litepan/internal/jav/ltx"
)

// ltxClaimPaused 报告领链配额是否处于暂停期（用尽后暂停到站点给的 resetAt）。
func (s *Service) ltxClaimPaused() bool {
	s.ltxMu.Lock()
	defer s.ltxMu.Unlock()
	return !s.ltxClaimPauseUntil.IsZero() && time.Now().Before(s.ltxClaimPauseUntil)
}

// pauseLTXClaimUntil 把领链暂停到指定时间（只延后不提前）。
func (s *Service) pauseLTXClaimUntil(until time.Time) {
	if until.IsZero() {
		return
	}
	s.ltxMu.Lock()
	defer s.ltxMu.Unlock()
	if until.After(s.ltxClaimPauseUntil) {
		s.ltxClaimPauseUntil = until
	}
}

// movieHasLTXMagnets 判断这部片是否已经有 source=ltx 的磁链。
// 用于避免对已入库的片重复调用 /api/resources/claim 浪费每日配额。
func (s *Service) movieHasLTXMagnets(ctx context.Context, movie *domain.JavMovie) (bool, error) {
	if movie == nil || strings.TrimSpace(movie.ID) == "" {
		return false, nil
	}
	stored, err := s.magnets.ListByMovie(ctx, movie.ID)
	if err != nil {
		return false, err
	}
	for _, mg := range stored {
		if strings.EqualFold(strings.TrimSpace(mg.Source), domain.JavSourceLTX) {
			return true, nil
		}
	}
	return false, nil
}

// claimCatalogLinks 用资源 id 向站点领取真实链接并写进 jav_magnets。
//
// 2026-12-30 起列表接口的 resources 不再内联 link；对每个非 pending 资源调用
// /api/resources/claim，把返回的 link 与原资源的 name/type/size/added_at 组合后
// 复用 saveCatalogLinks 落库（会自动打 has_ltx 标记）。
func (s *Service) claimCatalogLinks(ctx context.Context, client *ltx.Client, movie *domain.JavMovie, it ltx.Item) (int, error) {
	resources := it.ClaimableResources()
	if len(resources) == 0 || movie == nil {
		return 0, nil
	}
	code := strings.ToUpper(strings.TrimSpace(it.Code))
	reqs := make([]ltx.ClaimItem, 0, len(resources))
	meta := make(map[string]ltx.Resource, len(resources))
	for _, r := range resources {
		id := strings.TrimSpace(r.ID)
		reqs = append(reqs, ltx.ClaimItem{Code: code, ResourceID: id})
		meta[id] = r
	}
	resp, err := client.ClaimLinks(ctx, reqs)
	if err != nil {
		return 0, err
	}
	saved := 0
	for _, cl := range resp.Results {
		link := strings.TrimSpace(cl.Link)
		if link == "" {
			continue
		}
		rr, ok := meta[strings.TrimSpace(cl.ResourceID)]
		if !ok && len(resources) == 1 {
			rr = resources[0]
			ok = true
		}
		if !ok {
			rr = ltx.Resource{ID: cl.ResourceID}
		}
		// 只把这一条已领到的真实链接交给 saveCatalogLinks；Resources 里带 ID 也带 Link，
		// Item.Links() 会正常展开成 URI。资源名在链接本身解析不出文件名时兜底。
		tmp := ltx.Item{
			Code:  code,
			Title: it.Title,
			Resources: []ltx.Resource{{
				ID: rr.ID, Name: rr.Name, Link: link, Type: rr.Type, Size: rr.Size, AddedAt: rr.AddedAt,
			}},
		}
		saved += s.saveCatalogLinks(ctx, movie, tmp)
	}
	return saved, nil
}
