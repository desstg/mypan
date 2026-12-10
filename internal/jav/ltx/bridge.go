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

	// 2.5) 18+ 免责对话框（2026-12-10 站点改版后新增的那道门）。
	//
	// 站点现在首次打开会弹一个 `<dialog class="gate">`「Disclaimer /
	// I am 18+ · Enter」，此时页面正文只有 5KB、`#app` 上没有 ready ——
	// 所有 API 一律回 403「请先完成人机验证」（reason=verify）。
	//
	// 点掉它只做一件事：往 localStorage 写 `ltx.disclaimer`。**主应用要
	// 重新加载一次才会渲染**，所以点过之后必须再 scrape 一次；否则页面
	// 永远停在那个对话框上，probe 永远拿不到 ready（这就是 2026-12-10
	// 之前「LTX 页很多天没有新内容」的全部原因）。
	//
	// 这不是「绕过验证」：18+ 只是一个前端同意框，真正的 Turnstile 之后
	// 照常要过（trawl 的 tier 4 负责）。这里做的事与真人用户在浏览器里点
	// 那颗「I am 18+ · Enter」完全同一件。
	// 探不到 gate 不算失败：老版本站点没有它，页面结构再变也可能问不出来。
	// 真正有没有进去由下面那次 probe 判，别在这里武断报死。
	if dismissed, gerr := t.dismissAgeGate(); gerr == nil && dismissed {
		if err := t.post("/sessions/"+trawlSession+"/scrape", map[string]any{"url": t.siteURL + "/"}, &nav); err != nil {
			return err
		}
	}

	// 3) 用页面状态确认「真的进去了」：Turnstile 没过时 #app 不会变成 ready。
	//
	// **必须轮询**：重新加载之后主应用要渲染一会儿（实测 3~5 秒才把 #app
	// 标成 ready），只问一次会在页面还是空壳时报出假的「人机验证未通过」。
	// 12 × 1.5s ≈ 18 秒，比一次 scrape 的过盾时间还短，不会把会话拖住太久。
	const (
		probeAttempts = 12
		probeInterval = 1500 * time.Millisecond
	)
	probe := `JSON.stringify({ready: !!(document.getElementById('app')||{}).className?.includes?.('ready'), title: document.title})`
	for attempt := 0; attempt < probeAttempts; attempt++ {
		var state struct {
			Value string `json:"value"`
		}
		if err := t.post("/sessions/"+trawlSession+"/eval", map[string]any{"expression": probe, "maxTimeout": 60000}, &state); err != nil {
			return err
		}
		if strings.Contains(state.Value, `"ready":true`) {
			t.ready = true
			return nil
		}
		if attempt < probeAttempts-1 {
			time.Sleep(probeInterval)
		}
	}
	return ErrNeedVerify
}

// ageGateScript 点掉站点的 18+ 免责对话框。
//
// 返回 {gate: 有没有这个框, dismissed: 点没点, text: 那颗按钮的文字}。
// 按钮按「文字里含 18」挑，挑不到就退回第一颗 —— 站点换语言时（English /
// 中文切换）按钮文字会变，但「18」这个数字两种语言里都在。
const ageGateScript = `(async () => {
  const gate = document.querySelector('dialog.gate') || document.querySelector('.gate');
  if (!gate) return JSON.stringify({ gate: false, dismissed: false });
  const btns = Array.from(gate.querySelectorAll('button'));
  const enter = btns.find(b => /18/.test(b.innerText || '')) || btns[0];
  if (!enter) return JSON.stringify({ gate: true, dismissed: false });
  enter.click();
  await new Promise(r => setTimeout(r, 600));
  return JSON.stringify({ gate: true, dismissed: true, text: (enter.innerText || '').trim() });
})()`

// dismissAgeGate 执行 ageGateScript，返回「是否点掉了那个 18+ 框」。
func (t *trawlClient) dismissAgeGate() (bool, error) {
	var out struct {
		Value string `json:"value"`
	}
	if err := t.post("/sessions/"+trawlSession+"/eval", map[string]any{
		"expression": ageGateScript,
		"maxTimeout": 30000,
	}, &out); err != nil {
		return false, err
	}
	var state struct {
		Gate      bool   `json:"gate"`
		Dismissed bool   `json:"dismissed"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal([]byte(out.Value), &state); err != nil {
		return false, fmt.Errorf("18+ 框探测返回的不是预期 JSON: %w（%s）", err, truncate(out.Value, 160))
	}
	return state.Dismissed, nil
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
