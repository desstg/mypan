// Package javdb 是 JAVDB 移动端 API 的客户端。
//
// 接口参数与签名协议逆向自官方 App 的抓包与重算（见 v2.go 顶部说明）：
//   - 2026-12 起请求签名换成 **X-JD v2**（每台设备登记后拿 device_id/secret，
//     请求带 4 个 x-jd-* 头，HMAC-SHA256 签 8 行 canonical）。旧的
//     `jdSignature`（md5）已被上游全端点拒绝，统一回 `UpgradeRequired`；
//   - 账号密码登录强制**图形验证码**：先 POST /v1/auth/captcha 拿图片与
//     captcha_key，再把 captcha_key + 用户输入随 /v1/sessions 一起提交；
//   - 域名会被墙，官方有多个镜像节点，用户得能自己换。
//
// 设备凭据由客户端自动登记（POST /api/v2/devices），并通过 Options.OnDeviceRegistered
// 交给上层持久化 —— 重建客户端时带上已存的凭据就不必重新登记。
package javdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxBodyBytes 限制响应读取量，防止上游异常返回超大体时吃满内存。
const maxBodyBytes = 16 << 20

// defaultSiteBase 是 JAVDB **官网**的默认地址（与 API 域名不是一回事）。
//
// 用镜像而不是 javdb.com：后者在境内**直连不通**（实测 code 000）、走代理又被
// 地区封锁页顶上。设置里那条同名字段的默认值要与它保持一致（见
// settings/registry.go 的 KeyJavSiteBase），否则「新库是镜像、重置后又变回
// javdb.com」，而症状只是「清单和演员作品永远是空的」。
const defaultSiteBase = "https://javdb580.com"

// Options 构造客户端。
type Options struct {
	Username string
	Password string
	Token    string
	APIBase  string
	// SiteBase 是官网地址，只有抓官网清单页（ListPage）用得上 ——
	// 那是 HTML 抓取，走的是另一个域名。留空则用 defaultSiteBase。
	SiteBase    string
	Timeout     time.Duration
	MinInterval time.Duration
	Retries     int
	ProxyURL    string
	// OnAuthError 在**任何一次**请求被上游判定为身份问题（token 失效 / 账号被封）
	// 时被调用一次。传 nil 表示不关心。
	//
	// 存在的理由：认证失败在 JAVDB 是 HTTP 200 + `success:0`，客户端自己只会把
	// 它当普通错误返回给调用方；而「登录状态已经失效」这件事必须落到设置里，
	// 否则设置页会一直显示「正常」—— 见 auth.go 顶部的说明。
	// 回调应尽快返回（内部实现是异步写库 + 去重），不要在回调里同步发请求。
	OnAuthError func(err error)
	// OnAuthOK 在「需要 token 的接口成功」时被调用，用来把状态翻回正常。
	// 与 OnAuthError 成对：token 换了、账号解封了，界面得能自己好回去。
	OnAuthOK func()
	// OnMirrorFallback 在「官网镜像换了、靠同族候选才抓到数据」时被调用一次。
	//
	// 用途只有一个：提醒人去把设置里的官网地址改成能用的那个，
	// 否则之后每次请求都要先打一次废地址。传 nil 表示只兜底、不通知。
	OnMirrorFallback func(from, to string)
	// DeviceID / DeviceSecret 是 X-JD v2 的设备凭据（POST /api/v2/devices 的返回）。
	// 为空时客户端会在第一次请求前自动登记一对，并通过 OnDeviceRegistered 回调交给上层保存。
	DeviceID     string
	DeviceSecret string
	// OnDeviceRegistered 在设备自动登记/重新登记成功后回调。
	// 上层应把它写进持久化设置：否则每次重建客户端都会重新登记一台「新设备」。
	OnDeviceRegistered func(deviceID, deviceSecret string)
}

