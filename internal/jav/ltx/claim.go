package ltx

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ClaimItem 是 /api/resources/claim 的一项：番号 + 资源 id（res:xxxx）。
type ClaimItem struct {
	Code       string `json:"code"`
	ResourceID string `json:"resourceId,omitempty"`
}

// ClaimedResource 是领取结果里的一条真实链接。
type ClaimedResource struct {
	Code       string `json:"code"`
	ResourceID string `json:"resourceId"`
	Link       string `json:"link"`
}

// ClaimQuota 是站点返回的领链配额。tier 0 为未登录匿名档（实测 60 条/天）。
type ClaimQuota struct {
	Tier      int    `json:"tier"`
	Used      int    `json:"used"`
	Limit     int    `json:"limit"`
	Remaining int    `json:"remaining"`
	Requested int    `json:"requested"`
	Day       string `json:"day"`
	// ResetAt 是配额重置时间（Unix 毫秒）。
	ResetAt int64 `json:"resetAt"`
}

// ClaimResponse 是 /api/resources/claim 解密后的响应体。
type ClaimResponse struct {
	Status       int               `json:"-"`
	Results      []ClaimedResource `json:"results"`
	NewlyClaimed []string          `json:"newlyClaimed"`
	ReleaseToken string            `json:"releaseToken"`
	Quota        *ClaimQuota       `json:"quota"`
	Reason       string            `json:"reason"`
	Error        string            `json:"error"`
}

// ErrClaimQuota 表示当天领链配额已用尽（站点回 HTTP 429 reason=dailyQuotaExceeded）。
//
// 这不是故障，而是明确的「今天不能再领了」：上层据此暂停领链直到 Quota.ResetAt，
// 期间目录元数据照常入库，只是不保存磁链。
type ErrClaimQuota struct {
	Quota  *ClaimQuota
	Reason string
}

func (e *ErrClaimQuota) Error() string {
	q := e.Quota
	if q == nil {
		return "LTX 领链配额已用尽（站点未返回配额详情）"
	}
	reset := ""
	if q.ResetAt > 0 {
		reset = "，重置时间 " + time.UnixMilli(q.ResetAt).Format("2006-01-02 15:04")
	}
	return fmt.Sprintf("LTX 领链配额已用尽（tier %d：已用 %d/%d，剩余 %d%s）", q.Tier, q.Used, q.Limit, q.Remaining, reset)
}

// ClaimLinks 用资源 id 向站点领取真实下载链接（magnet/ed2k）。
//
// 站点 2026-12-30 改版：/api/items 与 /api/items/query 的 resources 只返回
// id/name/type/size/pending/added_at，不再内联 link；真实链接必须 POST
// /api/resources/claim {"items":[{code,resourceId}]}，走与 /api/items 相同的
// ECDH + HKDF + AES-GCM 会话协议（请求体明文 JSON，响应 vnd.ltx.encrypted）。
//
// 配额：tier 0 实测 60 条/天，用尽回 429 + reason=dailyQuotaExceeded + quota.resetAt。
// 调用方应把 ErrClaimQuota 当作「暂停到 ResetAt」而不是失败重试。
func (c *Client) ClaimLinks(ctx context.Context, items []ClaimItem) (ClaimResponse, error) {
	var res ClaimResponse
	if len(items) == 0 {
		return res, nil
	}
	payload, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		return res, err
	}
	script := claimScriptHead + string(payload) + claimScriptTail
	var out struct {
		OK     bool            `json:"ok"`
		Stage  string          `json:"stage"`
		Status int             `json:"status"`
		Body   string          `json:"body"`
		Msg    string          `json:"msg"`
		Data   json.RawMessage `json:"data"`
	}
	if err := c.trawl.evalJSON(script, &out); err != nil {
		return res, err
	}
	if !out.OK {
		return res, fmt.Errorf("LTX 领取链接失败（%s）: %s", out.Stage, truncate(out.Body+out.Msg, 260))
	}
	if len(out.Data) > 0 {
		if err := json.Unmarshal(out.Data, &res); err != nil {
			return res, fmt.Errorf("LTX 领取链接响应解析失败: %w", err)
		}
	}
	res.Status = out.Status
	if out.Status == 429 || strings.EqualFold(res.Reason, "dailyQuotaExceeded") {
		return res, &ErrClaimQuota{Quota: res.Quota, Reason: res.Reason}
	}
	if out.Status >= 400 || res.Error != "" {
		return res, fmt.Errorf("LTX 领取链接失败（HTTP %d %s）: %s", out.Status, res.Reason, truncate(res.Error, 200))
	}
	return res, nil
}

