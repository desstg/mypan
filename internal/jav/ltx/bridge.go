package ltx

// 这一份是「trawl 客户端」：把 LTX 站的三层防护交给自托管的 trawl 处理。
//
// # 为什么是 trawl 而不是 FlareSolverr（2026-12-01 实测对比）
//
//	                       FlareSolverr 3.5.0        trawl 1.12.0
//	  Cloudflare 盾          能过                       能过
//	  Turnstile 人机验证     过不去，只能人工点          自动过
//	  页面内执行 JS          不支持                     /sessions/:id/eval
//	  自定义请求头透传       丢弃（Origin 丢失 → 428） 不需要（同源 fetch 自动带）
//
// 最后一条正是 FlareSolverr 的死穴：`/api/crypto/session` 校验 Origin，而它的
// `request.post` 不转发自定义 headers，带不带 Origin 都回 `reason:origin`。
// trawl 的 eval 跑在**真实页面**里，浏览器按同源策略自动带上正确 Origin ——
// 问题从根上消失，也不再需要在本机开一个 Edge 窗口。
//
// # 三步调用
//
//	POST /sessions                      {"id","keepPage":true,"proxy":"…"}
//	POST /sessions/{id}/scrape          {"url": 站点首页}       ← 过 CF + Turnstile
//	POST /sessions/{id}/eval            {"expression": <协议 JS>} ← 握手+查询+解密
//
// `keepPage` 是必须的：eval 要在**同一个**页面的 JS 上下文里跑，才有同源 fetch。
//
// # 代理不是可选项
//
// 实测：trawl 直连本站会被判 `datacenter-ip-blocked`（拿到 cf_clearance 但
// 跳转永远不完成）。配上代理之后 tier=1 就通。所以 proxy 必须传。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// trawlSession 是我们在 trawl 里用的固定会话名。
//
// 用固定名而不是每次新建：同一个会话复用 cookies 与 Turnstile 的票，
// 重复请求就不必再过一次验证（实测首次 ~15 秒，之后几百毫秒）。
const trawlSession = "ltx"

// trawlClient 调 trawl 的 HTTP API。
type trawlClient struct {
	baseURL string
	proxy   string
	siteURL string
	http    *http.Client
	// ready 记「这个进程内是否已经确保过会话 + 过一次盾」。
	//
	// 不清成 false 的话过期后要等到失败才发现；所以每次失败会置回 false，
	// 下一次调用重新预热。用普通 bool 就够 —— 调用方本身是串行使用的
	// （一个详情页一次查询），没有并发竞争的必要。
	ready bool
}

func newTrawlClient(rawURL, proxyURL, siteURL string) *trawlClient {
	base := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if base == "" {
		return nil
	}
	return &trawlClient{
		baseURL: base,
		proxy:   strings.TrimSpace(proxyURL),
		siteURL: strings.TrimRight(strings.TrimSpace(siteURL), "/"),
		// 单次 scrape 可能要过盾，给足时间。trawl 自己的 SCRAPE_MAX_TIMEOUT_MS
		// 默认 60 秒，这里放宽到 180 秒（首次过盾实测 15~20 秒）。
		http: &http.Client{Timeout: 180 * time.Second},
	}
}

// available 报告是否配置了 trawl。
func (t *trawlClient) available() bool { return t != nil && t.baseURL != "" }

// ————————————————————— 底层调用 —————————————————————

// post 发一次 JSON 请求。
func (t *trawlClient) post(path string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, t.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		return fmt.Errorf("连不上 trawl（%s 在跑吗？）: %w", t.baseURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return err
	}
	// 409 = 会话忙（同一会话同一时刻只能一个请求）。这不是故障，
	// 上层重试一次就够，所以单独区分出来。
	if resp.StatusCode == http.StatusConflict {
		return errTrawlBusy
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("trawl 返回 %d: %s", resp.StatusCode, truncate(string(raw), 240))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("trawl 响应解析失败: %w（%s）", err, truncate(string(raw), 160))
	}
	return nil
}

// errTrawlBusy 表示会话正忙（并发请求同一会话）。
var errTrawlBusy = fmt.Errorf("trawl 会话忙")

// ————————————————————— 三步调用 —————————————————————

// ensure 保证会话存在且已经过一次盾。
//
// 已就绪时是**零开销**的（只读一个 bool）；首次或失效后才会真的打请求。
func (t *trawlClient) ensure() error {
	if t.ready {
		return nil
	}

	// 1) 建会话。重复创建返回 409 也无所谓 —— 说明它已经在，直接复用。
	req := map[string]any{
		"id":       trawlSession,
		"keepPage": true,
	}
	if t.proxy != "" {
		// 必填项：直连会被判机房 IP（见文件头）。
		req["proxy"] = t.proxy
	}
	if err := t.post("/sessions", req, nil); err != nil && err != errTrawlBusy {
		// 409（已存在）之外的错误才真算失败。
		if !strings.Contains(err.Error(), "409") && !strings.Contains(err.Error(), "already") {
			return err
		}
	}

	// 2) 打开站点首页：这一步让 trawl 把 CF 盾 + Turnstile 过一次。
	//
	// 注意返回的 content 可能是空的 —— keepPage 模式下页面被保留，
	// 不随这次请求回传。所以「拿到内容」不是成功判据，能返回 200 就算过。
	var nav struct {
		Status     string `json:"status"`
		Tier       int    `json:"tier"`
		StatusCode int    `json:"statusCode"`
		Content    string `json:"content"`
	}
	if err := t.post("/sessions/"+trawlSession+"/scrape", map[string]any{"url": t.siteURL + "/"}, &nav); err != nil {
		return err
	}
	// 用页面状态确认「真的进去了」：Turnstile 没过时 #app 不会变成 ready。
	var state struct {
		Value string `json:"value"`
	}
	probe := `JSON.stringify({ready: !!(document.getElementById('app')||{}).className?.includes?.('ready'), title: document.title})`
	if err := t.post("/sessions/"+trawlSession+"/eval", map[string]any{"expression": probe, "maxTimeout": 60000}, &state); err != nil {
		return err
	}
	if !strings.Contains(state.Value, `"ready":true`) {
		return ErrNeedVerify
	}
	t.ready = true
	return nil
}

// evalJSON 在页面里跑一段 JS（返回 JSON 字符串），解到 out。
func (t *trawlClient) evalJSON(expression string, out any) error {
	if err := t.ensure(); err != nil {
		return err
	}
	var resp struct {
		Value string `json:"value"`
	}
	if err := t.post("/sessions/"+trawlSession+"/eval", map[string]any{
		"expression": expression,
		"maxTimeout": 120000,
	}, &resp); err != nil {
		if err == errTrawlBusy {
			// 忙一次就等一拍重试，仍忙才算失败（同一 session 只能串行）。
			time.Sleep(700 * time.Millisecond)
			if err2 := t.post("/sessions/"+trawlSession+"/eval", map[string]any{
				"expression": expression, "maxTimeout": 120000,
			}, &resp); err2 != nil {
				return err2
			}
		} else {
			// 会话可能被 trawl 回收了：置回未就绪，让下一次重新预热。
			t.ready = false
			return err
		}
	}
	if err := json.Unmarshal([]byte(resp.Value), out); err != nil {
		return fmt.Errorf("页面返回的不是预期 JSON: %w（%s）", err, truncate(resp.Value, 200))
	}
	return nil
}