// Client 是 JAVDB 客户端。可安全并发使用。
type Client struct {
	apiBase  string
	siteBase string
	// registerURL 是设备登记地址：{apiBase 的 scheme://host}/api/v2/devices。
	registerURL string
	http        *http.Client
	direct      *http.Client
	// hasProxy 记「用户显式配了代理」。官网那条路要靠它决定**先用直连还是先用代理**
	// —— 官网是按 IP 地区封人的，代理出口在国外时直连反而才是通的那条。
	hasProxy    bool
	minInterval time.Duration
	retries     int
	// onAuthError 见 Options.OnAuthError。
	onAuthError func(error)
	// onAuthOK 见 Options.OnAuthOK。
	onAuthOK func()
	// onMirrorFallback 见 Options.OnMirrorFallback。
	onMirrorFallback func(from, to string)

	mu      sync.Mutex
	token   string
	lastReq time.Time
	now     func() time.Time // 测试注入口，生产环境恒为 time.Now
	// authNotified 记上一次已经上报过的认证错误内容，用来去重：一个失效 token
	// 会让每一个请求都报同一条错，不去重就是几百次写库。
	authNotified string

	// 清单页缓存（见 listpage.go）。单独一把锁：它只在读写 map 时持有，
	// 抓取期间不持锁 —— 不然一次慢请求会把所有调用方都堵在 mu 上。
	cacheMu   sync.Mutex
	listCache map[string]listPageEntry

	// mirrorMu / mirrorWarned 是「镜像兜底」日志的去重表（见 htmlpages.go）。
	mirrorMu     sync.Mutex
	mirrorWarned map[string]struct{}

	// X-JD v2 设备凭据。deviceMu 保护读写；registerMu 让并发请求只登记一次。
	deviceMu           sync.RWMutex
	deviceID           string
	deviceSecret       string
	registerMu         sync.Mutex
	onDeviceRegistered func(deviceID, deviceSecret string)
}

