package jav

import (
	"context"
	"testing"

	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// TestLogoutClearsCredentials 钉住「退出登录」的核心语义。
//
// 用户的诉求是「不想登了就退出来，防止封号」：只要 token 还在库里，
// 后台的订阅检查 / 磁链补扫 / 详情补缺就会一直带着登录身份打上游，
// 而用户在界面上看不见这些请求、也关不掉。
func TestLogoutClearsCredentials(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername:     "desstgdesstg",
		settings.KeyJavPassword:     "pw",
		settings.KeyJavToken:        "tok",
		settings.KeyJavLoginStatus:  LoginStatusOK,
		settings.KeyJavLoginMessage: "",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := f.svc.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavToken); got != "" {
		t.Errorf("token 应当被清掉，got %q", got)
	}
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavPassword); got != "" {
		t.Errorf("密码应当被清掉，got %q", got)
	}
	// 账号名留着：它不参与任何请求，只是让下次登录少打一遍。
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavUsername); got != "desstgdesstg" {
		t.Errorf("账号名应当保留，got %q", got)
	}
	view, err := f.svc.Config(ctx)
	if err != nil {
		t.Fatalf("Config: %v", err)
	}
	if view.HasToken || view.HasPassword {
		t.Errorf("视图里不该还报「配过凭据」: has_token=%v has_password=%v", view.HasToken, view.HasPassword)
	}
	if view.LoginStatus != LoginStatusUnknown {
		t.Errorf("状态应当是 unknown（未登录），got %q", view.LoginStatus)
	}
	if view.LoginMessage != "" {
		t.Errorf("退出后不该再挂着上次的错误文案，got %q", view.LoginMessage)
	}
}

// TestLogoutStopsAutoRelogin 钉住「退出之后不会偷偷再登回去」。
//
// 自动重登已经移除（登录要过图形验证码）；这里确认退出后即便又收到认证错，
// 也不会发起任何登录/取验证码请求，状态停在未登录。
func TestLogoutStopsAutoRelogin(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername: "desstgdesstg",
		settings.KeyJavPassword: "pw",
		settings.KeyJavToken:    "tok",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := f.svc.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	// 退出之后再报一次认证错（真实场景：某个后台请求刚好在退出前后失败了）。
	f.svc.noteUpstreamAuthError(&javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError})
	if f.db.loginCalls != 0 {
		t.Errorf("退出之后不该自动重登，got %d 次", f.db.loginCalls)
	}
	if f.db.captchaCalls != 0 {
		t.Errorf("退出之后不该去取验证码，got %d 次", f.db.captchaCalls)
	}
}

// TestLogoutThenSiteStillWorks 钉住「退出后不影响免登录能力」。
//
// 退出登录不是「关掉番号功能」：榜单/搜索/磁链/刮削都还能走官网页面。
func TestLogoutThenSiteStillWorks(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavToken: "tok",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := f.svc.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}

	// 退出后热榜走 API 会被拒（因为没有 token），但官网通道应当顶上。
	f.db.hotErr = &javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError}
	f.db.siteRankResult = []javdb.Movie{{ID: "a1", Number: "IDPC-015", Title: "甲"}}
	res, err := f.svc.Ranking(ctx, RankingQuery{Kind: RankingDaily, Type: "0", Page: 1})
	if err != nil {
		t.Fatalf("退出后榜单应当仍可用（官网通道）: %v", err)
	}
	if len(res.Movies) != 1 || res.Source != SourceSite {
		t.Errorf("应当来自官网通道，got %d 条 source=%q", len(res.Movies), res.Source)
	}
}
