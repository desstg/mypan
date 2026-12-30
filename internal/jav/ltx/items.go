package ltx

// 这一份是「从 LTX 站取链接」的数据层。
//
// 接口（2026-12-01 实测）：
//
//	POST /api/items/query {"wantCodes":[…],"metadata":false} → 按番号批量查
//	GET  /api/items                                          → 60 条/页目录
//
// 返回的每个 item 里有两个字段值得注意：
//
//	"link":    首个链接（快捷字段，可能为空）
//	"linkType": "ed2k" | "magnet"
//	"resources": [{"link":…,"type":…,"size":…,"added_at":…}]   ← **全量在这里**
//
// 一部片常常同时有多个 ed2k（不同体积的重制版）和磁链，只读 link 会漏掉大半。
//
// # 为什么整个查询都在页面里做
//
// 因为 `/api/crypto/session` 与后续请求都受 Origin 校验（见 bridge.go 文件头）。
// 一次 eval 里把「握手 → 查询 → 解密」全做完，只有一段 JSON 跨进程回来，
// Go 侧连密钥都不用碰 —— 更简单，也不会因为多一次往返而多花一次过盾开销。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Resource 是站点给的一条链接。
type Resource struct {
	// ID 是站点给资源的稳定标识（如 res:96f2fb00952cca1f）。2026-12-30 起列表接口
	// 不再直接返回 link，真实下载链接要用 {code, resourceId} 调 /api/resources/claim 领取。
	ID   string `json:"id"`
	Name string `json:"name"`
	// Link 是旧版接口直接内联的下载链接（magnet:/ed2k://）；新版列表里为空。
	Link    string `json:"link"`
	Type    string `json:"type"`
	Size    int64  `json:"size"`
	AddedAt int64  `json:"added_at"`
	// Pending 为 true 表示该资源还没就绪（站点也不给链接）。
	Pending bool `json:"pending"`
}

// Item 是站点目录里的一部片。
type Item struct {
	Code      string     `json:"code"`
	Title     string     `json:"title"`
	TitleZH   string     `json:"title_zh"`
	Actors    []string   `json:"actors"`
	Date      string     `json:"date"`
	Maker     string     `json:"maker"`
	Cover     string     `json:"cover"`
	URL       string     `json:"url"`
	Score     float64    `json:"score"`
	Link      string     `json:"link"`
	LinkType  string     `json:"linkType"`
	Resources []Resource `json:"resources"`
	Size      int64      `json:"size"`
	// Pending 是站点的**确认状态**：false = 已确认，true = 待确认。
	//
	// 站上「已确认 4738 / 待确认 844」（2026-12-01）。实测：
	//   - 已确认的条目绝大多数带链接（20 部里 17 部有）；
	//   - 待确认的条目**一条链接都没有**（20 部里 0 部有）。
	//
	// 那 844 部只是「有人提过、还没人确认是 LTX」，链接也不会给。
	// 所以后台只取 pending=false 的，等它转成已确认之后再取 ——
	// 既不会拿到半成品，也不会浪费 trawl 的浏览器池。
	Pending bool `json:"pending"`
	// Missing / Waiting 是站点另外两个状态位（缺资源 / 等待中），
	// 同样意味着「这部片现在拿不到链接」。
	Missing bool `json:"missing"`
	Waiting bool `json:"waiting"`
}

// Link 是提取出来的一条可直接推送的链接（与评论分享同一种形状）。
type Link struct {
	URI string
	// Kind 是 magnet | ed2k。
	Kind string
	// Name 是从链接本身解析出来的文件名。
	Name string
	// SizeBytes 是体积（站点直接给的）。
	SizeBytes int64
	HasSize   bool
	// AddedAt 是站点记录的入库时间。
	AddedAt time.Time
	// Title 是影片标题。
	Title string
}

// QueryResult 是一次批量查询的结果。
type QueryResult struct {
	Items []Item
	// Total 是站点目录总量（不是这次查到的条数）。
	Total int
}

// queryCacheTTL 是「一组番号的查询结果」在内存里缓存多久。
//
// 比榜单那 12 小时短得多：这一站每天都有新片补进来，而用户点开详情是
// **明确想看这一部有没有 LTX 版**，给他半天前的答案不合适。
// 10 分钟足够挡掉「同一个抽屉反复开合」的重复请求，而每次都要过一遍
// trawl 的会话（虽然是热的，仍要一次 eval 往返）。
const queryCacheTTL = 10 * time.Minute