// New 构造客户端。
func New(opts Options) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.APIBase), "/")
	if base == "" {
		base = "https://jdforrepam.com/api"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	transport := &http.Transport{
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
	}
	// 代理：显式配了就用配的，没配则**跟随系统环境变量**（HTTP_PROXY / HTTPS_PROXY）。
	//
	// 这一条是实测踩出来的：JAVBUS 在这台机器上直连必超时（12 秒无响应），
	// 走系统的 HTTP_PROXY 1.2 秒就通。Python 原版之所以没配代理也能抓，
	// 是因为 urllib 的默认 opener 本来就读环境变量 —— Go 的 http.Transport
	// 不会，所以移植过来之后就变成「一颗磁链都抓不到」，而界面上看不出任何异常。
	if proxy := strings.TrimSpace(opts.ProxyURL); proxy != "" {
		pu, err := url.Parse(proxy)
		if err != nil {
			return nil, fmt.Errorf("代理地址无效: %w", err)
		}
		transport.Proxy = http.ProxyURL(pu)
	} else {
		transport.Proxy = http.ProxyFromEnvironment
	}

	siteBase := strings.TrimRight(strings.TrimSpace(opts.SiteBase), "/")
	if siteBase == "" {
		siteBase = defaultSiteBase
	}

	// 官网 HTML 还有一个**直连**通道，见 fetchListPage 的说明：官网按 IP 的地区
	// 封人 —— 走代理反而必被拒（实测代理出口在国外，页面只有一句「由于版权限制…」）。
	//
	// API 那条**主通道仍是代理**（见 do 的说明），但代理在网络层抽风时会退到这条直连
	// 重打一次 —— 这是 2026-10-26 补的：那个代理会间歇性 5 秒超时 / EOF，
	// 而同一时刻直连三个节点都是 0.7 秒 200。
	directTransport := &http.Transport{
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     30 * time.Second,
	}

	// 设备登记打在「源站」上：生产 APIBase 形如 https://apidd.spthgb.com/api，
	// 登记地址是 https://apidd.spthgb.com/api/v2/devices。
	registerURL := ""
	if u, perr := url.Parse(base); perr == nil && u.Scheme != "" && u.Host != "" {
		registerURL = u.Scheme + "://" + u.Host + v2DevicePath
	}

	return &Client{
		apiBase:     base,
		siteBase:    siteBase,
		registerURL: registerURL,
		http: &http.Client{
			Timeout:   timeout,
			Transport: transport,
			// **不跟随重定向。**
			//
			// 官网对「要登录才给看」的页面是 302 → /login。跟随下去会拿到登录页的
			// HTML、HTTP 还是 200、解析出 0 条 —— 于是界面上是一片空白，而真正的原因
			// 是没登录；调用方还会把那个空页当成「翻到底了」。那是「静默变空」那一族，
			// 必须在这一层拦住：不跟随，让 302 原样回去变成一个看得见的错误。
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		direct: &http.Client{
			Timeout:   timeout,
			Transport: directTransport,
			// 同一条理由：302 → /login 要被看见，不能被跟成一张登录页。
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		minInterval:        opts.MinInterval,
		retries:            max(opts.Retries, 1),
		hasProxy:           strings.TrimSpace(opts.ProxyURL) != "",
		token:              NormalizeToken(opts.Token),
		onAuthError:        opts.OnAuthError,
		onAuthOK:           opts.OnAuthOK,
		onMirrorFallback:   opts.OnMirrorFallback,
		deviceID:           strings.TrimSpace(opts.DeviceID),
		deviceSecret:       strings.TrimSpace(opts.DeviceSecret),
		onDeviceRegistered: opts.OnDeviceRegistered,
		now:                time.Now,
	}, nil
}

// SetNow 注入时间源，仅供测试使用。
func (c *Client) SetNow(now func() time.Time) { c.now = now }

// SetToken 换掉当前 token（token 登入用：先建一个带候选 token 的客户端验活，
// 验过之后再落库，避免「先存了错的 token，再也没人去纠正」）。
func (c *Client) SetToken(token string) {
	c.mu.Lock()
	c.token = NormalizeToken(token)
	c.authNotified = ""
	c.mu.Unlock()
}

// reportAuthError 把身份类错误上报给上层（同一内容只报一次）。
//
// 去重键取 action + message：一个失效 token 会让每一个请求都回同一条错，
// 不去重的话设置表会被同一个状态反复覆盖（实测 15 分钟 420 次写库的那次
// 是因为日志，这里是同一个坑）。
func (c *Client) reportAuthError(err error) {
	if c.onAuthError == nil {
		return
	}
	action := AuthAction(err)
	if action == "" {
		return
	}
	key := action + "|" + err.Error()
	c.mu.Lock()
	if c.authNotified == key {
		c.mu.Unlock()
		return
	}
	c.authNotified = key
	c.mu.Unlock()
	c.onAuthError(err)
}

// reportAuthOK 清掉「已上报」的记号，让下一次失效还能再报。
//
// 由带 token 的接口在**成功**时调用：token 换对了、或者账号被解封了，
// 状态就该重新变成正常 —— 否则界面会一直停在「已失效」。
func (c *Client) reportAuthOK() {
	c.mu.Lock()
	changed := c.authNotified != ""
	c.authNotified = ""
	c.mu.Unlock()
	if changed && c.onAuthOK != nil {
		c.onAuthOK()
	}
}

// Token 返回当前 token（登录后会更新）。
func (c *Client) Token() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

// LastUsedAt 返回**上一次向上游发请求**的时刻。
//
// 给后台的「铺评论」循环用：它和用户共用同一条限流通道（这是对的，
// 对上游的总速率得有上限），所以它得知道「现在有没有人在用」——
// 有人在用就先不铺。零值表示从没发过请求（time.Since 会给出一个很大的值，
// 正好等于「一直闲着」）。
func (c *Client) LastUsedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastReq
}

// APIError 是 API 层错误，带服务端返回的 message。
type APIError struct {
	Status  int
	Message string
	// Action 是上游 body 里的 `action` 字段（如 JWTVerificationError / BannedUser）。
	// 认证失败在 JAVDB 是 **HTTP 200**，只能靠它区分「成功」与「身份失效」。
	Action string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// ErrNoToken 表示这个接口需要登录。
var ErrNoToken = &APIError{Status: 401, Message: "该接口需要登录 token，请先在「番号相关设置 → 数据源」里登录或填 Token"}

// DeviceCredentials 返回当前使用的 X-JD v2 设备凭据（未登记时为空串）。测试与诊断用。
func (c *Client) DeviceCredentials() (deviceID, deviceSecret string) {
	c.deviceMu.RLock()
	defer c.deviceMu.RUnlock()
	return c.deviceID, c.deviceSecret
}

// ensureDevice 返回可用的设备凭据；没有就先登记一台。
func (c *Client) ensureDevice(ctx context.Context) (string, string, error) {
	c.deviceMu.RLock()
	id, secret := c.deviceID, c.deviceSecret
	c.deviceMu.RUnlock()
	if id != "" && secret != "" {
		return id, secret, nil
	}
	return c.registerDevice(ctx, false)
}

// refreshDevice 强制重新登记（收到 DeviceExpired / InvalidAppKey / InvalidSignature 时用）。
func (c *Client) refreshDevice(ctx context.Context) error {
	_, _, err := c.registerDevice(ctx, true)
	return err
}

// registerDevice 向 POST /api/v2/devices 登记一台设备，拿回 device_id + device_secret。
//
// 登记请求与业务请求的 canonical 同形，区别只在最后一行的「凭据标识」：
// 登记用 App 内置的 X-JD-Key 与其内置密钥；业务请求用登记得到的 device_id 与 secret。
// force=false 时若发现已有凭据（例如并发请求里别人刚登记完）就直接复用。
func (c *Client) registerDevice(ctx context.Context, force bool) (string, string, error) {
	c.registerMu.Lock()
	defer c.registerMu.Unlock()
	if !force {
		c.deviceMu.RLock()
		id, secret := c.deviceID, c.deviceSecret
		c.deviceMu.RUnlock()
		if id != "" && secret != "" {
			return id, secret, nil
		}
	}
	if c.registerURL == "" {
		return "", "", &APIError{Message: "API 地址无效，无法登记 JAVDB 设备凭据"}
	}

	body := []byte(`{"platform":"android","app_version":"official","app_version_number":"1.9.44"}`)
	ts := strconv.FormatInt(c.now().Unix(), 10)
	nonce, err := randomV2Nonce()
	if err != nil {
		return "", "", err
	}
	canonical := v2Canonical(http.MethodPost, v2DevicePath, "", body, ts, nonce, v2AppKeyID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.registerURL, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("user-agent", v2UserAgent)
	req.Header.Set("accept-language", v2AcceptLanguage)
	req.Header.Set("connection", "keep-alive")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-jd-key", v2AppKeyID)
	req.Header.Set("x-jd-ts", ts)
	req.Header.Set("x-jd-nonce", nonce)
	req.Header.Set("x-jd-sign", v2Sign(v2AppHMACKey, canonical))

	raw, _, err := c.do(req)
	if err != nil {
		return "", "", err
	}
	var resp struct {
		Success int    `json:"success"`
		Action  string `json:"action"`
		Message string `json:"message"`
		Data    struct {
			DeviceID     string `json:"device_id"`
			DeviceSecret string `json:"device_secret"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", "", &APIError{Message: "设备注册响应结构不符合预期"}
	}
	id, secret := strings.TrimSpace(resp.Data.DeviceID), strings.TrimSpace(resp.Data.DeviceSecret)
	if resp.Success == 0 || id == "" || secret == "" {
		msg := resp.Message
		if msg == "" {
			msg = "JAVDB 设备登记失败：没有拿到设备凭据"
		}
		return "", "", &APIError{Message: msg, Action: resp.Action}
	}

	c.deviceMu.Lock()
	c.deviceID, c.deviceSecret = id, secret
	c.deviceMu.Unlock()
	if c.onDeviceRegistered != nil {
		c.onDeviceRegistered(id, secret)
	}
	return id, secret, nil
}

// isDeviceErrorAction 报告这个 action 是否表示设备凭据不可用（需要重新登记一次）。
func isDeviceErrorAction(action string) bool {
	switch action {
	case "DeviceExpired", "InvalidAppKey", "InvalidSignature":
		return true
	}
	return false
}

// deviceActionOf 从一个已收到的响应体里读出 action（仅当 success=0 且属于设备类错误时返回）。
func deviceActionOf(raw json.RawMessage) string {
	var env struct {
		Success int    `json:"success"`
		Action  string `json:"action"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ""
	}
	if env.Success == 0 && isDeviceErrorAction(env.Action) {
		return env.Action
	}
	return ""
}

// doSigned 用当前的设备凭据签一次请求并发出（每调用一次都用新的 ts 与 nonce）。
//
// apiPath / rawQuery 必须与实际发出去的 URL 完全一致：它们是 canonical 的原文。
// withAuth=false 用于验证码 / 登录这两个匿名接口（不带旧 token）。
func (c *Client) doSigned(ctx context.Context, method, apiPath, rawQuery, fullURL string, body []byte, contentType string, withAuth bool) (json.RawMessage, error) {
	deviceID, deviceSecret, err := c.ensureDevice(ctx)
	if err != nil {
		return nil, err
	}
	ts := strconv.FormatInt(c.now().Unix(), 10)
	nonce, err := randomV2Nonce()
	if err != nil {
		return nil, err
	}
	canonical := v2Canonical(method, apiPath, rawQuery, body, ts, nonce, deviceID)

	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("user-agent", v2UserAgent)
	req.Header.Set("accept-language", v2AcceptLanguage)
	req.Header.Set("connection", "keep-alive")
	req.Header.Set("x-jd-device", deviceID)
	req.Header.Set("x-jd-ts", ts)
	req.Header.Set("x-jd-nonce", nonce)
	req.Header.Set("x-jd-sign", v2Sign(deviceSecret, canonical))
	if withAuth {
		if token := c.Token(); token != "" {
			req.Header.Set("authorization", "Bearer "+token)
		}
	}
	if contentType != "" {
		req.Header.Set("content-type", contentType)
	}
	data, _, err := c.do(req)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// request 发一次签名请求（X-JD v2），带限流、重试与设备过期自动重登记。
//
// params 走 query（GET 与旧的调用形态）；body 非空时为原始请求体（登录表单）。
// 签名里的 query 必须与实际发出去的一字不差，所以用 v2EncodeQuery 自己拼。
func (c *Client) request(ctx context.Context, method, path string, params url.Values, body []byte, contentType string, withAuth bool) (json.RawMessage, error) {
	rawQuery := v2EncodeQuery(params)
	full := c.apiBase + path
	if rawQuery != "" {
		full += "?" + rawQuery
	}
	u, err := url.Parse(full)
	if err != nil {
		return nil, err
	}
	apiPath := u.Path

	var lastErr error
	for attempt := 0; attempt < c.retries; attempt++ {
		if err := c.throttle(ctx); err != nil {
			return nil, err
		}

		// 内层最多两轮：第一轮若报设备过期类错误，重新登记后再签一次（新 ts/nonce）。
		for refreshed := false; ; refreshed = true {
			raw, err := c.doSigned(ctx, method, apiPath, rawQuery, full, body, contentType, withAuth)
			if err != nil {
				lastErr = err
				break
			}
			if !refreshed && deviceActionOf(raw) != "" {
				if rerr := c.refreshDevice(ctx); rerr != nil {
					lastErr = rerr
					break
				}
				continue
			}
			return raw, nil
		}

		// 403/401 是确定性的（token 失效等），重试不会变好，
		// 只会白白多打两次外站。网络类错误才值得退避重试。
		if ae, ok := lastErr.(*APIError); ok && (ae.Status == http.StatusForbidden || ae.Status == http.StatusUnauthorized) {
			return nil, ae
		}
		if attempt < c.retries-1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 500 * time.Millisecond):
			}
		}
	}
	return nil, lastErr
}

// do 发一次 API 请求：先走主通道（配了代理就走代理），**代理在网络层失败时换直连再打一次**。
//
// 为什么要这一条（2026-10-26 实测）：用户配的代理 `192.168.31.9:7890` 会间歇性
// 抽风 —— 同一时刻 curl 直连三个 API 节点都是 0.7 秒 200，走那个代理却 5 秒超时
// 或者回 EOF。而 request() 的重试只会**在同一个通道上**退避重打，于是网络一抖就是
// 3 × 5 秒，搜索请求看着像是卡死；搜索这一档还算轻微的（它有几档回落到本地库），
// 表现是「在线站点不可用」+ 结果变少。
//
// 只在**网络错误**上换路（连接被重置、超时、EOF、代理自己报错）。HTTP 状态码错误
// （403 / 404 / 429）不换：那是上游明确表态，换个出口只会多打一次外站。
// 没配代理时不换 —— 那时主通道本来就是直连，换过去是同一个结果。
func (c *Client) do(req *http.Request) (json.RawMessage, int, error) {
	data, status, err := c.doOnce(c.http, req)
	if err == nil || c.direct == nil || !c.hasProxy || isStatusError(err) {
		return data, status, err
	}
	// 重放请求：body 是空的，但 Body 已经被第一次 Do 消费掉了，
	// 直接拿原对象再 Do 会报 "http: ContentLength=0 with Body length ..."。
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		if body, berr := req.GetBody(); berr == nil {
			retry.Body = body
		}
	}
	return c.doOnce(c.direct, retry)
}

// isStatusError 报告这个错误是不是「上游明确回了一个非 200 的状态码」。
// 与网络层错误相对 —— 前者换出口没意义，后者换出口可能就是通的。
func isStatusError(err error) bool {
	var ae *APIError
	return errors.As(err, &ae)
}

// doOnce 用指定的那个 http.Client 打一次并把响应读成 JSON。
func (c *Client) doOnce(hc *http.Client, req *http.Request) (json.RawMessage, int, error) {
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("网络错误: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if resp.StatusCode != http.StatusOK {
		// 出错时上游也会返回 JSON（带 message / action），尽量把它读出来 ——
		// 「密码错误」比「HTTP 400」有用得多。
		var envelope struct {
			Message string `json:"message"`
			Action  string `json:"action"`
		}
		_ = json.Unmarshal(data, &envelope)
		err := &APIError{Status: resp.StatusCode, Message: envelope.Message, Action: envelope.Action}
		c.reportAuthError(err)
		return nil, resp.StatusCode, err
	}
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}
	if !json.Valid(data) {
		return nil, resp.StatusCode, &APIError{Status: resp.StatusCode, Message: "响应不是 JSON（可能被反代/墙拦截了）"}
	}
	return data, resp.StatusCode, nil
}

