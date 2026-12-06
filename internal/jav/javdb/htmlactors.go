package javdb

import (
	"context"
	"fmt"
	htmlesc "html"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 官网演员榜（`/rankings/actors?t=censored`）。
//
// 为什么单独一个文件：移动端 API 的 `/v1/rankings/actors` 从 2026-12 起也要登录，
// 而官网这一页匿名可读（实测 30 张卡片），标记是另一种（不是影片卡那一套）：
//
//	<div class="box actor-box">
//	  <a href="/actors/83V" title="桃園憐奈, 桃園怜奈">
//	    <figure class="image"><img class="avatar" src="https://c0.jdbstatic.com/avatars/83/83V.jpg" /></figure>
//	    <strong>桃園憐奈</strong>
//	  </a>
//	</div>
//
// 所以不能复用 ParseListPage。
//
// ⚠️ 头像地址**保持官网页面上那一个**（`c0.jdbstatic.com`），不做封面那种换域名
// 处理：封面那条换法依赖混淆 CDN 的路径前缀，而它只在 `/covers/` 上验证过；
// 擅自套到 `/avatars/` 上会得到一排 404，表现是「演员榜头像全空」。

var (
	// 一张演员卡的起点。范围取「到下一个同款 div 之前」——
	// 卡片内部还有 figure/strong 几层，配对 div 比按起点切更脆。
	reActorCardStart = regexp.MustCompile(`<div class="box actor-box">`)
	reActorLink      = regexp.MustCompile(`<a href="/actors/([A-Za-z0-9]+)"\s+title="([^"]*)"`)
	reActorImg       = regexp.MustCompile(`<img[^>]*src="([^"]+)"`)
	reActorName      = regexp.MustCompile(`<strong>\s*([^<]*?)\s*</strong>`)
)

// ParseActorRankPage 从演员榜 HTML 里解出演员。
//
// 纯函数、不碰网络：正则最容易改坏，摘出来才能拿真实页面钉测试。
// 顺序按页面顺序（榜单本身有先后，重排就丢了信息）。
func ParseActorRankPage(page string) []Actor {
	idx := reActorCardStart.FindAllStringIndex(page, -1)
	if len(idx) == 0 {
		return nil
	}
	out := make([]Actor, 0, len(idx))
	for i, loc := range idx {
		end := len(page)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		block := page[loc[0]:end]

		link := reActorLink.FindStringSubmatch(block)
		if link == nil {
			continue
		}
		id := strings.TrimSpace(link[1])
		if id == "" {
			continue
		}
		actor := Actor{ID: id}
		if s := reActorName.FindStringSubmatch(block); s != nil {
			actor.Name = strings.TrimSpace(htmlesc.UnescapeString(s[1]))
		}
		if actor.Name == "" {
			// 名字读不出来时退回 title 的第一个别名 —— 卡片上没有名字，
			// 界面上就是一张空图，留着没有意义。
			if aliases := strings.Split(link[2], ","); len(aliases) > 0 {
				actor.Name = strings.TrimSpace(aliases[0])
			}
		}
		if s := reActorImg.FindStringSubmatch(block); s != nil {
			actor.AvatarURL = strings.TrimSpace(htmlesc.UnescapeString(s[1]))
		}
		if actor.Name == "" {
			continue
		}
		out = append(out, actor)
	}
	return out
}

// actorRankSlugs 把界面的分类值（0..3 与英文 slug）收到同一套 URL 取值上。
var actorRankSlugs = map[string]string{
	"":           "censored",
	"0":          "censored",
	"1":          "uncensored",
	"2":          "western",
	"3":          "fc2",
	"censored":   "censored",
	"uncensored": "uncensored",
	"western":    "western",
	"fc2":        "fc2",
}

// ActorRankHTML 抓官网演员榜。
//
// contentType 与影片榜同一套取值（0..3 或 censored/uncensored/western/fc2）。
// 空榜返回空切片 + nil —— 官网某些档确实是空的，那不是失败。
func (c *Client) ActorRankHTML(ctx context.Context, contentType string) ([]Actor, error) {
	slug, ok := actorRankSlugs[strings.ToLower(strings.TrimSpace(contentType))]
	if !ok {
		return nil, fmt.Errorf("未知的演员榜分类：%s（可用 censored / uncensored / western / fc2）", contentType)
	}
	// 键里带 siteBase：换镜像之后不该拿上一个镜像的缓存冒充。
	cacheKey := c.siteScope() + "|actorsrank/" + slug
	if actors, ok := actorRankPageCached(cacheKey); ok {
		return actors, nil
	}

	page, err := c.fetchHTMLPageWithRetry(ctx, c.siteURL("/rankings/actors?t="+slug))
	if err != nil {
		return nil, err
	}
	actors := ParseActorRankPage(page)
	// 有卡片标记却解析不出人 = 官网改版；与「这一档确实没人」不是一回事。
	// 不区分的话，演员榜会静默变成空白，看起来像「上游没有这个榜单」。
	if len(actors) == 0 && strings.Count(page, "actor-box") > 0 {
		return nil, &APIError{Message: "官网演员榜结构变了：有卡片标记但解析不出演员"}
	}
	actorRankPageStore(cacheKey, actors)
	return actors, nil
}

// 演员榜缓存。与 magnetPageCache 同一套做法（包级 map + 互斥锁）：
// 不往 Client 上加字段，那个结构体被并发使用，加字段要连带重想锁的边界。
const actorRankCacheMax = 16

type actorRankPageEntry struct {
	actors  []Actor
	fetched time.Time
}

var (
	actorRankCacheMu sync.Mutex
	actorRankCache   = make(map[string]actorRankPageEntry, actorRankCacheMax)
)

func actorRankPageCached(key string) ([]Actor, bool) {
	actorRankCacheMu.Lock()
	defer actorRankCacheMu.Unlock()
	e, ok := actorRankCache[key]
	if !ok || time.Since(e.fetched) > listPageCacheTTL {
		return nil, false
	}
	return e.actors, true
}

func actorRankPageStore(key string, actors []Actor) {
	actorRankCacheMu.Lock()
	defer actorRankCacheMu.Unlock()
	if len(actorRankCache) >= actorRankCacheMax {
		var oldestKey string
		var oldest time.Time
		for k, e := range actorRankCache {
			if oldestKey == "" || e.fetched.Before(oldest) {
				oldestKey, oldest = k, e.fetched
			}
		}
		delete(actorRankCache, oldestKey)
	}
	actorRankCache[key] = actorRankPageEntry{actors: actors, fetched: time.Now()}
}
