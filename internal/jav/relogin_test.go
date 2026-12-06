package jav

import (
	"context"
	"testing"
	"time"

	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// 这一组用例钉住「token 失效后自己重登」。
//
// 为什么要它：JAVDB 的登录会话是单一有效的 —— 手机 App 或另一台实例一登录，
// 本地 token 立刻作废（实测一小时左右就会遇上）。没有自动重登时，用户看到的是
// 一个红字「登录已失效」，而 TOP250 与「按实体搜」要等他手动点一次登录才恢复。

func waitStatus(t *testing.T, f *catalogFixture, want string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if got := f.svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等 %s 超时，当前状态 = %q", want, f.svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus))
}

// TestAutoReloginAfterTokenInvalid 钉住主路径：有账号密码时，失效后自动重登并把状态修好。
func TestAutoReloginAfterTokenInvalid(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername: "desstgdesstg",
		settings.KeyJavPassword: "pw",
		settings.KeyJavToken:    "old-token",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	f.db.loginToken = "fresh-token"

	f.svc.noteUpstreamAuthError(&javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError})

	waitStatus(t, f, LoginStatusOK, 2*time.Second)
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavToken); got != "fresh-token" {
		t.Errorf("新 token 应当落库，got %q", got)
	}
	if f.db.loginCalls != 1 {
		t.Errorf("应当只登录一次，got %d", f.db.loginCalls)
	}
}

// TestAutoReloginSkippedWhenBanned 钉住「封号不重登」：重登只会多撞一次上游，
// 而且封号这件事重登是解决不了的。
func TestAutoReloginSkippedWhenBanned(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername: "desstgdesstg",
		settings.KeyJavPassword: "pw",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	f.svc.noteUpstreamAuthError(&javdb.APIError{Message: "帳號已被禁用", Action: javdb.ActionBannedUser})
	time.Sleep(300 * time.Millisecond)
	if f.db.loginCalls != 0 {
		t.Errorf("封号时不该自动重登，got %d 次", f.db.loginCalls)
	}
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusBanned {
		t.Errorf("状态应当是 banned，got %q", got)
	}
}

// TestAutoReloginSkippedWithoutPassword 钉住「只贴 token 的部署不重登」。
func TestAutoReloginSkippedWithoutPassword(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavToken: "only-token",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	f.svc.noteUpstreamAuthError(&javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError})
	time.Sleep(300 * time.Millisecond)
	if f.db.loginCalls != 0 {
		t.Errorf("没有密码时不该尝试重登，got %d 次", f.db.loginCalls)
	}
}

// TestRankingTop250ReloginsOnMissingToken 钉住「没有 token 时当场登录再重试」。
//
// 这一条是实测补出来的：token 为空时 Top250 **本地就直接拒**（requireToken），
// 根本不发请求 → 也就不会触发 OnAuthError 回调 → 异步重登永远救不了这一次请求。
// 用户看到的是「该接口需要登录 token」那句红字，点一次登录才好 —— 正是旧版的痛点。
func TestRankingTop250ReloginsOnMissingToken(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername: "desstgdesstg",
		settings.KeyJavPassword: "pw",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	f.db.top250ErrOnce = javdb.ErrNoToken
	f.db.top250Result = []javdb.Movie{{ID: "m1", Number: "SSIS-001"}}
	f.db.loginToken = "fresh"

	res, err := f.svc.Ranking(ctx, RankingQuery{Kind: RankingTop250, Type: "all", Page: 1})
	if err != nil {
		t.Fatalf("应当自动登录后重试成功，got %v", err)
	}
	if len(res.Movies) != 1 {
		t.Fatalf("应当拿到重试后的结果，got %d", len(res.Movies))
	}
	if f.db.loginCalls != 1 {
		t.Errorf("应当登录一次，got %d", f.db.loginCalls)
	}
	if got := f.svc.settings.StringAllowEmpty(settings.KeyJavToken); got != "fresh" {
		t.Errorf("新 token 应当落库，got %q", got)
	}
}

// TestRankingTop250NoCredsKeepsError 钉住「没账号密码时还是照实报错」。
func TestRankingTop250NoCredsKeepsError(t *testing.T) {
	f := newCatalogFixture(t)
	f.db.top250ErrOnce = javdb.ErrNoToken

	_, err := f.svc.Ranking(context.Background(), RankingQuery{Kind: RankingTop250, Type: "all", Page: 1})
	if err == nil {
		t.Fatal("没有账号密码时应当报错")
	}
	if f.db.loginCalls != 0 {
		t.Errorf("不该尝试登录，got %d", f.db.loginCalls)
	}
}

// TestAutoReloginCooldown 钉住冷却：失效 token 会被每个请求打到，
// 没有冷却就是拿自己账号做高频登录（那正是封号原因）。
func TestAutoReloginCooldown(t *testing.T) {
	f := newCatalogFixture(t)
	ctx := context.Background()
	if err := f.svc.settings.Update(ctx, map[string]string{
		settings.KeyJavUsername: "desstgdesstg",
		settings.KeyJavPassword: "pw",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	f.db.loginErr = &javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError}

	boom := &javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError}
	for i := 0; i < 5; i++ {
		f.svc.noteUpstreamAuthError(boom)
		time.Sleep(30 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)
	if f.db.loginCalls != 1 {
		t.Fatalf("冷却期内应当只登录一次，got %d", f.db.loginCalls)
	}

	// 冷却时间到了要能再试一次（这里把记账时间往前拨）。
	f.svc.reloginMu.Lock()
	f.svc.reloginAt = time.Now().Add(-autoReloginCooldown - time.Second)
	f.svc.reloginMu.Unlock()
	f.svc.noteUpstreamAuthError(boom)
	time.Sleep(400 * time.Millisecond)
	if f.db.loginCalls != 2 {
		t.Errorf("冷却结束后应当再试，got %d 次", f.db.loginCalls)
	}
}