// throttle 保证两次请求之间有 minInterval 的间隔。
func (c *Client) throttle(ctx context.Context) error {
	if c.minInterval <= 0 {
		return nil
	}
	c.mu.Lock()
	wait := c.minInterval - time.Since(c.lastReq)
	c.mu.Unlock()
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	c.mu.Lock()
	c.lastReq = time.Now()
	c.mu.Unlock()
	return nil
}

// envelope 是所有响应的外层结构。
type envelope struct {
	Success int             `json:"success"`
	Message string          `json:"message"`
	Action  string          `json:"action"`
	Data    json.RawMessage `json:"data"`
}

// get 发一次 GET 并取 data 段。
func (c *Client) get(ctx context.Context, path string, params url.Values, out any) error {
	raw, err := c.request(ctx, http.MethodGet, path, params, nil, "", true)
	if err != nil {
		return err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return &APIError{Message: "响应结构不符合预期"}
	}
	// success 为 0 且带 message/action 时按错误处理；有些接口不带 success 字段，
	// 所以只在明确为 0 且确实带了错误信息时才报错。
	if env.Success == 0 && (env.Message != "" || env.Action != "") {
		msg := env.Message
		if msg == "" {
			msg = env.Action
		}
		err := &APIError{Message: msg, Action: env.Action}
		// **认证失败就藏在这一支里**：HTTP 200 + success:0 + action。
		// 不在这里上报，上层就永远不知道 token 已经废了。
		c.reportAuthError(err)
		return err
	}
	if out == nil || len(env.Data) == 0 {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
