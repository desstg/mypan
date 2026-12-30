package ltx

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTrawl 用 httptest 模拟 trawl 的会话/页面状态机，验证 bridge.ensure 在
// 2026-12-28 站点改版后的行为：点 18+ 门后不再二次 scrape；human-check 用
// solveCaptchas 解；解不出时把真实原因带出来；旧版 trawl 没有该端点时退回轮询。
type fakeTrawl struct {
	mu          sync.Mutex
	creates     int
	deletes     int
	scrapes     int
	gateClicks  int
	retryClicks int
	solveCalls  int

	gateClicked bool
	states      []trawlPageState
	stateIdx    int
	solveMode   string // ""|"empty" → solved=[]；"solved" → solved=[turnstile]；"error" → 500；"notfound" → 404
	// scrapeCookies 记录最近一次 /scrape 请求里携带的导入 cookie。
	scrapeCookies []Cookie
	// claimValue 是模拟 /api/resources/claim 的页面返回值（eval 的 value 原始 JSON 字符串）。
	claimValue string
	claimCalls int
}

func (f *fakeTrawl) writeValue(w http.ResponseWriter, v any) {
	raw, _ := json.Marshal(v)
	_ = json.NewEncoder(w).Encode(map[string]string{"value": string(raw)})
}

func (f *fakeTrawl) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodDelete && r.URL.Path == "/sessions/"+trawlSession:
		f.deletes++
		_, _ = w.Write([]byte(`{"ok":true}`))
	case r.Method == http.MethodPost && r.URL.Path == "/sessions":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["id"] != trawlSession || body["keepPage"] != true {
			http.Error(w, "bad session request", http.StatusBadRequest)
			return
		}
		f.creates++
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"ltx","keepPage":true}`))
	case r.Method == http.MethodPost && r.URL.Path == "/sessions/"+trawlSession+"/scrape":
		var body struct {
			Cookies []Cookie `json:"cookies"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.scrapeCookies = body.Cookies
		f.scrapes++
		_, _ = w.Write([]byte(`{"tier":4,"statusCode":200,"html":"<dialog class=\"gate\"></dialog>"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/sessions/"+trawlSession+"/eval":
		var body struct {
			Expression string `json:"expression"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case body.Expression == pageStateScript:
			var st trawlPageState
			if !f.gateClicked {
				st = trawlPageState{Gate: true, Text: "export Disclaimer English"}
			} else {
				idx := f.stateIdx
				if idx >= len(f.states) {
					idx = len(f.states) - 1
				}
				st = f.states[idx]
				f.stateIdx++
			}
			f.writeValue(w, st)
		case body.Expression == ageGateScript:
			f.gateClicked = true
			f.gateClicks++
			f.writeValue(w, map[string]any{"gate": true, "dismissed": true, "text": "I am 18+ · Enter"})
		case strings.Contains(body.Expression, "#app .boot button"):
			f.retryClicks++
			f.writeValue(w, "clicked")
		case strings.Contains(body.Expression, "/api/resources/claim"):
			f.claimCalls++
			_ = json.NewEncoder(w).Encode(map[string]string{"value": f.claimValue})
		default:
			http.Error(w, "unexpected eval expression", http.StatusBadRequest)
		}
	case r.Method == http.MethodPost && r.URL.Path == "/sessions/"+trawlSession+"/solveCaptchas":
		f.solveCalls++
		switch f.solveMode {
		case "solved":
			_, _ = w.Write([]byte(`{"attempted":["turnstile"],"solved":["turnstile"]}`))
		case "error":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"Scrape deadline exceeded"}`))
		case "notfound":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`"NOT_FOUND"`))
		default:
			_, _ = w.Write([]byte(`{"attempted":["turnstile"],"solved":[]}`))
		}
	default:
		http.NotFound(w, r)
	}
}

func newFakeTrawl(t *testing.T, f *fakeTrawl) *trawlClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	old := trawlPollInterval
	trawlPollInterval = time.Millisecond
	t.Cleanup(func() { trawlPollInterval = old })
	return &trawlClient{
		baseURL: srv.URL,
		proxy:   "http://192.0.2.10:7893",
		siteURL: "https://ltx.example",
		http:    &http.Client{Timeout: 5 * time.Second},
	}
}

// 点掉 18+ 门后，页面直接渲染并最终加 ready：整个过程只能 scrape 一次。
// 旧实现会在点门后再次 scrape（trawl 会 500 并杀掉会话），且只认 ready。
func TestEnsureClicksGateWithoutRescrapeAndWaitsReady(t *testing.T) {
	f := &fakeTrawl{states: []trawlPageState{
		{Text: "export Jasna-LTX Library"},      // SSR 骨架，还没有 ready
		{Ready: true, Text: "export Jasna-LTX"}, // 应用加载完成
	}}
	c := newFakeTrawl(t, f)

	if err := c.ensure(); err != nil {
		t.Fatalf("ensure 失败: %v", err)
	}
	if !c.ready {
		t.Fatal("ensure 成功后 ready 应为 true")
	}
	if f.scrapes != 1 {
		t.Fatalf("scrape 次数 = %d，应为 1（点门后不得重新 scrape）", f.scrapes)
	}
	if f.creates != 1 || f.deletes < 1 {
		t.Fatalf("会话应当先删旧再新建: creates=%d deletes=%d", f.creates, f.deletes)
	}
	if f.gateClicks != 1 {
		t.Fatalf("18+ 门点击次数 = %d，应为 1", f.gateClicks)
	}
	if f.solveCalls != 0 || f.retryClicks != 0 {
		t.Fatalf("正常路径不应调用解验证码或点 Retry: solve=%d retry=%d", f.solveCalls, f.retryClicks)
	}

	// 已就绪时零开销：再调一次不发任何请求。
	before := f.creates + f.deletes + f.scrapes + f.gateClicks
	if err := c.ensure(); err != nil {
		t.Fatalf("第二次 ensure 失败: %v", err)
	}
	after := f.creates + f.deletes + f.scrapes + f.gateClicks
	if after != before {
		t.Fatalf("已就绪后仍然发了请求: before=%d after=%d", before, after)
	}
}

// 点门后前端拿到 403 verify 动态渲染 Turnstile（#app > .boot.human-check）：
// 必须调用 trawl 2.x 的 solveCaptchas；解出后等应用回调把 #app 变 ready。
func TestEnsureSolvesTurnstileRenderedAfterGate(t *testing.T) {
	f := &fakeTrawl{
		solveMode: "solved",
		states: []trawlPageState{
			{Boot: "boot human-check", Human: true, Text: "export"},
			{Boot: "boot human-check", Human: true, Text: "export"},
			{Ready: true, Text: "export Jasna-LTX Library"},
		},
	}
	c := newFakeTrawl(t, f)

	if err := c.ensure(); err != nil {
		t.Fatalf("ensure 失败: %v", err)
	}
	if !c.ready {
		t.Fatal("解出 Turnstile 后应变为 ready")
	}
	if f.scrapes != 1 {
		t.Fatalf("scrape 次数 = %d，应为 1", f.scrapes)
	}
	if f.solveCalls != 1 {
		t.Fatalf("solveCaptchas 次数 = %d，应为 1", f.solveCalls)
	}
	if f.retryClicks != 0 {
		t.Fatalf("成功路径不应点 Retry: %d", f.retryClicks)
	}
}

// Turnstile 返回 600010 类错误（solved=[]）时：带站点文案与明确原因返回
// ErrNeedVerify，而不是只报一句模糊的「未通过」或一直轮询到超时。
func TestEnsureReportsTurnstileRejection(t *testing.T) {
	f := &fakeTrawl{
		solveMode: "empty",
		states: []trawlPageState{
			{Boot: "boot human-check", Human: true, Failed: true, Text: "export Verification failed. Retry Retry"},
		},
	}
	c := newFakeTrawl(t, f)

	err := c.ensure()
	if err == nil {
		t.Fatal("Turnstile 失败时 ensure 应返回错误")
	}
	if !errors.Is(err, ErrNeedVerify) {
		t.Fatalf("错误应包裹 ErrNeedVerify，实际: %v", err)
	}
	for _, want := range []string{"Turnstile 验证失败", "Verification failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误信息缺少 %q: %v", want, err)
		}
	}
	if c.ready {
		t.Fatal("失败后 ready 应为 false")
	}
	if f.solveCalls != 1 {
		t.Fatalf("solveCaptchas 次数 = %d，应为 1", f.solveCalls)
	}
	if f.scrapes != 1 {
		t.Fatalf("scrape 次数 = %d，应为 1", f.scrapes)
	}
}

// trawl 的 solveCaptchas 自己超时/500 时，要把 trawl 的原始错误带出来。
func TestEnsureSurfacesTurnstileSolveError(t *testing.T) {
	f := &fakeTrawl{
		solveMode: "error",
		states: []trawlPageState{
			{Boot: "boot human-check", Human: true, Text: "export"},
		},
	}
	c := newFakeTrawl(t, f)

	err := c.ensure()
	if err == nil || !errors.Is(err, ErrNeedVerify) {
		t.Fatalf("应返回包裹 ErrNeedVerify 的错误，实际: %v", err)
	}
	for _, want := range []string{"Turnstile 未通过", "Scrape deadline exceeded"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误信息缺少 %q: %v", want, err)
		}
	}
}

// 站点首页 API 偶发网络失败时页面是普通 .boot（Server unreachable）并带 Retry：
// ensure 点一次页面里的重试按钮，随后出现 human-check 就继续走解验证码流程。
func TestEnsureClicksPageRetryThenSolvesTurnstile(t *testing.T) {
	f := &fakeTrawl{
		solveMode: "solved",
		states: []trawlPageState{
			{Boot: "boot", Error: true, Text: "export Server unreachable. Check your connection and retry Retry"},
			{Boot: "boot human-check", Human: true, Text: "export"},
			{Boot: "boot human-check", Human: true, Text: "export"},
			{Ready: true, Text: "export Jasna-LTX Library"},
		},
	}
	c := newFakeTrawl(t, f)

	if err := c.ensure(); err != nil {
		t.Fatalf("ensure 失败: %v", err)
	}
	if f.retryClicks != 1 {
		t.Fatalf("页面 Retry 点击次数 = %d，应为 1", f.retryClicks)
	}
	if f.solveCalls != 1 {
		t.Fatalf("solveCaptchas 次数 = %d，应为 1", f.solveCalls)
	}
	if f.scrapes != 1 {
		t.Fatalf("scrape 次数 = %d，应为 1", f.scrapes)
	}
}

// 旧版 trawl（<2.0）没有 /solveCaptchas（404）：不能当成致命错误，
// 退回轮询，页面自动过盾后仍能成功。
func TestEnsureToleratesOldTrawlWithoutSolveEndpoint(t *testing.T) {
	f := &fakeTrawl{
		solveMode: "notfound",
		states: []trawlPageState{
			{Boot: "boot human-check", Human: true, Text: "export"},
			{Ready: true, Text: "export Jasna-LTX Library"},
		},
	}
	c := newFakeTrawl(t, f)

	if err := c.ensure(); err != nil {
		t.Fatalf("旧版 trawl 应退回轮询并成功，实际: %v", err)
	}
	if !c.ready || f.solveCalls != 1 || f.scrapes != 1 {
		t.Fatalf("状态不对: ready=%v solve=%d scrapes=%d", c.ready, f.solveCalls, f.scrapes)
	}
}

// isTrawlTransient 只把忙/5xx 当可重试，不把 4xx 参数错当忙。
func TestIsTrawlTransient(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errTrawlBusy, false},
		{fmt.Errorf("trawl 返回 429: busy"), true},
		{fmt.Errorf("trawl 返回 500: {\"error\":\"Scrape deadline exceeded\"}"), true},
		{fmt.Errorf("trawl 返回 503: unavailable"), true},
		{fmt.Errorf("trawl 返回 400: bad request"), false},
		{fmt.Errorf("trawl 返回 404: NOT_FOUND"), false},
	}
	for _, tc := range cases {
		if got := isTrawlTransient(tc.err); got != tc.want {
			t.Errorf("isTrawlTransient(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
