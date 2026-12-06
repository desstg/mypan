package javdb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// magnetPageFixture 是从 `https://javdb581.com/v/x1bYJ` 上**逐字抄下来**的片段
// （2026-12-06），第三条是按同一套标记补的（要一条**没有 tags** 的条目 ——
// 实测页面上约三分之一的磁链没有标签块，一条只有「高清」的样本钉不住这个分支）。
//
// 用真片段而不是手搓 HTML：这套正则的全部风险就在于「官网的类名与嵌套随时会变」，
// 手搓的样本永远会跟着正则一起写对，钉不住任何东西。
const magnetPageFixture = `
          <div class="item odd"
               data-rank="0"
               data-size="23820"
               data-files="1"
               data-date="20220306">
            <div class="magnet-name">
              <a href="magnet:?xt=urn:btih:7157acdc7ec80b03da994cf1e847ee0e40293d00&amp;dn=[javdb.com]ssis-338-4k.torrent" title="右鍵點擊並選擇「複製鏈接地址」">
                <span class="name">ssis-338-4k.torrent</span>
                  <div class="tags">
                      <span class="tag is-primary is-small is-light">高清</span>
                  </div>
                  <span class="meta">
                    23.26GB, 1個文件
                  </span>
              </a>
            </div>
            <div class="date"><span class="time">2022-03-06</span></div>
          </div>
          <div class="item "
               data-rank="1"
               data-size="7589"
               data-files="1"
               data-date="20220304">
            <div class="magnet-name">
              <a href="magnet:?xt=urn:btih:25e5ba9462a4fb1f18374a31d8fd571a7458ef24&amp;dn=[javdb.com]SSIS-338" title="右鍵點擊並選擇「複製鏈接地址」">
                <span class="name">SSIS-338</span>
                  <span class="meta">
                    7.41GB, 1個文件
                  </span>
              </a>
            </div>
            <div class="date"><span class="time">2022-03-04</span></div>
          </div>
          <div class="item even"
               data-rank="2"
               data-size="6104"
               data-files="3"
               data-date="20220228">
            <div class="magnet-name">
              <a href="magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&amp;dn=[javdb.com]ssis-338-C.torrent" title="右鍵點擊並選擇「複製鏈接地址」">
                <span class="name">ssis-338-C.torrent</span>
                  <div class="tags">
                      <span class="tag is-warning is-small is-light">字幕</span>
                  </div>
              </a>
            </div>
            <div class="date"><span class="time">2022-02-28</span></div>
          </div>`

// 逐字段钉住真实标记的解析结果。
func TestParseMagnetPageFromRealSnippet(t *testing.T) {
	magnets := ParseMagnetPage(magnetPageFixture)
	if len(magnets) != 3 {
		t.Fatalf("应当解出 3 条磁链，got %d: %+v", len(magnets), magnets)
	}

	first := magnets[0]
	if first.Hash != "7157acdc7ec80b03da994cf1e847ee0e40293d00" {
		t.Errorf("hash 应当取 btih 后那 40 位，got %q", first.Hash)
	}
	if first.Name != "ssis-338-4k.torrent" {
		t.Errorf("名字应当取 <span class=name>，got %q", first.Name)
	}
	// data-size 的单位是 **MB**（23820 = 23.26GB），不要再换算一次。
	if first.SizeMB.Int() != 23820 {
		t.Errorf("体积应当取 data-size（MB），got %d", first.SizeMB.Int())
	}
	if first.FilesCount.Int() != 1 {
		t.Errorf("文件数应当取 data-files，got %d", first.FilesCount.Int())
	}
	if !Truthy(first.HD) {
		t.Error("标签是「高清」，HD 应当为 true")
	}
	if Truthy(first.CNSub) {
		t.Error("没有中字标签，CNSub 应当为 false")
	}

	// 第二条没有标签块 —— 这是实测页面上最常见的一种，不能被当成「解析失败」。
	second := magnets[1]
	if second.Hash != "25e5ba9462a4fb1f18374a31d8fd571a7458ef24" {
		t.Errorf("第二条 hash 解错了，got %q", second.Hash)
	}
	if second.Name != "SSIS-338" {
		t.Errorf("第二条名字解错了，got %q", second.Name)
	}
	if second.SizeMB.Int() != 7589 || second.FilesCount.Int() != 1 {
		t.Errorf("第二条体积/文件数解错了：%d MB / %d 个", second.SizeMB.Int(), second.FilesCount.Int())
	}
	if Truthy(second.HD) || Truthy(second.CNSub) {
		t.Errorf("没有标签块时两个标记都该是 false，got HD=%v CNSub=%v", second.HD, second.CNSub)
	}

	// 第三条：大写 hash 要归一成小写（下游拼磁链与去重都按小写走），
	// 「字幕」要认成中字，files=3。
	third := magnets[2]
	if third.Hash != "abcdef0123456789abcdef0123456789abcdef01" {
		t.Errorf("hash 应当转成小写，got %q", third.Hash)
	}
	if !Truthy(third.CNSub) {
		t.Error("标签是「字幕」，CNSub 应当为 true")
	}
	if Truthy(third.HD) {
		t.Error("没有高清标签，HD 应当为 false")
	}
	if third.SizeMB.Int() != 6104 || third.FilesCount.Int() != 3 {
		t.Errorf("第三条体积/文件数解错了：%d MB / %d 个", third.SizeMB.Int(), third.FilesCount.Int())
	}
}

