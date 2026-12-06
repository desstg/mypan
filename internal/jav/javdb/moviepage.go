package javdb

import (
	"context"
	"fmt"
	htmlesc "html"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 官网影片详情页（`/v/<id>`）——未登录时的元数据来源。
//
// # 为什么需要它
//
// `/v4/movies/{id}` 从 2026-12 起也要 `authorization: Bearer`，而它是**刮削整条
// 链的地基**：没有它就没有番号 / 标题 / 封面 / 片商 / 演员 / 评分，磁链就算抓到了
// 也只是一堆没有归属的 hash。官网详情页匿名可读（实测 2026-12-06），字段齐全：
//
//	<h2><strong>SSIS-338</strong><strong class="current-title">標題</strong>
//	    <span class="origin-title">原標題</span></h2>
//	<div class="panel-block"><strong>日期:</strong> …2022-03-08</div>
//	<div class="panel-block"><strong>時長:</strong> …150 分鍾</div>
//	<div class="panel-block"><strong>片商:</strong> …<a href="/makers/xxx">S1 NO.1 STYLE</a></div>
//	<div class="panel-block"><strong>系列:</strong> …<a href="/series/4Oeb">…</a></div>
//	<div class="panel-block"><strong>評分:</strong> …4.61分, 由7561人評價</div>
//	<div class="panel-block"><strong>類別:</strong> …<a href="/tags?c1=…">戲劇</a></div>
//	<div class="panel-block"><strong>演員:</strong> …<a href="/actors/Av2e">三上悠亞</a></div>
//
// # 拿不到的东西（有意不装样子）
//
// 官网详情页**没有简介**（那一块是登录后才有的「評論/簡介」区）。所以这套降级
// 给不出 Summary —— 缺就缺着，简介由补缺链（javbus 等）去填，这里不编。
// 同理也没有 relative_movies / preview_images / magnets_count 这些 API 专有字段。

var (
	// 详情页里一个「标签 + 值」块的起点。范围取「到下一个同款块之前」——
	// 块内部还有控制 div，配对 div 比按起点切更脆。
	rePanelBlock = regexp.MustCompile(`<div class="panel-block">`)
	// 块里的字段名：`<strong>日期:</strong>`。
	rePanelLabel = regexp.MustCompile(`<strong>\s*([^<:：]+)\s*[:：]\s*</strong>`)
	// 标题区。
	reH2          = regexp.MustCompile(`(?s)<h2 class="title is-4">(.*?)</h2>`)
	reCurrentName = regexp.MustCompile(`(?s)<strong class="current-title">\s*([^<]*?)\s*</strong>`)
	reOriginTitle = regexp.MustCompile(`(?s)<span[^>]*class="origin-title"[^>]*>\s*([^<]*?)\s*</span>`)
	// 番号是 h2 里的**第一个** `<strong>`（第二个是 title，带 class）。
	// 注意这三个正则都是对着 h2 的**内部**片段跑的，不要再写 h2 标签本身。
	reH2Number = regexp.MustCompile(`(?s)<strong>\s*([^<]*?)\s*</strong>`)
	// 封面。
	reVideoCover = regexp.MustCompile(`<img[^>]*class="video-cover"[^>]*src="([^"]+)"`)
	// 各类取值。
	reDate     = regexp.MustCompile(`(\d{4}-\d{2}-\d{2})`)
	reDuration = regexp.MustCompile(`(\d+)\s*(?:分|分鐘|分鍾)`)
	reScore    = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*分`)
	// 一个实体链接（导演 / 片商 / 系列）。
	//
	// `[^"]*` 放在 id 之后是必须的：片商的链接实际长这样
	// `/makers/7R?f=download`（带查询串），只匹配「id 紧跟引号」会一条都取不到，
	// 表现是「片商永远是空」——而片名、番号、演员全都正常，很难看出是这里。
	reEntityLink = map[string]*regexp.Regexp{
		"directors": regexp.MustCompile(`<a href="/directors/([A-Za-z0-9]+)[^"]*"[^>]*>\s*([^<]*?)\s*</a>`),
		"makers":    regexp.MustCompile(`<a href="/makers/([A-Za-z0-9]+)[^"]*"[^>]*>\s*([^<]*?)\s*</a>`),
		"series":    regexp.MustCompile(`<a href="/series/([A-Za-z0-9]+)[^"]*"[^>]*>\s*([^<]*?)\s*</a>`),
	}
	// 类别与演员是**多值**，各自一套。
	reTagLink        = regexp.MustCompile(`<a href="/tags[^"]*"[^>]*>\s*([^<]*?)\s*</a>`)
	reMovieActorLink = regexp.MustCompile(`<a[^>]*href="/actors/([A-Za-z0-9]+)"[^>]*>\s*([^<]*?)\s*</a>`)
)

// ParseMoviePage 从官网详情页里解出一部影片。
//
// 纯函数、不碰网络：官网改标记是常态，摘出来才能拿真实页面钉测试。
// 解析不出 id/number 时返回零值 —— 调用方据此知道「这页不是影片页」。
func ParseMoviePage(page string, movieID string) Movie {
	mv := Movie{ID: strings.TrimSpace(movieID)}

	if h := reH2.FindStringSubmatch(page); h != nil {
		if s := reCurrentName.FindStringSubmatch(h[1]); s != nil {
			mv.Title = strings.TrimSpace(htmlesc.UnescapeString(s[1]))
		}
		if s := reOriginTitle.FindStringSubmatch(h[1]); s != nil {
			mv.OriginTitle = strings.TrimSpace(htmlesc.UnescapeString(s[1]))
		}
		if s := reH2Number.FindStringSubmatch(h[1]); s != nil {
			mv.Number = strings.TrimSpace(htmlesc.UnescapeString(s[1]))
		}
	}
	if s := reVideoCover.FindStringSubmatch(page); s != nil {
		mv.CoverURL = NormalizeListCover(strings.TrimSpace(htmlesc.UnescapeString(s[1])))
	}

	// 逐块扫「字段名 : 值」。
	for _, block := range splitPanelBlocks(page) {
		label := panelLabel(block)
		switch label {
		case "番號", "番号":
			if mv.Number == "" {
				mv.Number = panelValueText(block)
			}
		case "日期":
			if s := reDate.FindStringSubmatch(block); s != nil {
				mv.ReleaseDate = s[1]
			}
		case "時長", "时长":
			if s := reDuration.FindStringSubmatch(block); s != nil {
				if n, err := strconv.Atoi(s[1]); err == nil {
					mv.Duration = FlexInt(n)
				}
			}
		case "導演", "导演":
			fillEntity(&mv.DirectorID, &mv.DirectorName, "directors", block)
		case "片商":
			fillEntity(&mv.MakerID, &mv.MakerName, "makers", block)
		case "系列":
			fillEntity(&mv.SeriesID, &mv.SeriesName, "series", block)
		case "評分", "评分":
			// 值里既有星级 span 也有「4.61分, 由7561人評價」。
			// 只在**去掉标签之后**的文本上找分数，否则会把 star 的 class 数字当真。
			if s := reScore.FindStringSubmatch(stripTags(block)); s != nil {
				if f, err := strconv.ParseFloat(s[1], 64); err == nil {
					mv.Score = FlexFloat(f)
				}
			}
		case "類別", "类别":
			for _, m := range reTagLink.FindAllStringSubmatch(block, -1) {
				if name := strings.TrimSpace(htmlesc.UnescapeString(m[1])); name != "" {
					mv.Tags = append(mv.Tags, Tag{Name: name})
				}
			}
		case "演員", "演员":
			for _, m := range reMovieActorLink.FindAllStringSubmatch(block, -1) {
				name := strings.TrimSpace(htmlesc.UnescapeString(m[2]))
				if m[1] == "" || name == "" {
					continue
				}
				mv.Actors = append(mv.Actors, Actor{ID: m[1], Name: name})
			}
		}
	}
	return mv
}

// splitPanelBlocks 把页面切成一段段 `panel-block`。
//
// 不用 `(?s)<div class="panel-block">(.*?)</div>`：那样遇到块内嵌套的 div
// （「類別」里就有）会在第一个 `</div>` 处提前截断，后面的演员/类别就丢了。
func splitPanelBlocks(page string) []string {
	idx := rePanelBlock.FindAllStringIndex(page, -1)
	if len(idx) == 0 {
		return nil
	}
	out := make([]string, 0, len(idx))
	for i, loc := range idx {
		end := len(page)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		out = append(out, page[loc[0]:end])
	}
	return out
}

// panelLabel 取这个块的字段名（`<strong>日期:</strong>` → 日期）。
func panelLabel(block string) string {
	if s := rePanelLabel.FindStringSubmatch(block); s != nil {
		return strings.TrimSpace(s[1])
	}
	return ""
}

// panelValueText 把块里第一个 `</strong>` 之后的文本取出来（去标签、去 &nbsp;）。
func panelValueText(block string) string {
	i := strings.Index(block, "</strong>")
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(stripTags(block[i+len("</strong>"):]))
}

// stripTags 去掉所有标签并把 HTML 实体反转义、空白压平。
func stripTags(s string) string {
	s = regexp.MustCompile(`(?s)<[^>]+>`).ReplaceAllString(s, " ")
	s = htmlesc.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.Join(strings.Fields(s), " ")
}

// fillEntity 从块里取一个「id + 名字」的实体链接（导演 / 片商 / 系列）。
func fillEntity(id, name *string, slug, block string) {
	re, ok := reEntityLink[slug]
	if !ok {
		return
	}
	if s := re.FindStringSubmatch(block); s != nil {
		*id = s[1]
		*name = strings.TrimSpace(htmlesc.UnescapeString(s[2]))
	}
}

// MovieHTML 抓官网详情页并按 Movie 形状返回。
//
// 与 Movie（API）的差别：没有简介、没有关联影片、没有预览图与计数 ——
// 那几项官网页面本来就不给（见本文件顶部）。调用方拿它当「元数据兜底」用，
// 不要指望它和 API 那份等值。
func (c *Client) MovieHTML(ctx context.Context, movieID string) (Movie, error) {
	id := strings.TrimSpace(movieID)
	id = strings.TrimPrefix(id, "/v/")
	if id == "" {
		return Movie{}, fmt.Errorf("影片 id 为空")
	}
	cacheKey := c.siteScope() + "|moviepage/" + id
	if mv, ok := moviePageCached(cacheKey); ok {
		return mv, nil
	}

	page, err := c.fetchHTMLPageWithRetry(ctx, c.siteURL("/v/"+id))
	if err != nil {
		return Movie{}, err
	}
	mv := ParseMoviePage(page, id)
	if mv.Number == "" && mv.Title == "" {
		return Movie{}, &APIError{Message: "官网详情页里没解析出影片信息（页面结构可能变了）"}
	}
	moviePageStore(cacheKey, mv)
	return mv, nil
}

// 详情页缓存。与 magnetPageCache / actorRankCache 同一套（包级 map + 互斥锁）：
// 不往 Client 上加字段 —— 那个结构体被并发使用，加字段要连带重想锁的边界。
//
// 为什么必须缓存：刮削同一部片会被触发好几次（详情页打开、手动重新刮、订阅检查），
// 而官网对同一 IP 的高频抓取会挡人。条目小、上限给宽一点。
const moviePageCacheMax = 64

type moviePageEntry struct {
	mv      Movie
	fetched time.Time
}

var (
	moviePageCacheMu sync.Mutex
	moviePageCache   = make(map[string]moviePageEntry, moviePageCacheMax)
)

func moviePageCached(key string) (Movie, bool) {
	moviePageCacheMu.Lock()
	defer moviePageCacheMu.Unlock()
	e, ok := moviePageCache[key]
	if !ok || time.Since(e.fetched) > listPageCacheTTL {
		return Movie{}, false
	}
	return e.mv, true
}

func moviePageStore(key string, mv Movie) {
	moviePageCacheMu.Lock()
	defer moviePageCacheMu.Unlock()
	if len(moviePageCache) >= moviePageCacheMax {
		var oldestKey string
		var oldest time.Time
		for k, e := range moviePageCache {
			if oldestKey == "" || e.fetched.Before(oldest) {
				oldestKey, oldest = k, e.fetched
			}
		}
		delete(moviePageCache, oldestKey)
	}
	moviePageCache[key] = moviePageEntry{mv: mv, fetched: time.Now()}
}
