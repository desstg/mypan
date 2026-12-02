package ltx

// 这一份是 LTX 站点**自建加密协议**的说明与常量。
//
// # 协议（2026-12-01 从它的前端 bundle 逆向，实测逐字节对得上）
//
//	第 1 步  握手
//	  POST /api/crypto/session  {"v":1,"publicKey":"<b64url 65 字节未压缩>"}
//	  → {"v":1,"sid":"…","publicKey":"<b64url 65>","salt":"<b64url 32>","expiresAt":<ms>}
//
//	第 2 步  派生密钥
//	  shared = ECDH(P-256, clientPriv, serverPub)              // 32 字节
//	  AESKey = HKDF-SHA256(shared, salt=salt, info="ltx-api-response-v1:"+sid)
//
//	第 3 步  发请求
//	  headers: X-LTX-Session: sid
//	           X-LTX-Request: <16 随机字节的 b64url>            ← 每次请求都新生成
//
//	第 4 步  解响应
//	  Content-Type: application/vnd.ltx.encrypted+json
//	  信封 {"v":1,"sid":…,"rid":…,"iv":"<b64url 12>","encoding":"identity|gzip","body":"<b64url>"}
//	  AAD = JSON.stringify(["ltx-api-response-v1", sid, rid, METHOD, pathname+search, status, encoding])
//	  plaintext = AES-256-GCM-decrypt(key, iv, body, aad)
//	  encoding=gzip 时再 gzip 解压
//
// # 实现放在哪
//
// **不在 Go 里实现**，而是整段放在页面上下文里跑（见 items.go 的
// queryScriptTemplate）。原因有两个：
//
//  1. 握手受 `Origin` 校验，只有在页面里 fetch 才会自动带上正确的 Origin；
//  2. 既然握手必须在页面里做，把「查询 + 解密」也放一起就省掉一次跨进程往返，
//     而且密钥根本不需要传出来 —— 安全性反而更好。
//
// # 三个最容易踩的坑（都实测撞过）
//
//  1. **AAD 不能省**：少了 additionalData，解密一律 OperationError。
//  2. **AAD 里的 path 必须是实际请求的 path+search，方法要大写**：对不上同样
//     解密失败，而错误只有一句 OperationError，极难定位。
//  3. **响应头带 content-encoding: gzip，但信封里的 `encoding` 字段才是
//     解密后再 gunzip 的依据** —— 两者不是一回事。
//
// 这份注释留在 Go 侧是因为：将来页面脚本要改（比如站点升级协议），
// 改的人需要在这里看到完整规格，而不是去读一段压缩过的 JS。

// apiResponseTag 是 HKDF 的 info 前缀，也是 AAD 数组的第 0 项。
const apiResponseTag = "ltx-api-response-v1"

// ciphertextHeader 是加密响应的 Content-Type。
const ciphertextHeader = "application/vnd.ltx.encrypted+json"

// handshakePath 是握手端点。
const handshakePath = "/api/crypto/session"

// queryPath 是按番号批量查询的端点。
const queryPath = "/api/items/query"

// itemsPath 是目录端点。
const itemsPath = "/api/items"

// truncate 截断字符串用于报错。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