// 用不了的条目要被跳过 —— 不是「带着坏数据往下走」。
//
// 三种真实会遇到的坏条目：ED2K 行（同一个 <div class="item"> 里，href 不是
// magnet）、hash 不够 40 位（拼出来的磁链网盘不认）、名字是空 span。
func TestParseMagnetPageIgnoresBrokenRows(t *testing.T) {
	const fixture = `
          <div class="item odd" data-rank="0" data-size="8462" data-files="1">
            <div class="magnet-name">
              <a href="ed2k://|file|SSIS-338.mp4%20LTX|8873520722|D4226F9F905EC91B69358FBE2D678CDA|/">
                <span class="name">SSIS-338.mp4 LTX</span>
              </a>
            </div>
          </div>
          <div class="item " data-rank="1" data-size="100" data-files="1">
            <div class="magnet-name">
              <a href="magnet:?xt=urn:btih:7157acdc7ec80b03da994cf1e847ee0e40293&amp;dn=x">
                <span class="name">hash-只有39位.torrent</span>
              </a>
            </div>
          </div>
          <div class="item " data-rank="2" data-size="100" data-files="1">
            <div class="magnet-name">
              <a href="magnet:?xt=urn:btih:25e5ba9462a4fb1f18374a31d8fd571a7458ef24&amp;dn=x">
                <span class="name">  </span>
              </a>
            </div>
          </div>
          <div class="item " data-rank="3" data-size="100" data-files="1">
            <div class="magnet-name">
              <a href="magnet:?xt=urn:btih:7157acdc7ec80b03da994cf1e847ee0e40293d00&amp;dn=x">
                <span class="name">好的一条.torrent</span>
              </a>
            </div>
          </div>`

	magnets := ParseMagnetPage(fixture)
	if len(magnets) != 1 {
		t.Fatalf("三条坏条目都该被跳过，只留一条好的，got %d: %+v", len(magnets), magnets)
	}
	if magnets[0].Name != "好的一条.torrent" {
		t.Errorf("留下的应当是最后那条，got %q", magnets[0].Name)
	}
}

// cardFixture 是一张最小卡片：与清单页、搜索页、排行榜页的标记逐字同源
// （见 listpage.go 的 ParseListPage），所以三处共用同一份。
func cardFixture(id, number, date string) string {
	return fmt.Sprintf(`<div class="item">
      <a href="/v/%s" class="box" title="标题 %s">
    <div class="cover ">
      <img loading="lazy" src="https://c0.jdbstatic.com/covers/xx/%s.jpg" />
    </div>
    <div class="video-title"><strong>%s</strong> 标题 %s</div>
    <div class="meta">
      %s
    </div>
      </a>
      </div>`, id, id, id, number, id, date)
}

