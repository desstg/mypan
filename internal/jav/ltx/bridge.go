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
	// cookieFile 是正常浏览器导出的验证 cookie 文件（见 cookies.go）。
	// 为空或文件不存在时退回 Turnstile 自动过盾流程。
	cookieFile string
	http       *http.Client
	// ready 记「这个进程内是否已经确保过会话 + 过一次盾」。
	//
	// 不清成 false 的话过期后要等到失败才发现；所以每次失败会置回 false，
	// 下一次调用重新预热。用普通 bool 就够 —— 调用方本身是串行使用的
	// （一个详情页一次查询），没有并发竞争的必要。
	ready bool
}

func newTrawlClient(rawURL, proxyURL, siteURL, cookieFile string) *trawlClient {
	base := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if base == "" {
		return nil
	}
	return &trawlClient{
		baseURL:    base,
		proxy:      strings.TrimSpace(proxyURL),
		siteURL:    strings.TrimRight(strings.TrimSpace(siteURL), "/"),
		cookieFile: strings.TrimSpace(cookieFile),
		// 单次 scrape 可能要过盾，给足时间。trawl 自己的 SCRAPE_MAX_TIMEOUT_MS
		// 默认 60 秒，这里放宽到 180 秒（首次过盾实测 15~20 秒）。
		http: &http.Client{Timeout: 180 * time.Second},
	}
}

// available 报告是否配置了 trawl。
func (t *trawlClient) available() bool { return t != nil && t.baseURL != "" }

// ————————————————————— 底层调用 —————————————————————

// call 发一次 trawl 请求（POST/DELETE 等）。
func (t *trawlClient) call(method, path string, body any, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, t.baseURL+path, rdr)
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

// post 发一次 JSON 请求。
func (t *trawlClient) post(path string, body any, out any) error {
	return t.call(http.MethodPost, path, body, out)
}

// deleteSession 尽力删除当前 trawl 会话（失败无所谓：可能本来就不存在）。
func (t *trawlClient) deleteSession() {
	_ = t.call(http.MethodDelete, "/sessions/"+trawlSession, nil, nil)
}

// errTrawlBusy 表示会话正忙（并发请求同一会话）。
var errTrawlBusy = fmt.Errorf("trawl 会话忙")

