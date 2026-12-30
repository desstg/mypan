// Package ltx 是 LTX 资源库（Jasna-LTX，https://ltxlib.dpdns.org）的客户端。
//
// # 它解决什么
//
// LTX 修复版（`xxx_LTX.mp4` 那种用新模型重制的片）的磁链 / ed2k 集中在这个站上。
// 项目的「磁力链接」tab 来自 JAVDB / JAVBUS，评论区里偶尔有人贴；而这一站是
// **专门收 LTX 版**的库，一查就有。
//
// # 三层防护
//
// 这套协议是从它的前端 bundle 逐字逆出来的（2026-12-01）：
//
//  1. **Cloudflare 盾**：直连/普通客户端一律 403（TLS 指纹被认出来，不是墙）。
//  2. **Turnstile 人机验证**：首次进站要过一次。
//  3. **自建加密协议**：ECDH P-256 握手 + HKDF 派生 + AES-256-GCM（见 crypto.go）。
//
// 1、2 交给自托管的 **trawl**（它跑真浏览器，能自动过 Turnstile）；
// 第 3 层在**页面上下文里**用原生 WebCrypto 实现 —— 因为 `/api/crypto/session`
// 校验 `Origin`，而只有在页面里 fetch 才会自动带上正确的 Origin。
//
// # 为什么不用 FlareSolverr
//
// 实测它过不了这一站：`request.post` **不转发自定义 headers**（Origin 丢失 →
// `{"error":"请从网页上操作","reason":"origin"}`），而且它不支持页面内执行 JS
// （`request.execute` 是无效命令）。trawl 的 `/sessions/:id/eval` 正好补上。
package ltx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// defaultBase 是该站默认地址（设置里可改）。
const defaultBase = "https://ltxlib.dpdns.org"

// maxBodyBytes 限制响应读取量。
const maxBodyBytes = 8 << 20

// ErrRateLimited 表示站点回了「请求过于频繁」，并可能带一个建议等待秒数。
//
// 它是**必须被尊重的**，不是普通失败：站点明确说了「一分钟后再试」
// （实测 `{"error":"请求过于频繁，请一分钟后再试","reason":"rate","retry_after":60}`），
// 继续打只会让限流窗口越来越长，最终把 trawl 也拖垮
// （2026-12-03 实测：后台扫全库时连着打，trawl 被 OOM 杀掉，整站不可用）。
//
// 上层（ltx_sweepOnce）据此**停一轮**，而不是换个番号接着问。
type ErrRateLimited struct {
	// RetryAfter 是站点建议的等待时长；0 表示没给（用默认值）。
	RetryAfter time.Duration
}

func (e *ErrRateLimited) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("LTX 站限流：请 %s 后再试", e.RetryAfter)
	}
	return "LTX 站限流：请稍后再试"
}

// ErrNeedVerify 表示这一站的 Turnstile 人机验证没过（或会话被回收）。
//
// 它不是「失败」而是一个**可重试**的状态：上层置回未就绪、下次调用会重新
// 预热（重新过盾）。只有反复出现才说明真的有问题（比如出口 IP / 浏览器环境
// 被 Cloudflare 判为风险，Turnstile 返回 600010，或 trawl 的解验证码失败）。
var ErrNeedVerify = errors.New("LTX 站点的人机验证（Turnstile）未通过：检查 trawl 版本、代理出口是否被 Cloudflare 判风险")

// Options 构造客户端。
type Options struct {
	// BaseURL 是站点地址，空则用 defaultBase。
	BaseURL string
	// TrawlURL 是 trawl 的地址（如 http://192.168.31.4:8191）。
	// **必填**：这一站的 Cloudflare + Turnstile 都要靠它。
	TrawlURL string
	// ProxyURL 是 trawl 出网用的代理。
	//
	// ⚠️ 实测必填：trawl 直连本站会被判 `datacenter-ip-blocked`
	// （拿到 cf_clearance 但跳转永远不完成）。
	ProxyURL string
	// Timeout 是单次调用的上限，默认 180 秒（首次过盾要十几秒）。
	Timeout time.Duration
	// CookieFile 是正常浏览器导出的 LTX 验证 cookie 文件（JSON）。
	//
	// 可选：文件存在时导入 trawl 会话以复用真人浏览器的 ltx_pass 通行证，
	// 绕开对自动化浏览器必败的动态 Turnstile；不存在则退回自动过盾流程。
	CookieFile string
}

// Client 是 LTX 客户端。可安全并发使用。
type Client struct {
	base  string
	trawl *trawlClient
	mu    sync.Mutex
	// 查询结果的内存缓存（见 items.go 的 queryCache）。
	queryMu    sync.Mutex
	queryCache map[string]queryCacheEntry
}

// New 构造客户端。
func New(opts Options) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = defaultBase
	}
	trawlURL := strings.TrimSpace(opts.TrawlURL)
	if trawlURL == "" {
		return nil, fmt.Errorf("未配置 trawl 地址：LTX 资源库有 Cloudflare + 人机验证，必须靠它才能取到数据")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 180 * time.Second
	}
	return &Client{
		base:       base,
		trawl:      newTrawlClient(trawlURL, opts.ProxyURL, base, opts.CookieFile),
		queryCache: map[string]queryCacheEntry{},
	}, nil
}

// BaseURL 返回站点地址（测试与日志用）。
func (c *Client) BaseURL() string { return c.base }

// Health 报告这一档是否可用（配了 trawl 就算可用）。
func (c *Client) Health() error {
	if c.trawl == nil || !c.trawl.available() {
		return fmt.Errorf("未配置 trawl")
	}
	return nil
}

// 保留 http 包引用（crypto.go 里用了 http.MethodPost，这里也留一处，
// 避免将来拆分文件时漏 import）。
var _ = http.MethodGet

// ctxWithTimeout 给单次调用套一个上限。
func ctxWithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}
