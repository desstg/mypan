package javdb

import (
	"strings"
	"testing"
)

// 这段是从真实详情页（`/v/X1bYJ`，2026-12-06 抓）里截的最小片段：
// 全部字段名、取值形态、以及两处容易写错的地方（評分里的星级 span、
// 類別里的嵌套 div）都保留了。
const moviePageSnippet = `
<div class="movie-detail">
  <h2 class="title is-4">
    <strong>SSIS-338 </strong>
    <strong class="current-title">最高の愛人沼 仕事にも家庭にも干渉してこない </strong>
      <span style="display: none" class="origin-title">最高の愛人沼 （ブルーレイディスク）</span>
  </h2>
  <img class="video-cover" width="600" height="404" src="https://c0.jdbstatic.com/covers/x1/X1bYJ.jpg" />
  <nav class="panel movie-panel-info">
    <div class="panel-block first-block">
      <strong>番號:</strong>
      &nbsp;<span class="value"><a href="/video_codes/SSIS">SSIS-338</a></span>
    </div>
    <div class="panel-block">
      <strong>日期:</strong>
      &nbsp;<span class="value">2022-03-08</span>
    </div>
    <div class="panel-block">
      <strong>時長:</strong>
      &nbsp;<span class="value">150 分鍾</span>
    </div>
    <div class="panel-block">
      <strong>導演:</strong>
      &nbsp;<span class="value"><a href="/directors/7R">肉尊</a></span>
    </div>
    <div class="panel-block">
      <strong>片商:</strong>
      &nbsp;<span class="value"><a href="/makers/mg">S1 NO.1 STYLE</a></span>
    </div>
    <div class="panel-block">
      <strong>系列:</strong>
      &nbsp;<span class="value"><a href="/series/4Oeb">最高の愛人沼</a></span>
    </div>
    <div class="panel-block">
      <strong>評分:</strong>
      &nbsp;<span class="value"><span class="score-stars"><i class="icon-star"></i><i class="icon-star gray"></i></span>&nbsp;4.61分, 由7561人評價</span>
    </div>
    <div class="panel-block">
      <strong>類別:</strong>
      &nbsp;<span class="value"><a href="/tags?c1=1">戲劇</a>,&nbsp;<a href="/tags?c1=2">單體作品</a>,&nbsp;<a href="/tags?c7=390">LTX破解</a></span>
    </div>
    <div class="panel-block">
      <strong>演員:</strong>
      &nbsp;<span class="value">
          <a class="actor-female" href="/actors/Av2e">三上悠亞</a>, <a href="/actors/xvDYV">武田大樹</a>
      </span>
    </div>
    <div class="panel-block">
      <strong>看過:</strong> 22567人想看 , 7561人看過
    </div>
  </nav>
</div>`

// TestParseMoviePageFromRealSnippet 钉住详情页解析的全部字段。
//
// 这是「未登录也能刮削」的地基：`/v4/movies/{id}` 要登录了，元数据只能从这一页来。
func TestParseMoviePageFromRealSnippet(t *testing.T) {
	mv := ParseMoviePage(moviePageSnippet, "X1bYJ")

	if mv.ID != "X1bYJ" {
		t.Errorf("ID = %q", mv.ID)
	}
	if mv.Number != "SSIS-338" {
		t.Errorf("Number = %q, want SSIS-338", mv.Number)
	}
	if !strings.Contains(mv.Title, "最高の愛人沼") {
		t.Errorf("Title = %q", mv.Title)
	}
	if !strings.Contains(mv.OriginTitle, "ブルーレイディスク") {
		t.Errorf("OriginTitle = %q", mv.OriginTitle)
	}
	// 封面要换成**取得到**的那个 CDN（官网域名在本机连不上，见 NormalizeListCover）。
	if !strings.Contains(mv.CoverURL, "tp.spfcas.com") || !strings.Contains(mv.CoverURL, "/covers/x1/X1bYJ.jpg") {
		t.Errorf("CoverURL 没换成可达域名: %q", mv.CoverURL)
	}
	if mv.ReleaseDate != "2022-03-08" {
		t.Errorf("ReleaseDate = %q", mv.ReleaseDate)
	}
	if int(mv.Duration) != 150 {
		t.Errorf("Duration = %d, want 150", int(mv.Duration))
	}
	if mv.DirectorID != "7R" || mv.DirectorName != "肉尊" {
		t.Errorf("导演 = %q/%q", mv.DirectorID, mv.DirectorName)
	}
	if mv.MakerID != "mg" || mv.MakerName != "S1 NO.1 STYLE" {
		t.Errorf("片商 = %q/%q", mv.MakerID, mv.MakerName)
	}
	if mv.SeriesID != "4Oeb" || mv.SeriesName != "最高の愛人沼" {
		t.Errorf("系列 = %q/%q", mv.SeriesID, mv.SeriesName)
	}
	// 評分要从「去掉标签后的文本」里取：星级 span 的 class 里也有数字，
	// 在原始 HTML 上找会取到 0 或者类名里的数。
	if got := float64(mv.Score); got != 4.61 {
		t.Errorf("Score = %v, want 4.61", got)
	}
	if len(mv.Tags) != 3 || mv.Tags[0].Name != "戲劇" || mv.Tags[2].Name != "LTX破解" {
		t.Errorf("Tags = %+v", mv.Tags)
	}
	if len(mv.Actors) != 2 || mv.Actors[0].ID != "Av2e" || mv.Actors[0].Name != "三上悠亞" {
		t.Errorf("Actors = %+v", mv.Actors)
	}
}

// TestParseMoviePageMissingFieldsDoNotPanic 钉住「页面缺字段」的容忍度：
// 官网偶尔改版或某些片没有导演/系列，缺就得是空值，不能崩、也不能串位。
func TestParseMoviePageMissingFieldsDoNotPanic(t *testing.T) {
	page := `<h2 class="title is-4"><strong>ABC-001</strong></h2>
	<div class="panel-block"><strong>日期:</strong> 2024-01-02</div>`
	mv := ParseMoviePage(page, "zzz")
	if mv.Number != "ABC-001" || mv.ReleaseDate != "2024-01-02" {
		t.Errorf("基础字段应当解出来: %+v", mv)
	}
	if mv.MakerID != "" || len(mv.Actors) != 0 || len(mv.Tags) != 0 {
		t.Errorf("缺字段应当是空值，不能串位: %+v", mv)
	}
}

// TestParseMoviePageRejectsNonMoviePage 钉住「这页不是影片页」要能被识别。
// 登录墙 / 404 页都不能被当成一部「没有番号的片」入库。
func TestParseMoviePageRejectsNonMoviePage(t *testing.T) {
	mv := ParseMoviePage(`<html><body>頁面未找到 (404)</body></html>`, "nope")
	if mv.Number != "" || mv.Title != "" {
		t.Errorf("非影片页不该解出内容: %+v", mv)
	}
}
