package jav

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// 这一组用例钉住「图形验证码两步登录」（2026-12 上游新增）。

// TestStartLoginReturnsCaptchaImage 第一步：取图、服务端保存一次性挑战、不把上游 key 交给前端。
func TestStartLoginReturnsCaptchaImage(t *testing.T) {
	svc := newConfigService(t)
	db := &stubJavdb{}
	svc.testJavdb = db

	view, err := svc.StartLogin(context.Background())
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if len(view.ChallengeID) != 32 {
		t.Errorf("challenge_id 应为 32 位随机 hex，got %q", view.ChallengeID)
	}
	const prefix = "data:image/gif;base64,"
	if !strings.HasPrefix(view.Image, prefix) {
		t.Fatalf("image 应是 data URL，got %.40q", view.Image)
	}
	raw, derr := base64.StdEncoding.DecodeString(strings.TrimPrefix(view.Image, prefix))
	if derr != nil || len(raw) == 0 || string(raw[:6]) != "GIF89a" {
		t.Errorf("data URL 里的图片解码不对: %v %q", derr, raw)
	}
	if view.ExpiresIn != 300 {
		t.Errorf("expires_in = %d, want 300", view.ExpiresIn)
	}
	if strings.Contains(view.Image, "test-captcha-key") || strings.Contains(view.ChallengeID, "test-captcha-key") {
		t.Error("上游 captcha_key 不应出现在给前端的任何字段里")
	}
	if db.captchaCalls != 1 {
		t.Errorf("应向上游取一次验证码，got %d", db.captchaCalls)
	}

	svc.captchaMu.Lock()
	ch := svc.captchaChallenges[view.ChallengeID]
	svc.captchaMu.Unlock()
	if ch == nil {
		t.Fatal("服务端应当保存这次挑战")
	}
	if ch.key != "test-captcha-key-1" {
		t.Errorf("保存的 captcha_key = %q", ch.key)
	}
	if ch.client != db {
		t.Error("挑战应记住取图用的客户端实例，提交时走同一个")
	}
	if d := time.Until(ch.expiresAt); d < 250*time.Second || d > 305*time.Second {
		t.Errorf("过期时间不对: 还剩 %v", d)
	}
}

// TestLoginWithCaptchaSuccessStoresToken 第二步成功：key 原样带回、token/账号密码落库、挑战一次性。
func TestLoginWithCaptchaSuccessStoresToken(t *testing.T) {
	svc := newConfigService(t)
	db := &stubJavdb{loginToken: "fresh-token"}
	svc.testJavdb = db
	ctx := context.Background()

	view, err := svc.StartLogin(ctx)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	token, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "ab12", "desstgdesstg@163.com", "pw-123")
	if err != nil {
		t.Fatalf("LoginWithCaptcha: %v", err)
	}
	if token != "fresh-token" {
		t.Errorf("token = %q", token)
	}
	if db.loginCalls != 1 {
		t.Errorf("应调用一次上游登录，got %d", db.loginCalls)
	}
	if db.lastCaptchaKey != "test-captcha-key-1" {
		t.Errorf("提交时的 captcha_key = %q，应为取图时那个", db.lastCaptchaKey)
	}
	if db.lastCaptchaCode != "ab12" {
		t.Errorf("提交的 captcha = %q", db.lastCaptchaCode)
	}
	if db.lastLoginUsername != "desstgdesstg@163.com" {
		t.Errorf("提交的用户名 = %q", db.lastLoginUsername)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != "fresh-token" {
		t.Errorf("token 应落库，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavUsername); got != "desstgdesstg@163.com" {
		t.Errorf("账号应落库，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavPassword); got != "pw-123" {
		t.Errorf("密码应落库，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusOK {
		t.Errorf("状态应为 ok，got %q", got)
	}

	// 挑战是一次性的：同一个 challenge_id 不能再用第二次。
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "ab12", "desstgdesstg@163.com", "pw-123"); err == nil {
		t.Fatal("同一个 challenge 重复提交应当被拒（验证码一次性）")
	}
	if db.loginCalls != 1 {
		t.Errorf("重复提交不该再打上游，got %d 次登录", db.loginCalls)
	}
}

// TestLoginWithCaptchaUsesStoredCredentials 账号密码留空时用库里已存的（与旧 Login 的回落一致）。
func TestLoginWithCaptchaUsesStoredCredentials(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	if err := svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername: "saved@example.com",
		settings.KeyJavPassword: "saved-pw",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	db := &stubJavdb{loginToken: "tok2"}
	svc.testJavdb = db
	view, err := svc.StartLogin(ctx)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "ab12", "", ""); err != nil {
		t.Fatalf("LoginWithCaptcha: %v", err)
	}
	if db.lastLoginUsername != "saved@example.com" {
		t.Errorf("应使用库里保存的账号，got %q", db.lastLoginUsername)
	}
}

// TestLoginWithCaptchaValidatesChallenge 未知 / 过期 / 空验证码 / 缺账号密码 都要给可行动的报错，
// 且不该把无效提交打到上游。
func TestLoginWithCaptchaValidatesChallenge(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	db := &stubJavdb{loginToken: "tok"}
	svc.testJavdb = db

	// 缺账号密码（新服务没存过）→ 直接拒。
	if _, err := svc.LoginWithCaptcha(ctx, "whatever", "ab12", "", ""); err == nil || !strings.Contains(err.Error(), "账号与密码") {
		t.Errorf("缺账号密码应报错，got %v", err)
	}

	view, err := svc.StartLogin(ctx)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	// 空验证码：提示输入，且不消耗这次挑战（用户还能补输）。
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "   ", "u", "p"); err == nil || !strings.Contains(err.Error(), "验证码") {
		t.Errorf("空验证码应报错，got %v", err)
	}
	// 未知 challenge_id。
	if _, err := svc.LoginWithCaptcha(ctx, "not-a-real-id", "ab12", "u", "p"); err == nil || !strings.Contains(err.Error(), "失效") {
		t.Errorf("未知 challenge 应提示失效，got %v", err)
	}
	if db.loginCalls != 0 {
		t.Errorf("以上无效提交都不该调用上游登录，got %d", db.loginCalls)
	}

	// 过期：把保存的过期时间拨到过去。
	svc.captchaMu.Lock()
	svc.captchaChallenges[view.ChallengeID].expiresAt = time.Now().Add(-time.Second)
	svc.captchaMu.Unlock()
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "ab12", "u", "p"); err == nil || !strings.Contains(err.Error(), "过期") {
		t.Errorf("过期挑战应提示过期，got %v", err)
	}
	if db.loginCalls != 0 {
		t.Errorf("过期挑战不该调用上游登录，got %d", db.loginCalls)
	}
}