type queryCacheEntry struct {
	res     QueryResult
	fetched time.Time
}

// QueryCodes 按番号批量查。
//
// ⚠️ 一条返回都没有是**正常结果**（这站没有收录那部片的 LTX 版），不是错误。
func (c *Client) QueryCodes(ctx context.Context, codes []string) (QueryResult, error) {
	clean := make([]string, 0, len(codes))
	seen := map[string]struct{}{}
	for _, code := range codes {
		code = strings.ToUpper(strings.TrimSpace(code))
		if code == "" {
			continue
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		clean = append(clean, code)
	}
	if len(clean) == 0 {
		return QueryResult{}, nil
	}

	key := strings.Join(clean, ",")
	if res, ok := c.queryCacheGet(key); ok {
		return res, nil
	}

	codesJSON, err := json.Marshal(clean)
	if err != nil {
		return QueryResult{}, err
	}
	script := fmt.Sprintf(queryScriptTemplate, string(codesJSON))

	var out struct {
		OK    bool            `json:"ok"`
		Stage string          `json:"stage"`
		Msg   string          `json:"msg"`
		Body  string          `json:"body"`
		Data  json.RawMessage `json:"data"`
	}
	if err := c.trawl.evalJSON(script, &out); err != nil {
		return QueryResult{}, err
	}
	if !out.OK {
		if strings.Contains(out.Body, "人机验证") || strings.Contains(out.Body, `"verify"`) {
			return QueryResult{}, ErrNeedVerify
		}
		// 限流：站点明确说了「一分钟后再试」并给了 retry_after。
		// 必须当成一种**独立的、可等待**的状态返回，不能混进通用错误 ——
		// 上层据此停一轮，而不是换个番号接着问（见 ErrRateLimited 的注释）。
		if strings.Contains(out.Body, `"rate"`) || strings.Contains(out.Body, "请求过于频繁") {
			return QueryResult{}, &ErrRateLimited{RetryAfter: parseRetryAfter(out.Body)}
		}
		return QueryResult{}, fmt.Errorf("LTX 查询失败（%s）: %s", out.Stage, truncate(out.Body+out.Msg, 240))
	}

	var resp struct {
		Items        []Item `json:"items"`
		CatalogTotal int    `json:"catalogTotal"`
	}
	if err := json.Unmarshal(out.Data, &resp); err != nil {
		return QueryResult{}, fmt.Errorf("LTX 查询响应解析失败: %w", err)
	}
	// **只保留已确认的条目**。
	//
	// 站点区分「已确认 4738 / 待确认 844」：待确认的那批只是「有人提过，
	// 还没人确认是 LTX」，链接根本不给（实测 20 部待确认里 0 部有链接）。
	// 把它们当结果返回，前端就会显示一堆没有链接的空卡片，或者干脆是空列表
	// 却标着「LTX tab 有 N 条」。
	//
	// 过滤掉之后，这些片子在后台会一直保持「没查到」，等站方确认了、
	// 下一轮再查时才会进来 —— 正是「等待确认变为已确认后再拉」。
	confirmed := make([]Item, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it.Pending || it.Missing || it.Waiting {
			continue
		}
		confirmed = append(confirmed, it)
	}
	res := QueryResult{Items: confirmed, Total: resp.CatalogTotal}
	c.queryCachePut(key, res)
	return res, nil
}

// parseRetryAfter 从站点的限流响应里读出 retry_after 秒数。
//
// # 为什么要处理两种形态
//
// 站点原始响应是：
//
//	{"error":"请求过于频繁，请一分钟后再试","reason":"rate","retry_after":60}
//
// 但它到我们这儿时是**被包了一层的**：页面脚本返回的是
// `{"ok":false,"stage":"query","body":"{…转义后的原始 JSON…}"}`，
// 于是正文里的引号变成 `\"retry_after\":60`。
//
// 所以两种形态都要认：`"retry_after":` 与 `\"retry_after\":`。
// 只认前者的话，真实链路上永远解析不出数值 —— 那等于限流保护形同虚设
// （2026-12-03 那次 trawl 被拖垮就是这个原因之一）。
//
// 抠不到就给 0，由上层用默认等待时长兜底。
func parseRetryAfter(body string) time.Duration {
	var rest string
	for _, key := range []string{`\"retry_after\"`, `"retry_after"`} {
		if i := strings.Index(body, key); i >= 0 {
			rest = body[i+len(key):]
			break
		}
	}
	if rest == "" {
		return 0
	}
	// 跳过 `: ` 与可能的引号
	rest = strings.TrimLeft(rest, " :\"")
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	secs, err := strconv.Atoi(rest[:end])
	if err != nil || secs <= 0 || secs > 3600 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// queryScriptTemplate 是在页面里跑的查询脚本。
//
// 三段：握手 → 派生 AES → 带会话查询并解密。细节见 crypto.go 文件头。
const queryScriptTemplate = `(async () => {
  const codes = %s;
  const b64u = (b) => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");
  const ub64u = (s) => { const t = atob(s.replace(/-/g,"+").replace(/_/g,"/") + "=".repeat((4 - s.length %% 4) %% 4)); const n = new Uint8Array(t.length); for (let i=0;i<t.length;i++) n[i]=t.charCodeAt(i); return n; };
  const MS = "ltx-api-response-v1"; const enc = new TextEncoder();
  try {
    const key = await crypto.subtle.generateKey({ name:"ECDH", namedCurve:"P-256" }, false, ["deriveBits"]);
    const pub = new Uint8Array(await crypto.subtle.exportKey("raw", key.publicKey));
    const sres = await fetch("/api/crypto/session", { method:"POST", credentials:"include",
      headers:{ "Content-Type":"application/json" }, body: JSON.stringify({ v:1, publicKey: b64u(pub.buffer) }) });
    if (!sres.ok) {
      const t = await sres.text();
      return JSON.stringify({ ok:false, stage:"session", status:sres.status, body:t.slice(0,300) });
    }
    const s = await sres.json();
    const srvKey = await crypto.subtle.importKey("raw", ub64u(s.publicKey), { name:"ECDH", namedCurve:"P-256" }, false, []);
    const shared = await crypto.subtle.deriveBits({ name:"ECDH", public: srvKey }, key.privateKey, 256);
    const hkdf = await crypto.subtle.importKey("raw", shared, "HKDF", false, ["deriveKey"]);
    const aes = await crypto.subtle.deriveKey({ name:"HKDF", hash:"SHA-256", salt: ub64u(s.salt), info: enc.encode(MS + ":" + s.sid) },
      hkdf, { name:"AES-GCM", length:256 }, false, ["decrypt"]);

    const path = "/api/items/query";
    const rid = b64u(crypto.getRandomValues(new Uint8Array(16)).buffer);
    const cres = await fetch(path, { method:"POST", credentials:"include",
      headers:{ "Content-Type":"application/json", "X-LTX-Session": s.sid, "X-LTX-Request": rid, "Accept":"application/json" },
      body: JSON.stringify({ wantCodes: codes, metadata: false, limit: codes.length }) });
    const ct = (cres.headers.get("content-type")||"").toLowerCase();
    if (!ct.includes("vnd.ltx.encrypted")) {
      const t = await cres.text();
      return JSON.stringify({ ok:false, stage:"query", status:cres.status, ct:ct, body:t.slice(0,300) });
    }
    const env = await cres.json();
    const aad = enc.encode(JSON.stringify([MS, env.sid, env.rid, "POST", path, cres.status, env.encoding]));
    let bytes = await crypto.subtle.decrypt({ name:"AES-GCM", iv: ub64u(env.iv), additionalData: aad }, aes, ub64u(env.body));
    if (env.encoding === "gzip") {
      bytes = await new Response(new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"))).arrayBuffer();
    }
    return JSON.stringify({ ok:true, data: JSON.parse(new TextDecoder().decode(bytes)) });
  } catch (e) {
    return JSON.stringify({ ok:false, stage:"exception", msg: String(e && e.stack || e).slice(0,400) });
  }
})()`

// Items 取目录的一页（不带筛选）。
//
// 只在「想摸底这一站有多少东西」时用；详情页那一档走 QueryCodes。
func (c *Client) Items(ctx context.Context, offset, limit int) (QueryResult, error) {
	// 与 query 一样：**先握手拿 sid，再带着会话头去要目录**。
	//
	// 之前这里直接裸 GET /api/items，不带 X-LTX-Session —— 站点回 428
	// （reason=cryptoSession），而 428 的 content-type 也是 application/json，
	// 于是被当成正常响应解析出空 items，`total` 恒为 0。
	// 界面上就是「连通成功，目录 0 部」—— 看着像这一站没东西。
	// 用拼接而不是 Sprintf：这段 JS 里全是 `%`（`%4`、`s.length % 4`），
	// 过一遍格式化会把它们当成动词啃掉，报错还落在浏览器里（"expected expression"）。
	script := `(async () => {
  const OFFSET = ` + strconv.Itoa(offset) + `; const LIMIT = ` + strconv.Itoa(limit) + `;
  const b64u = (b) => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");
  const ub64u = (s) => { const t = atob(s.replace(/-/g,"+").replace(/_/g,"/") + "=".repeat((4 - s.length % 4) % 4)); const n = new Uint8Array(t.length); for (let i=0;i<t.length;i++) n[i]=t.charCodeAt(i); return n; };
  const MS = "ltx-api-response-v1"; const enc = new TextEncoder();
  try {
    const key = await crypto.subtle.generateKey({ name:"ECDH", namedCurve:"P-256" }, false, ["deriveBits"]);
    const pub = new Uint8Array(await crypto.subtle.exportKey("raw", key.publicKey));
    const sres = await fetch("/api/crypto/session", { method:"POST", credentials:"include",
      headers:{ "Content-Type":"application/json" }, body: JSON.stringify({ v:1, publicKey: b64u(pub.buffer) }) });
    if (!sres.ok) return JSON.stringify({ ok:false, stage:"session", status:sres.status, body:(await sres.text()).slice(0,200) });
    const s = await sres.json();
    const rid = b64u(crypto.getRandomValues(new Uint8Array(16)).buffer);
    const ITEMS_PATH = "/api/items?offset=" + OFFSET + "&limit=" + LIMIT;
    const r = await fetch(ITEMS_PATH, { credentials:"include",
      headers:{ "Accept":"application/json", "X-LTX-Session": s.sid, "X-LTX-Request": rid } });
    const ct = (r.headers.get("content-type")||"").toLowerCase();
    if (!ct.includes("vnd.ltx.encrypted")) {
      const t = await r.text();
      return JSON.stringify({ ok:false, stage:"items", status:r.status, ct:ct, body:t.slice(0,200) });
    }
    const srvKey = await crypto.subtle.importKey("raw", ub64u(s.publicKey), { name:"ECDH", namedCurve:"P-256" }, false, []);
    const shared = await crypto.subtle.deriveBits({ name:"ECDH", public: srvKey }, key.privateKey, 256);
    const hkdf = await crypto.subtle.importKey("raw", shared, "HKDF", false, ["deriveKey"]);
    const aes = await crypto.subtle.deriveKey({ name:"HKDF", hash:"SHA-256", salt: ub64u(s.salt), info: enc.encode(MS + ":" + s.sid) }, hkdf, { name:"AES-GCM", length:256 }, false, ["decrypt"]);
    const env = await r.json();
    const aad = enc.encode(JSON.stringify([MS, env.sid, env.rid, "GET", ITEMS_PATH, r.status, env.encoding]));
    let bytes = await crypto.subtle.decrypt({ name:"AES-GCM", iv: ub64u(env.iv), additionalData: aad }, aes, ub64u(env.body));
    if (env.encoding === "gzip") bytes = await new Response(new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"))).arrayBuffer();
    return JSON.stringify({ ok:true, data: JSON.parse(new TextDecoder().decode(bytes)) });
  } catch (e) { return JSON.stringify({ ok:false, stage:"exception", msg:String(e).slice(0,300) }); }
})()`

	var out struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Body  string          `json:"body"`
		Stage string          `json:"stage"`
	}
	if err := c.trawl.evalJSON(script, &out); err != nil {
		return QueryResult{}, err
	}
	if !out.OK {
		return QueryResult{}, fmt.Errorf("LTX 目录获取失败（%s）: %s", out.Stage, truncate(out.Body, 200))
	}
	var resp struct {
		Items        []Item `json:"items"`
		CatalogTotal int    `json:"catalogTotal"`
	}
	if err := json.Unmarshal(out.Data, &resp); err != nil {
		return QueryResult{}, fmt.Errorf("LTX 目录响应解析失败: %w", err)
	}
	return QueryResult{Items: resp.Items, Total: resp.CatalogTotal}, nil
}

// ————————————————————— 缓存 —————————————————————

func (c *Client) queryCacheGet(key string) (QueryResult, bool) {
	c.queryMu.Lock()
	defer c.queryMu.Unlock()
	e, ok := c.queryCache[key]
	if !ok || time.Since(e.fetched) > queryCacheTTL {
		return QueryResult{}, false
	}
	return e.res, true
}

func (c *Client) queryCachePut(key string, res QueryResult) {
	c.queryMu.Lock()
	defer c.queryMu.Unlock()
	// 简单上限：键是番号组合，正常只有几百个；超过就整块清掉重来 ——
	// 比引入 LRU 简单得多，也不会长期运行慢慢涨到几万条。
	if len(c.queryCache) > 512 {
		c.queryCache = map[string]queryCacheEntry{}
	}
	c.queryCache[key] = queryCacheEntry{res: res, fetched: time.Now()}
}

// ————————————————————— 链接展开 —————————————————————

// Links 把一部片的 item 展开成链接列表。
//
// 排序：体积大的在前（与磁链 tab 的「大既是好」直觉一致），同体积按入库
// 时间倒序。完全相同的链接只留一条 —— 站点偶尔会把同一个 ed2k 记两次。
func (it Item) Links() []Link {
	seen := map[string]struct{}{}
	out := make([]Link, 0, len(it.Resources)+1)

	add := func(uri, kind, nameHint string, size int64, addedAt int64) {
		uri = strings.TrimSpace(uri)
		if uri == "" {
			return
		}
		if _, dup := seen[uri]; dup {
			return
		}
		seen[uri] = struct{}{}
		if kind == "" {
			kind = KindOf(uri)
		}
		name := NameOf(uri)
		if name == "" {
			name = strings.TrimSpace(nameHint)
		}
		ln := Link{
			URI: uri, Kind: kind, Name: name,
			SizeBytes: size, HasSize: size > 0, Title: it.Title,
		}
		if addedAt > 0 {
			ln.AddedAt = time.UnixMilli(addedAt)
		}
		out = append(out, ln)
	}

	for _, r := range it.Resources {
		add(r.Link, r.Type, r.Name, r.Size, r.AddedAt)
	}
	// resources 为空时用快捷字段兜底（老数据只有 link）。
	if len(out) == 0 {
		add(it.Link, it.LinkType, "", it.Size, 0)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SizeBytes != out[j].SizeBytes {
			return out[i].SizeBytes > out[j].SizeBytes
		}
		return out[i].AddedAt.After(out[j].AddedAt)
	})
	return out
}

