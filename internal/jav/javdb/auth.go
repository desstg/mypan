package javdb

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// ————————————————————— 上游的「认证类」错误 —————————————————————
//
// JAVDB 的 API 有个很坑的形态：**HTTP 状态码是 200**，认证失败写在 body 里：
//
//	{"success":0,"action":"JWTVerificationError","message":"請登錄帳號","data":null}
//	{"success":0,"action":"BannedUser","message":"帳號已被禁用：系統檢測到…","data":null}
//
// 只看状态码的话，这两种情况和「成功」长得一模一样 —— 于是出现过一个很难查的
// 线上表现：账号被封之后，设置页仍然显示「登录正常」，Top250 却一条都出不来，
// 用户既看不出是没登录还是被封，也看不出该改什么。
//
// 所以 action 要一路带到 APIError 上，让上层能区分「网络问题 / 参数问题 /
// 身份问题」，并在身份出问题时**主动**把登录状态改成失效。

// 上游 action 取值。
const (
	// ActionJWTVerificationError：token 缺失、伪造、失效，或账号被改密/踢下线。
	ActionJWTVerificationError = "JWTVerificationError"
	// ActionBannedUser：账号被禁用（实测过的是「瀏覽速度遠超正常用戶」）。
	ActionBannedUser = "BannedUser"
	// ActionAuthRequired：有些节点用这个 action 表示「需要登录」。
	ActionAuthRequired = "AuthRequired"
)

// AuthAction 报告这个错误是不是「身份/认证」类问题，是则返回上游的 action。
//
// 判定分两路：优先看 action（准确），action 缺失时看 message 关键词
// （上游换文案不至于让状态显示退回「正常」）。
//
// 封号要**先判**：它的 message 里通常不含「請登錄帳號」，但它同样属于身份问题，
// 而且下一步动作更硬（换账号，不是重新登录）。
func AuthAction(err error) string {
	if err == nil {
		return ""
	}
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Action {
		case ActionBannedUser:
			return ActionBannedUser
		case ActionJWTVerificationError, ActionAuthRequired:
			return ae.Action
		}
		if looksLikeBannedMessage(ae.Message) {
			return ActionBannedUser
		}
		if looksLikeAuthMessage(ae.Message) {
			return ActionJWTVerificationError
		}
		return ""
	}
	msg := err.Error()
	if looksLikeBannedMessage(msg) {
		return ActionBannedUser
	}
	if looksLikeAuthMessage(msg) {
		return ActionJWTVerificationError
	}
	return ""
}

// IsAuthError 报告这个错误是不是身份类问题（含封号）。
func IsAuthError(err error) bool { return AuthAction(err) != "" }

// IsBanned 报告这个错误是不是「账号被禁用」。
//
// 单独一个判据是因为它的处置完全不同：token 失效可以重新登录，
// 封号只能换账号 —— 界面上要给出的下一步动作不是一回事。
func IsBanned(err error) bool {
	if err == nil {
		return false
	}
	var ae *APIError
	if errors.As(err, &ae) {
		if ae.Action == ActionBannedUser {
			return true
		}
		return looksLikeBannedMessage(ae.Message)
	}
	return looksLikeBannedMessage(err.Error())
}

func looksLikeAuthMessage(msg string) bool {
	switch {
	case strings.Contains(msg, "請登錄帳號"), strings.Contains(msg, "请登录账号"),
		strings.Contains(msg, "請先登錄"), strings.Contains(msg, "请先登录"),
		strings.Contains(msg, "登錄已過期"), strings.Contains(msg, "登录已过期"):
		return true
	}
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "please login") ||
		strings.Contains(lower, "jwtverification")
}

func looksLikeBannedMessage(msg string) bool {
	return strings.Contains(msg, "帳號已被禁用") || strings.Contains(msg, "账号已被禁用") ||
		strings.Contains(msg, "已被禁用") || strings.Contains(strings.ToLower(msg), "banned")
}

// ————————————————————— token 自身能读出的身份 —————————————————————
//
// 上游签的是 HS256，密钥在服务端，本地**验不了签**，也不需要验：
// 这里只用来「登录成功后显示是谁登的」，真正的有效性以一次真实请求为准
// （见 jav.Service.LoginWithToken）。

// TokenClaims 是 token 里能读到的身份信息。
type TokenClaims struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// ParseTokenClaims 从 JWT 的 payload 段里读身份。签名不校验。
//
// 读不出来不算错误路径 —— token 可能换成别的形状（上游换实现），
// 那种情况下调用方拿到零值、继续用真实请求验活即可。
func ParseTokenClaims(token string) (TokenClaims, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return TokenClaims{}, false
	}
	token = strings.TrimPrefix(token, "Bearer ")
	token = strings.TrimPrefix(token, "bearer ")
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return TokenClaims{}, false
	}
	payload, err := decodeBase64URL(parts[1])
	if err != nil {
		return TokenClaims{}, false
	}
	var claims TokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return TokenClaims{}, false
	}
	if claims.Username == "" && claims.ID == 0 {
		return TokenClaims{}, false
	}
	return claims, true
}

// LooksLikeToken 粗判一串东西像不像 JWT。
//
// 只用来在**发请求之前**拦掉明显贴错的内容（比如把密码贴进 token 框、
// 或者复制的时候只复制了一半）。判据刻意宽松：真正的有效性由上游说了算。
func LooksLikeToken(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	s = strings.TrimPrefix(s, "Bearer ")
	s = strings.TrimPrefix(s, "bearer ")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
	}
	// 头部应该是 {"alg":...} 这类可解的 JSON；解不出来说明不是 JWT。
	if _, err := decodeBase64URL(parts[0]); err != nil {
		return false
	}
	return true
}

// NormalizeToken 去掉用户可能一起复制进来的 `Bearer ` 前缀与首尾空白。
//
// 用户从抓包/浏览器里复制 token 时经常连前缀一起带上，带着它去发请求会得到
// `authorization: Bearer Bearer eyJ…`，上游只回一句「請登錄帳號」——
// 看起来像 token 无效，其实是格式问题。
func NormalizeToken(s string) string {
	s = strings.TrimSpace(s)
	for {
		lower := strings.ToLower(s)
		if strings.HasPrefix(lower, "bearer ") {
			s = strings.TrimSpace(s[len("bearer "):])
			continue
		}
		if strings.HasPrefix(s, "\"") && strings.HasSuffix(s, "\"") && len(s) > 1 {
			s = strings.Trim(s, "\"")
			s = strings.TrimSpace(s)
			continue
		}
		return s
	}
}

func decodeBase64URL(s string) ([]byte, error) {
	if pad := len(s) % 4; pad != 0 {
		s += strings.Repeat("=", 4-pad)
	}
	return base64.URLEncoding.DecodeString(s)
}
