package jav

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"litepan/internal/domain"
	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// 账号密码登录（2026-12 起上游强制图形验证码）的两步实现。
//
// 背景：JAVDB 的 App 登录接口加了图片验证码。直接 POST /v1/sessions（只有账号密码）
// 会回 `UpgradeRequired: 請更新 App 到最新版本後再試` —— 那句话是引导用户升级到
// 带验证码的新版 App，不是真的版本号问题。正确流程是：
//
//	第一步  StartLogin        POST /v1/auth/captcha → {captcha_key, 图片 base64 GIF, expires_in}
//	第二步  LoginWithCaptcha  POST /v1/sessions    → 账号、密码、captcha_key、captcha
//
// 为什么分两个 HTTP 接口、为什么服务端记 challenge：
//   - captcha_key 是一次性挑战票据，必须原样随答案提交；把它留在服务端、浏览器只拿
//     随机 challenge_id，前端既不需要理解上游协议，也不能伪造/重放 key；
//   - 图片只有 5 分钟有效，且无论答对答错都只能用一次。提交时无论结果如何都先把
//     challenge 摘掉；前端失败后要重新调 StartLogin 换一张图。
//
// 另外还给「token 失效后的自动重登」做了收尾：重登也要过验证码，没法在后台静默完成，
// 所以自动重登已移除 —— token 失效只把状态标成 invalid，由用户来输一次验证码。

// LoginCaptchaView 是 StartLogin 给前端的验证码视图。
type LoginCaptchaView struct {
	// ChallengeID 是这次挑战的随机 ID；提交时回传，服务端据此找到 captcha_key。
	ChallengeID string `json:"challenge_id"`
	// Image 是可直接放进 <img src> 的 data URL（上游给的是 base64 GIF）。
	Image string `json:"image"`
	// ExpiresIn 是图片剩余有效秒数（上游一般 300）。
	ExpiresIn int `json:"expires_in"`
}

// loginCaptchaChallenge 是服务端保存的一次性挑战。
type loginCaptchaChallenge struct {
	// client 取这张图用的那个客户端实例 —— 提交走同一个实例（同一套设备凭据）。
	client    JavdbClient
	key       string
	expiresAt time.Time
}

// maxPendingCaptchaChallenges 限制内存里的待提交挑战数：每点一次登录 / 刷新
// 都会新增一条；正常使用只会有一两条，这里只是防止异常刷接口把 map 撑大。
const maxPendingCaptchaChallenges = 64

// StartLogin 取一张登录图形验证码，返回给前端展示的视图（不含上游 captcha_key）。
func (s *Service) StartLogin(ctx context.Context) (LoginCaptchaView, error) {
	if s.settings == nil {
		return LoginCaptchaView{}, errNotReady()
	}
	client, err := s.javdbClient()
	if err != nil {
		return LoginCaptchaView{}, upstreamErr(err)
	}
	lc, err := client.FetchLoginCaptcha(ctx)
	if err != nil {
		return LoginCaptchaView{}, upstreamErr(err)
	}
	id, err := newLoginChallengeID()
	if err != nil {
		return LoginCaptchaView{}, err
	}
	ttl := lc.ExpiresIn
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	now := time.Now()
	s.captchaMu.Lock()
	if s.captchaChallenges == nil {
		s.captchaChallenges = map[string]*loginCaptchaChallenge{}
	}
	for k, ch := range s.captchaChallenges {
		if !now.Before(ch.expiresAt) {
			delete(s.captchaChallenges, k)
		}
	}
	for len(s.captchaChallenges) >= maxPendingCaptchaChallenges {
		for k := range s.captchaChallenges {
			delete(s.captchaChallenges, k)
			break
		}
	}
	s.captchaChallenges[id] = &loginCaptchaChallenge{client: client, key: lc.Key, expiresAt: now.Add(ttl)}
	s.captchaMu.Unlock()

	mime := http.DetectContentType(lc.Image)
	if !strings.HasPrefix(mime, "image/") {
		mime = "image/gif"
	}
	return LoginCaptchaView{
		ChallengeID: id,
		Image:       "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(lc.Image),
		ExpiresIn:   int(ttl / time.Second),
	}, nil
}