// ClaimableResources 返回「只有资源 id、还没有下载链接」且未标记 pending 的资源。
//
// 2026-12-30 起列表接口的 resources 只剩 id/name/type/size/pending/added_at，
// link 为空；真实链接需调 Client.ClaimLinks 领取。pending=true 的资源站点还没放行，
// 不能领也不用领。旧版接口直接带 link 的资源不会出现在这里（会走 Item.Links）。
func (it Item) ClaimableResources() []Resource {
	out := make([]Resource, 0, len(it.Resources))
	seen := map[string]struct{}{}
	for _, r := range it.Resources {
		id := strings.TrimSpace(r.ID)
		if id == "" || strings.TrimSpace(r.Link) != "" || r.Pending {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, r)
	}
	return out
}

// KindOf 判协议：magnet | ed2k，认不出返回空串。
func KindOf(uri string) string {
	u := strings.ToLower(strings.TrimSpace(uri))
	switch {
	case strings.HasPrefix(u, "magnet:"):
		return "magnet"
	case strings.HasPrefix(u, "ed2k://"):
		return "ed2k"
	}
	return ""
}

// NameOf 从链接里解析文件名。
//
//   - ed2k://|file|<name>|<size>|<hash>|/  → 第 3 段（可能 URL 编码）
//   - magnet:?xt=…&dn=<name>              → dn 参数
func NameOf(uri string) string {
	uri = strings.TrimSpace(uri)
	if strings.HasPrefix(strings.ToLower(uri), "ed2k://") {
		parts := strings.Split(uri, "|")
		if len(parts) >= 3 {
			if n, err := url.QueryUnescape(parts[2]); err == nil {
				return n
			}
			return parts[2]
		}
		return ""
	}
	if strings.HasPrefix(strings.ToLower(uri), "magnet:") {
		vals, err := url.ParseQuery(strings.TrimPrefix(uri, "magnet:?"))
		if err != nil {
			return ""
		}
		if dn := vals.Get("dn"); dn != "" {
			return dn
		}
	}
	return ""
}
