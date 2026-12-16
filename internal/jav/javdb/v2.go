package javdb

// X-JD v2 请求签名（2026-12-15 起 JavDB App API 强制）。
//
// 旧的 `jdSignature: {ts}.lpw6vgqzsp.{md5(ts+secret)}` 已被上游**全端点拒绝**：
// 一律回 HTTP 200 + `{"success":0,"action":"UpgradeRequired","message":"請更新 App..."}`
// —— 看起来像「版本太旧」，改 app_version 却毫无作用。真正的原因是签名换了：
//
//   - 业务请求带 4 个头：x-jd-device / x-jd-ts / x-jd-nonce / x-jd-sign；
//   - 签名 = hex(HMAC-SHA256(device_secret, canonical))；
//   - canonical 是 8 行 `\n` 拼接（末尾无换行）：
//
//     JD2
//     {METHOD 大写}
//     {URL path，如 /api/v1/movies/EbQDbA/reviews}
//     {urlencoded query，不带前导 ?；无 query 为空串}
//     {sha256hex(请求体字节)；空体取 sha256("")}
//     {Unix 秒}
//     {nonce，每次请求新随机字母数字串}
//     {device_id}
//
// 设备凭据（device_id + device_secret）不是写死的：每台设备首次使用前要向
// `POST /api/v2/devices` 登记，拿回一对 64 位 hex 的 secret。登记请求本身也用
// 同一套 canonical，只是最后一行放 App 内置的 key id（X-JD-Key）并用内置密钥签名。
//
// 协议细节由社区抓包 + 重算核对（javdb-cli#132、javdb-app-web 2026-12-15 的实现），
// 本文件里的黄金向量由独立 Python 脚本算出，见 javdb_test.go 的 v2 用例。

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

const (
	// v2AppKeyID 是 App 内置的登记用 key id（登记请求带 X-JD-Key）。
	v2AppKeyID = "zgderkluz0"
	// v2AppHMACKey 是登记用内置密钥（仅用于 /api/v2/devices；业务请求用的是设备自己的 secret）。
	v2AppHMACKey = "e1184d85e8e82e466ecc6d6932462eeae0ef6856f15288222234d107b1f812b6"
	// v2UserAgent 与新版 App 一致。旧 UA `Dart/3.4|3.5` 伴随旧签名一起退役。
	v2UserAgent      = "Dart/3.14 (dart:io)"
	v2AcceptLanguage = "zh-TW"
	v2AppPlatform    = "android"
	// v2AppVersion / v2AppVersionNumber 是官方 1.9.44 的登录协议字段值
	// （app_version 是渠道字面量 "official"；版本号才是 1.9.44）。
	v2AppVersion       = "official"
	v2AppVersionNumber = "1.9.44"
	v2DevicePath       = "/api/v2/devices"
	v2NonceLen         = 24
	v2NonceAlphabet    = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

// v2Canonical 拼出 X-JD v2 的待签串（8 行、\n 连接、末尾无换行）。
func v2Canonical(method, apiPath, rawQuery string, body []byte, ts, nonce, lastID string) string {
	sum := sha256.Sum256(body)
	return strings.Join([]string{
		"JD2",
		strings.ToUpper(method),
		apiPath,
		rawQuery,
		hex.EncodeToString(sum[:]),
		ts,
		nonce,
		lastID,
	}, "\n")
}

// v2Sign 计算 x-jd-sign：hex(HMAC-SHA256(key, canonical))。
// key 直接取凭据字符串的 UTF-8 字节（设备 secret 本身就是 64 位 hex 字符串，不预先解码）。
func v2Sign(key, canonical string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// v2Quote 按 RFC 3986 unreserved 做百分号编码（空格为 %20，不是 +）。
//
// 不直接用 url.QueryEscape：它把空格编成 `+`，而 canonical 里是**实际发出去的
// query 原文**。上游用同一份原文重算签名，编码风格不一致就会 InvalidSignature。
// 这里让「签名用的串」与「拼进 URL 的串」是同一个函数的输出，从根上不会分叉。
func v2Quote(s string) string {
	const upperHex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(upperHex[c>>4])
		b.WriteByte(upperHex[c&0x0f])
	}
	return b.String()
}

// v2EncodeQuery 把 url.Values 编成 canonical 用的 query 串。
// 键按字典序（与 url.Values.Encode 一致，保证同一组参数每次得到同一个串），
// 值保持切片顺序；空格编成 %20。
func v2EncodeQuery(params url.Values) string {
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		ek := v2Quote(k)
		for _, v := range params[k] {
			parts = append(parts, ek+"="+v2Quote(v))
		}
	}
	return strings.Join(parts, "&")
}

// randomV2Nonce 返回 24 位随机字母数字串（每次请求都必须是新的，重放会被判 ReplayedRequest）。
func randomV2Nonce() (string, error) {
	buf := make([]byte, v2NonceLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成随机数失败: %w", err)
	}
	out := make([]byte, v2NonceLen)
	for i, b := range buf {
		out[i] = v2NonceAlphabet[int(b)%len(v2NonceAlphabet)]
	}
	return string(out), nil
}

// randomUUIDv4 生成登录表单里的 device_uuid（随机 v4 UUID）。
func randomUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("生成随机数失败: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