// TestLoginWithCaptchaUpstreamErrorKeepsOldToken 验证码/密码错：上游文案原样带出，旧 token 不被清掉。
func TestLoginWithCaptchaUpstreamErrorKeepsOldToken(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	if err := svc.settings.Update(ctx, map[string]string{settings.KeyJavToken: "old-token"}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	svc.testJavdb = &stubJavdb{loginErr: &javdb.APIError{Message: "驗證碼錯誤", Action: "InvalidCaptcha"}}
	view, err := svc.StartLogin(ctx)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "zzzz", "u", "p"); err == nil || !strings.Contains(err.Error(), "驗證碼錯誤") {
		t.Fatalf("应带出上游错误文案，got %v", err)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusError {
		t.Errorf("状态应为 error，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginMessage); got != "驗證碼錯誤" {
		t.Errorf("错误信息应落库，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != "old-token" {
		t.Errorf("登录失败不该动已有 token，got %q", got)
	}
}

// TestStartLoginUpstreamError 取图失败（网络/限流）要把原因带出来，且不留下空挑战。
func TestStartLoginUpstreamError(t *testing.T) {
	svc := newConfigService(t)
	svc.testJavdb = &stubJavdb{captchaErr: &javdb.APIError{Message: "请求过于频繁"}}
	if _, err := svc.StartLogin(context.Background()); err == nil || !strings.Contains(err.Error(), "请求过于频繁") {
		t.Fatalf("应带出上游错误，got %v", err)
	}
	svc.captchaMu.Lock()
	n := len(svc.captchaChallenges)
	svc.captchaMu.Unlock()
	if n != 0 {
		t.Errorf("取图失败不该留下挑战，got %d", n)
	}
}

// TestTokenInvalidDoesNotAutoRelogin token 失效后不再用存着的账号密码偷偷后台登录：
// 登录要过图形验证码，后台做不了；状态停在 invalid，等用户手动输验证码。
func TestTokenInvalidDoesNotAutoRelogin(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	if err := svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername: "u@example.com",
		settings.KeyJavPassword: "pw",
		settings.KeyJavToken:    "old-token",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	db := &stubJavdb{loginToken: "fresh-token"}
	svc.testJavdb = db

	svc.noteUpstreamAuthError(&javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError})
	time.Sleep(150 * time.Millisecond)
	if db.loginCalls != 0 {
		t.Errorf("不该自动重登，got %d 次登录", db.loginCalls)
	}
	if db.captchaCalls != 0 {
		t.Errorf("不该自动取验证码，got %d 次", db.captchaCalls)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusInvalid {
		t.Errorf("状态应为 invalid，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != "old-token" {
		t.Errorf("token 不该被后台改写，got %q", got)
	}
}