// claimScriptHead 在页面里建立加密会话；claimScriptTail 负责 POST、解密并返回结果。
// 两段之间拼接 JSON 请求体（{"items":[...]}）。与 items.go 的 Items 脚本同一套协议。
const claimScriptHead = `(async () => {
  const b64u = (b) => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");
  const ub64u = (s) => { const t = atob(s.replace(/-/g,"+").replace(/_/g,"/") + "=".repeat((4 - s.length % 4) % 4)); const n = new Uint8Array(t.length); for (let i=0;i<t.length;i++) n[i]=t.charCodeAt(i); return n; };
  const MS = "ltx-api-response-v1"; const enc = new TextEncoder();
  try {
    const key = await crypto.subtle.generateKey({ name:"ECDH", namedCurve:"P-256" }, false, ["deriveBits"]);
    const pub = new Uint8Array(await crypto.subtle.exportKey("raw", key.publicKey));
    const sres = await fetch("/api/crypto/session", { method:"POST", credentials:"include", headers:{ "Content-Type":"application/json" }, body: JSON.stringify({ v:1, publicKey: b64u(pub.buffer) }) });
    if (!sres.ok) return JSON.stringify({ ok:false, stage:"session", status:sres.status, body:(await sres.text()).slice(0,300) });
    const s = await sres.json();
    const srvKey = await crypto.subtle.importKey("raw", ub64u(s.publicKey), { name:"ECDH", namedCurve:"P-256" }, false, []);
    const shared = await crypto.subtle.deriveBits({ name:"ECDH", public: srvKey }, key.privateKey, 256);
    const hkdf = await crypto.subtle.importKey("raw", shared, "HKDF", false, ["deriveKey"]);
    const aes = await crypto.subtle.deriveKey({ name:"HKDF", hash:"SHA-256", salt: ub64u(s.salt), info: enc.encode(MS + ":" + s.sid) }, hkdf, { name:"AES-GCM", length:256 }, false, ["decrypt"]);
    const path = "/api/resources/claim";
    const rid = b64u(crypto.getRandomValues(new Uint8Array(16)).buffer);
    const payload = `

const claimScriptTail = `;
    const cres = await fetch(path, { method:"POST", credentials:"include", headers:{ "Content-Type":"application/json", "X-LTX-Session": s.sid, "X-LTX-Request": rid, "Accept":"application/json" }, body: JSON.stringify(payload) });
    const ct = (cres.headers.get("content-type")||"").toLowerCase();
    if (!ct.includes("vnd.ltx.encrypted")) { return JSON.stringify({ ok:false, stage:"claim", status:cres.status, ct:ct, body:(await cres.text()).slice(0,600) }); }
    const env = await cres.json();
    const aad = enc.encode(JSON.stringify([MS, env.sid, env.rid, "POST", path, cres.status, env.encoding]));
    let bytes = await crypto.subtle.decrypt({ name:"AES-GCM", iv: ub64u(env.iv), additionalData: aad }, aes, ub64u(env.body));
    if (env.encoding === "gzip") bytes = await new Response(new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"))).arrayBuffer();
    return JSON.stringify({ ok:true, status:cres.status, data: JSON.parse(new TextDecoder().decode(bytes)) });
  } catch (e) { return JSON.stringify({ ok:false, stage:"exception", msg:String(e && e.stack || e).slice(0,500) }); }
})()`