// LoginWithCaptcha 用账号、密码和图上的验证码完成登录，并把 token / 账号密码落库。
//
// username / password 留空时用库里已存的（用户上次登录成功时存过）；验证码必须填。
// challenge 一次性：取出即删除，过期、未知、重复提交都给出可行动的提示。
func (s *Service) LoginWithCaptcha(ctx context.Context, challengeID, code, username, password string) (string, error) {
	if s.settings == nil {
		return "", errNotReady()
	}
	challengeID = strings.TrimSpace(challengeID)
	code = strings.TrimSpace(code)
	username = strings.TrimSpace(username)
	if username == "" {
		username = strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavUsername))
	}
	if password == "" {
		password = s.settings.StringAllowEmpty(settings.KeyJavPassword)
	}
	if username == "" || password == "" {
		return "", domain.Errorf(domain.CodeValidation, "请先填写 JAVDB 账号与密码")
	}
	if challengeID == "" {
		return "", domain.Errorf(domain.CodeValidation, "登录验证码无效，请点击「登录」重新获取")
	}
	if code == "" {
		return "", domain.Errorf(domain.CodeValidation, "请输入图片中的验证码")
	}

	now := time.Now()
	s.captchaMu.Lock()
	var ch *loginCaptchaChallenge
	if s.captchaChallenges != nil {
		ch = s.captchaChallenges[challengeID]
		delete(s.captchaChallenges, challengeID)
	}
	s.captchaMu.Unlock()
	if ch == nil {
		return "", domain.Errorf(domain.CodeValidation, "验证码已失效，请刷新验证码后再试")
	}
	if !now.Before(ch.expiresAt) {
		return "", domain.Errorf(domain.CodeValidation, "验证码已过期，请刷新验证码后再试")
	}
	client := ch.client
	if client == nil {
		var err error
		client, err = s.javdbClient()
		if err != nil {
			return "", upstreamErr(err)
		}
	}

	token, err := client.LoginWithCaptcha(ctx, username, password, ch.key, code)
	if err != nil {
		// 登录失败原样带出上游的 message：那里写着「验证码错误 / 账号或密码错误」
		// 这类用户能直接行动的原因。
		//
		// **封号要单独一档**：它的下一步动作不是「改密码」而是「换账号」。
		status := LoginStatusError
		if javdb.IsBanned(err) {
			status = LoginStatusBanned
		}
		_ = s.settings.UpdateSilent(ctx, map[string]string{
			settings.KeyJavLoginStatus:    status,
			settings.KeyJavLoginMessage:   err.Error(),
			settings.KeyJavLoginCheckedAt: time.Now().Format(time.RFC3339),
		})
		s.resetAuthReport()
		return "", upstreamErr(err)
	}

	// 登录成功顺带把账号密码一起存了 —— 用户在这一页填了它们，
	// 就是想让它长期生效，不该要求他再点一次保存。
	patch := map[string]string{
		settings.KeyJavToken:          token,
		settings.KeyJavUsername:       username,
		settings.KeyJavPassword:       password,
		settings.KeyJavLoginStatus:    LoginStatusOK,
		settings.KeyJavLoginMessage:   "",
		settings.KeyJavLastLoginAt:    time.Now().Format(time.RFC3339),
		settings.KeyJavLoginCheckedAt: time.Now().Format(time.RFC3339),
	}
	if err := s.settings.Update(ctx, patch); err != nil {
		return "", err
	}
	s.resetClientCache()
	s.resetAuthReport()
	return token, nil
}

// newLoginChallengeID 生成 128 位随机挑战 ID（hex）。
func newLoginChallengeID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", domain.Errorf(domain.CodeInternal, "生成验证码挑战 ID 失败")
	}
	return hex.EncodeToString(b), nil
}