// isTrawlTransient 报告错误是否属于「trawl 暂时忙/启动中」这类可以短等重试的情况。
func isTrawlTransient(err error) bool {
	if err == nil || err == errTrawlBusy {
		return false
	}
	msg := err.Error()
	for _, s := range []string{"429", "500", "503", "Scrape deadline exceeded", "busy", "PoolExhausted"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// ————————————————————— 三步调用 —————————————————————

// ————————————————————— 页面状态机（2026-12-28 站点改版后） —————————————————————

// trawlPageState 是页面当前所处的阶段（ensure 轮询用）。
type trawlPageState struct {
	Ready  bool   `json:"ready"`
	Gate   bool   `json:"gate"`
	Boot   string `json:"boot"`
	Human  bool   `json:"human"`
	Failed bool   `json:"failed"`
	Error  bool   `json:"error"`
	Text   string `json:"text"`
}

// pageStateScript 读页面状态。只看 DOM，不做任何动作。
//
// 站点（2026-12-28 实测）启动流程：
//   - 首屏：SSR 的 18+ 声明门 dialog.gate（body 里是 Disclaimer…）；
//   - 点门后：先露出 SSR 的目录骨架（#app 里 .ssr-app，此时还没有 ready），
//     随后应用调首页 API；若该请求的响应是 403 {reason:"verify",sitekey}，
//     应用把 #app 替换成 <div class="boot human-check">（里面是 Turnstile 部件）；
//     通过验证后应用重试首页 API 成功，才调用 w_() 给 #app 加 class "ready"。
//   - 若首页 API 网络失败，页面是 .boot（没有 human-check），文案 Server unreachable / 加载失败。
const pageStateScript = `JSON.stringify((() => {
  const app = document.getElementById('app');
  const boot = app ? app.querySelector('.boot') : null;
  const txt = (document.body ? document.body.innerText : '') || '';
  return {
    ready: !!(app && app.className && app.className.includes('ready')),
    gate: !!document.querySelector('dialog.gate') || !!document.querySelector('.gate'),
    boot: boot ? boot.className : '',
    human: !!(boot && /human-check/.test(boot.className || '')),
    failed: /Verification failed|验证失败|验证组件加载失败/.test(txt),
    error: /Server unreachable|加载失败|Failed to load/.test(txt),
    text: txt.slice(0, 120).replace(/\s+/g, ' ')
  };
})())`

// evalValue 直接在保留页面上求值（不触发 ensure，避免递归）。
func (t *trawlClient) evalValue(expression string, maxTimeoutMS int) (string, error) {
	var out struct {
		Value string `json:"value"`
	}
	if err := t.post("/sessions/"+trawlSession+"/eval", map[string]any{
		"expression": expression,
		"maxTimeout": maxTimeoutMS,
	}, &out); err != nil {
		return "", err
	}
	return out.Value, nil
}

// pageState 读当前页面阶段。
func (t *trawlClient) pageState() (trawlPageState, error) {
	var st trawlPageState
	raw, err := t.evalValue(pageStateScript, 20000)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return st, fmt.Errorf("页面状态返回的不是预期 JSON: %w（%s）", err, truncate(raw, 160))
	}
	return st, nil
}

// solveTurnstile 请 trawl 2.x 去解当前页面动态渲染出来的 Turnstile 验证码。
//
// 为什么必须显式调用：站点不是靠跳转触发 Turnstile，而是在 scrape 完成之后，
// 由前端拿到 API 的 403 verify 响应才动态 render 出来。trawl 的 scrape 期自动过盾
// 已经结束了，覆盖不到它；2.0.0 起提供的 /sessions/:id/solveCaptchas 正是为
// 「动作之后才出现的验证码」准备的。旧版 trawl（1.12/1.13）没有这个端点，会回 404。
func (t *trawlClient) solveTurnstile(maxTimeoutMS int) (bool, error) {
	var out struct {
		Attempted []string `json:"attempted"`
		Solved    []string `json:"solved"`
	}
	err := t.call(http.MethodPost, "/sessions/"+trawlSession+"/solveCaptchas", map[string]any{
		"awaitTypes": []string{"turnstile"},
		"maxTimeout": maxTimeoutMS,
	}, &out)
	if err != nil {
		return false, err
	}
	for _, s := range out.Solved {
		if strings.EqualFold(s, "turnstile") {
			return true, nil
		}
	}
	return false, nil
}

// trawlPollInterval 是点掉 18+ 门之后轮询页面状态的间隔。单独提出来是为了单测能调快。
var trawlPollInterval = 500 * time.Millisecond

// ensure 保证会话存在、页面已过盾且主应用真正加载完成。
//
// 已就绪时是**零开销**的（只读一个 bool）；首次或失效后才会真的打请求。
//
// 状态机与常见坑（全部为 2026-12-28 在 NAS 真机 + trawl 2.0.1 实测）：
//
//  1. 每次从**干净会话**开始：先 delete 再 create。复用一个停在失败验证页的旧会话
//     只会继续失败；trawl 的会话在超时/浏览器替换时也会被回收（后续 404）。
//     创建可能因 trawl 的单浏览器池正被别的抓取占用而 500/429 → 短等重试几次。
//  2. 首页只 scrape **一次**。首屏是 SSR 的 18+ 声明门。
//     点门后**绝对不要重新 scrape**：站点会在当前页面直接渲染；重新导航在 trawl 1.12
//     上会返回 500「Scrape deadline exceeded」并把整个会话杀掉（这正是 12-24 起
//     每天 143 次 round failed 的直接原因之一）。
//  3. 点门后轮询页面状态（500ms × 最多约 30 秒）：
//     - #app.ready → 成功；
//     - boot 含 human-check（或文案 Verification failed / 验证失败）→ 调 solveTurnstile；
//     解出后等应用回调重试 API 变 ready；解不出（例如 Turnstile 600010：出口 IP / 浏览器
//     环境被 Cloudflare 判风险）→ 立刻带原因返回 ErrNeedVerify，不傻等；
//     - boot 普通错误（Server unreachable / 加载失败）→ 点页面上的 Retry 按钮再等；
//     - 旧版 trawl 没有 solveCaptchas（404）→ 退回纯轮询，让页面自动过盾。
//  4. 旧版 `#app.ready` 仍是最终的权威判据（新版站点通过验证后依然会给 #app 加 ready）。
func (t *trawlClient) ensure() error {
	if t.ready {
		return nil
	}
	t.ready = false
	t.deleteSession()

	req := map[string]any{
		"id":       trawlSession,
		"keepPage": true,
	}
	if t.proxy != "" {
		// 必填项：直连会被判机房 IP（见文件头）。
		req["proxy"] = t.proxy
	}
	var createErr error
	for attempt := 0; attempt < 3; attempt++ {
		createErr = t.post("/sessions", req, nil)
		if createErr == nil || createErr == errTrawlBusy ||
			strings.Contains(createErr.Error(), "409") || strings.Contains(createErr.Error(), "already") {
			createErr = nil
			break
		}
		if !isTrawlTransient(createErr) {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 1500 * time.Millisecond)
	}
	if createErr != nil {
		return createErr
	}

	// 站点对自动化浏览器的动态 Turnstile 判风险（600010），但正常浏览器导出的
	// ltx_pass 通行证可以直接复用：把它随 scrape 的 cookies 参数导入 trawl 会话。
	// 每次 ensure 都重新读文件，用户刷新 cookie 后无需重启 mypan。
	cookies, _, cookieErr := loadCookiesForTrawl(t.cookieFile, time.Now())
	if cookieErr != nil {
		t.deleteSession()
		return cookieErr
	}

	var nav struct {
		Status int `json:"statusCode"`
		Tier   int `json:"tier"`
	}
	scrapeErr := error(nil)
	for attempt := 0; attempt < 2; attempt++ {
		scrapeReq := map[string]any{
			"url":        t.siteURL + "/",
			"maxTimeout": 120000,
		}
		if len(cookies) > 0 {
			scrapeReq["cookies"] = cookies
		}
		scrapeErr = t.post("/sessions/"+trawlSession+"/scrape", scrapeReq, &nav)
		if scrapeErr == nil || !isTrawlTransient(scrapeErr) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if scrapeErr != nil {
		t.deleteSession()
		return scrapeErr
	}

	state, err := t.pageState()
	if err != nil {
		t.deleteSession()
		return err
	}
	if state.Gate {
		if _, gerr := t.evalValue(ageGateScript, 30000); gerr != nil {
			t.deleteSession()
			return gerr
		}
		time.Sleep(400 * time.Millisecond)
	}

	const pollAttempts = 60 // 500ms × 60 ≈ 30 秒
	solveTried := false
	retryClicked := 0
	var last trawlPageState
	for attempt := 0; attempt < pollAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(trawlPollInterval)
		}
		st, perr := t.pageState()
		if perr != nil {
			t.deleteSession()
			return perr
		}
		last = st
		if st.Ready {
			t.ready = true
			return nil
		}
		if st.Human || st.Failed {
			if !solveTried {
				solveTried = true
				solved, serr := t.solveTurnstile(25000)
				if serr != nil {
					if strings.Contains(serr.Error(), "404") {
						// 旧版 trawl 没这个接口：退回纯轮询等页面自动过盾。
					} else {
						t.deleteSession()
						return fmt.Errorf("%w（Turnstile 未通过：%v）", ErrNeedVerify, serr)
					}
				} else if solved {
					// 解出来了：应用的回调会重试 API，继续轮询等 ready。
					continue
				} else if st.Failed {
					t.deleteSession()
					return fmt.Errorf("%w（Turnstile 验证失败：出口 IP 或浏览器环境被 Cloudflare 判为风险；站点文案：%s）", ErrNeedVerify, st.Text)
				}
			}
			if st.Failed && retryClicked < 1 {
				// 验证失败后页面有 Retry：点一次重新拿一张，给一次重试机会。
				retryClicked++
				_, _ = t.evalValue(`(() => { const b = document.querySelector('#app .boot button'); if (b) { b.click(); return 'clicked'; } return 'no-btn'; })()`, 15000)
				solveTried = false
				continue
			}
		}
		if st.Error && retryClicked < 2 {
			// 首页 API 偶发网络失败（Server unreachable / 加载失败）：点页面上的重试按钮再等。
			retryClicked++
			_, _ = t.evalValue(`(() => { const b = document.querySelector('#app .boot button'); if (b) { b.click(); return 'clicked'; } return 'no-btn'; })()`, 15000)
			continue
		}
	}
	t.deleteSession()
	return fmt.Errorf("%w（等待页面就绪超时：boot=%q text=%q）", ErrNeedVerify, last.Boot, last.Text)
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