// TestRankingsHTMLURLMapping 榜单页的 URL 拼装与卡片解析。
//
// 两件事一起钉：`p=` / `t=` 两个参数各自对应哪个入参（拼反了会静默拿到另一个榜），
// 以及「卡片标记与清单页同一套 → 解析直接复用 ParseListPage」这个前提。
func TestRankingsHTMLURLMapping(t *testing.T) {
	var gotPath, gotPeriod, gotType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotPeriod = r.URL.Query().Get("p")
		gotType = r.URL.Query().Get("t")
		_, _ = fmt.Fprint(w, cardFixture("X1bYJ", "SSIS-338", "2022-03-08")+
			cardFixture("2bkZ9", "ABC-123", "2025-01-02"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	movies, err := c.RankingsHTML(context.Background(), "weekly", "western")
	if err != nil {
		t.Fatalf("RankingsHTML: %v", err)
	}
	if gotPath != "/rankings/movies" {
		t.Errorf("路径应当是 /rankings/movies，got %q", gotPath)
	}
	if gotPeriod != "weekly" || gotType != "western" {
		t.Errorf("参数拼错了：p=%q t=%q（应当是 p=weekly t=western）", gotPeriod, gotType)
	}
	if len(movies) != 2 {
		t.Fatalf("应当解出 2 部影片，got %d", len(movies))
	}
	if movies[0].ID != "X1bYJ" || movies[0].Number != "SSIS-338" {
		t.Errorf("第一张卡解错了: %+v", movies[0])
	}
	if movies[1].ID != "2bkZ9" || movies[1].Number != "ABC-123" {
		t.Errorf("第二张卡解错了: %+v", movies[1])
	}
}

// 空入参的默认值：上游的 daily / censored 是所有档里一定有内容的那一个，
// 调用方没指定时就该落到它，而不是拼出一个 `p=&t=` 的地址去打 404。
func TestRankingsHTMLDefaults(t *testing.T) {
	var gotPeriod, gotType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPeriod = r.URL.Query().Get("p")
		gotType = r.URL.Query().Get("t")
		_, _ = fmt.Fprint(w, "")
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	if _, err := c.RankingsHTML(context.Background(), "", ""); err != nil {
		t.Fatalf("RankingsHTML(空): %v", err)
	}
	if gotPeriod != "daily" || gotType != "censored" {
		t.Errorf("空入参应当落到 daily/censored，got p=%q t=%q", gotPeriod, gotType)
	}
	// 拼错的值要在本地就被挡住，不能拿一个 200 的空页冒充「这个榜是空的」。
	if _, err := c.RankingsHTML(context.Background(), "yearly", "censored"); err == nil {
		t.Error("未知的周期应当返回 error")
	}
	if _, err := c.RankingsHTML(context.Background(), "daily", "动漫"); err == nil {
		t.Error("未知的类型应当返回 error")
	}
}

// TestSearchHTMLBuildsEscapedURL 关键词必须转义。
//
// "SSIS 338" 里那个空格编码成 `+`（url.QueryEscape 的形态），日文标题里的
// `&` `/` 同样必须编码 —— 不编码的话半条查询串会被当成别的参数，
// 症状是「搜什么都只有几条」这种查不出来的错。
func TestSearchHTMLBuildsEscapedURL(t *testing.T) {
	var gotPath, gotQuery, gotQ, gotPage string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotQ = r.URL.Query().Get("q")
		gotPage = r.URL.Query().Get("page")
		_, _ = fmt.Fprint(w, cardFixture("X1bYJ", "SSIS-338", "2022-03-08"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	movies, err := c.SearchHTML(context.Background(), "SSIS 338", 2)
	if err != nil {
		t.Fatalf("SearchHTML: %v", err)
	}
	if gotPath != "/search" {
		t.Errorf("路径应当是 /search，got %q", gotPath)
	}
	if !strings.Contains(gotQuery, "q=SSIS+338") {
		t.Errorf("关键词应当按 QueryEscape 编码成 q=SSIS+338，got raw query %q", gotQuery)
	}
	if gotQ != "SSIS 338" {
		t.Errorf("服务端解出来的关键词应当是原样，got %q", gotQ)
	}
	if gotPage != "2" {
		t.Errorf("页码应当是 2，got %q", gotPage)
	}
	if len(movies) != 1 || movies[0].Number != "SSIS-338" {
		t.Fatalf("应当解出那 1 张卡，got %d: %+v", len(movies), movies)
	}
}

// TestRankingsHTMLRegionBlocked 地区封锁页是 HTTP 200 的短页面 ——
// 必须变成 error，不能是空切片。当成空切片的话上层会把它读成
// 「这个榜就这些片」，界面上是一片空白而真正的原因完全看不见。
func TestRankingsHTMLRegionBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `<html><body><h2>由於版權限制，本站禁止了你的網路所在國家的訪問</h2></body></html>`)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	movies, err := c.RankingsHTML(context.Background(), "daily", "censored")
	if err == nil {
		t.Fatalf("地区封锁页必须返回 error，got %d 部影片", len(movies))
	}
	if !strings.Contains(err.Error(), "版权限制") {
		t.Errorf("错误文案应当讲清是地区封锁，got %q", err.Error())
	}
}

// TestRankingsHTMLEmptyPageIsNotAnError 「这个档今天确实没片」不是失败。
//
// 实测 weekly + uncensored 就是这样：HTTP 200、一张卡都没有。
// 返回空切片 + nil，让上层能把「空榜」与「抓失败」分开处理。
func TestRankingsHTMLEmptyPageIsNotAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<div class="movie-list h cols-4"></div>`)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	movies, err := c.RankingsHTML(context.Background(), "weekly", "uncensored")
	if err != nil {
		t.Fatalf("空榜不该是错误: %v", err)
	}
	if len(movies) != 0 {
		t.Errorf("空榜应当是 0 部，got %d", len(movies))
	}
}

// TestMovieMagnetsHTML 详情页磁链：URL 是 /v/<id>，返回解析结果，并命中缓存
// （同一部片的详情页在详情面板里会被反复打开）。
func TestMovieMagnetsHTML(t *testing.T) {
	var hits int
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotPath = r.URL.Path
		_, _ = fmt.Fprint(w, magnetPageFixture)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	ctx := context.Background()

	magnets, err := c.MovieMagnetsHTML(ctx, "X1bYJ")
	if err != nil {
		t.Fatalf("MovieMagnetsHTML: %v", err)
	}
	if gotPath != "/v/X1bYJ" {
		t.Errorf("路径应当是 /v/X1bYJ，got %q", gotPath)
	}
	if len(magnets) != 3 {
		t.Fatalf("应当解出 3 条磁链，got %d", len(magnets))
	}
	if magnets[0].Hash != "7157acdc7ec80b03da994cf1e847ee0e40293d00" {
		t.Errorf("hash 解错了，got %q", magnets[0].Hash)
	}

	// 第二次同一部片：命中缓存，不再打上游。
	if _, err := c.MovieMagnetsHTML(ctx, "/v/X1bYJ"); err != nil {
		t.Fatalf("MovieMagnetsHTML(cached): %v", err)
	}
	if hits != 1 {
		t.Errorf("同一部片第二次不该再打上游，got %d 次", hits)
	}
}

// TestMovieMagnetsHTMLHTTPError HTTP 非 200 要有可读文案。
//
// 302 是其中最重要的一条：官网对「要登录才给看」的页面回 302 → /login
// （/rankings/top 就是这样），而两个 http.Client 都不跟随重定向，
// 所以这里应当看到 302 而不是一张登录页解出来的 0 条。
func TestMovieMagnetsHTMLHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/login")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.MovieMagnetsHTML(context.Background(), "TOPONLY")
	if err == nil {
		t.Fatal("302 应当返回 error")
	}
	if !strings.Contains(err.Error(), "302") {
		t.Errorf("错误文案里应当带上状态码，got %q", err.Error())
	}
}
