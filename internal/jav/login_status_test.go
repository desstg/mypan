package jav

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// makeToken 造一个与上游同形的 JWT（header.payload.signature）。
// 签名是假的 —— 本地从来不校验签名，只读 payload 里的身份。
func makeToken(t *testing.T, id int64, username string) string {
	t.Helper()
	enc := func(s string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(s))
	}
	payload := `{"id":` + itoa(id) + `,"username":"` + username + `"}`
	return enc(`{"alg":"HS256"}`) + "." + enc(payload) + ".c2lnbmF0dXJl"
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf []byte
	for n > 0 {
		buf = append([]byte{byte('0' + n%10)}, buf...)
		n /= 10
	}
	return string(buf)
}

// TestLoginWithTokenStoresVerifiedToken 是第二种登录方式的主路径。
//
// 钉三件事：token 落库、状态是 ok、**账号名从 token 里读出来**（用户贴完 token
// 之后界面上要能看出「现在登的是谁」，否则换个账号都不知道换没换成）。
func TestLoginWithTokenStoresVerifiedToken(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()

	db := &stubJavdb{top250Result: []javdb.Movie{{ID: "m1", Number: "SSIS-001"}}}
	svc.testJavdb = db

	token := makeToken(t, 5236393, "desstgdesstg")
	res, err := svc.LoginWithToken(ctx, token)
	if err != nil {
		t.Fatalf("LoginWithToken: %v", err)
	}
	if !res.OK || !res.Verified {
		t.Fatalf("应当返回 ok+verified，got %+v", res)
	}
	if res.Username != "desstgdesstg" || res.UserID != 5236393 {
		t.Errorf("没能从 token 读出身份: %+v", res)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != token {
		t.Errorf("token 没落库，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusOK {
		t.Errorf("状态应当为 ok，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginCheckedAt); got == "" {
		t.Error("应当记下最近一次校验时间")
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavUsername); got != "desstgdesstg" {
		t.Errorf("账号名应当从 token 补上，got %q", got)
	}
	// 验活必须真的打过 Top250：否则「登录成功」是空话。
	if len(db.top250Calls) != 1 {
		t.Fatalf("验活应当打一次 Top250，got %d 次", len(db.top250Calls))
	}
}

// TestLoginWithTokenRejectsInvalidToken 钉住「错的 token 不许落库」。
//
// 这是用户报的那个毛病的正面防线：老实现「存进去就算登录成功」，
// 于是设置页写着正常、功能却一条数据都出不来。
func TestLoginWithTokenRejectsInvalidToken(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()

	const oldToken = "old.valid.token"
	if err := svc.settings.Update(ctx, map[string]string{
		settings.KeyJavToken:       oldToken,
		settings.KeyJavLoginStatus: LoginStatusOK,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	svc.testJavdb = &stubJavdb{top250Err: &javdb.APIError{
		Message: "請登錄帳號",
		Action:  javdb.ActionJWTVerificationError,
	}}

	res, err := svc.LoginWithToken(ctx, makeToken(t, 1, "someone"))
	if err == nil {
		t.Fatalf("失效 token 应当报错，got %+v", res)
	}
	if res.OK {
		t.Error("失效 token 不该被报告成 ok")
	}
	// 库里那串**好的** token 不能被换掉。
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != oldToken {
		t.Errorf("错的 token 不该覆盖已存的，got %q", got)
	}
	// 也不能因为用户贴错了一次就把当前登录状态改成失效。
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusOK {
		t.Errorf("贴错 token 不该影响现有状态，got %q", got)
	}
}

// TestLoginWithTokenBanned 让「封号」有自己的一档状态 —— 它的下一步动作
// 不是「重新登录」而是「换账号」。
func TestLoginWithTokenBanned(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	svc.testJavdb = &stubJavdb{top250Err: &javdb.APIError{
		Message: "帳號已被禁用：系統檢測到該帳號的瀏覽速度遠超正常用戶",
		Action:  javdb.ActionBannedUser,
	}}

	res, err := svc.LoginWithToken(ctx, makeToken(t, 5236393, "desstgdesstg"))
	if err == nil {
		t.Fatal("封号应当报错")
	}
	if res.Status != LoginStatusBanned {
		t.Errorf("状态应当是 banned，got %q", res.Status)
	}
	if !strings.Contains(err.Error(), "禁用") {
		t.Errorf("错误信息应当带上上游原话，got %v", err)
	}
}

// TestLoginWithTokenNetworkErrorKeepsToken 钉住第三档：验活失败但不是身份问题。
//
// 用户填对了 token、代理却没通的时候，不该逼他反复粘贴同一串东西 ——
// 存下来，但状态必须是「未验证」，不许冒充已验证。
func TestLoginWithTokenNetworkErrorKeepsToken(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	svc.testJavdb = &stubJavdb{top250Err: &javdb.APIError{Message: "响应不是 JSON（可能被反代/墙拦截了）"}}

	token := makeToken(t, 7, "whoever")
	res, err := svc.LoginWithToken(ctx, token)
	if err != nil {
		t.Fatalf("网络类失败不该直接报错: %v", err)
	}
	if res.Verified {
		t.Error("网络失败时 verified 必须是 false")
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != token {
		t.Errorf("token 应当存下来，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusUnverified {
		t.Errorf("状态应当是 unverified，got %q", got)
	}
	if res.Message == "" {
		t.Error("应当告诉用户为什么没验成")
	}
}

// TestLoginWithTokenRejectsGarbage 钉住输入校验：明显不是 token 的东西
// 不该白打一次上游。同时也是「用户把密码贴进 token 框」的兜底。
func TestLoginWithTokenRejectsGarbage(t *testing.T) {
	svc := newConfigService(t)
	db := &stubJavdb{}
	svc.testJavdb = db

	for _, bad := range []string{"", "   ", "desstg668006", "abcdef123456", "a.b"} {
		if _, err := svc.LoginWithToken(context.Background(), bad); err == nil {
			t.Errorf("%q 应当被拒绝", bad)
		}
	}
	if len(db.top250Calls) != 0 {
		t.Errorf("输入校验没过就不该打上游，got %d 次", len(db.top250Calls))
	}
}

// TestLoginWithTokenStripsBearerPrefix 钉住「从抓包里整行复制」的容错：
// 用户复制到的通常是 `authorization: Bearer eyJ…`，带着前缀去发请求会变成
// `Bearer Bearer …`，上游只回一句「請登錄帳號」—— 看起来像 token 错了。
func TestLoginWithTokenStripsBearerPrefix(t *testing.T) {
	svc := newConfigService(t)
	svc.testJavdb = &stubJavdb{top250Result: []javdb.Movie{{ID: "m1"}}}

	token := makeToken(t, 1, "someone")
	if _, err := svc.LoginWithToken(context.Background(), "Bearer "+token); err != nil {
		t.Fatalf("带 Bearer 前缀应当能被识别: %v", err)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != token {
		t.Errorf("落库的应当是剥掉前缀的裸 token，got %q", got)
	}
}

// TestConfigReportsRealLoginStatus 钉住「设置页显示的是真实状态」。
//
// 老实现的判据是 has_token ——「有 token」被当成「登录正常」，于是 token 被
// 上游作废之后界面照旧写着「正常」。这里逐档验一遍。
func TestConfigReportsRealLoginStatus(t *testing.T) {
	cases := []struct {
		name       string
		token      string
		rawStatus  string
		wantStatus string
	}{
		{"没有 token", "", "", LoginStatusUnknown},
		{"有 token 但状态是空的老库", "tok", "", LoginStatusUnverified},
		{"正常", "tok", LoginStatusOK, LoginStatusOK},
		{"token 失效", "tok", LoginStatusInvalid, LoginStatusInvalid},
		{"账号被封", "tok", LoginStatusBanned, LoginStatusBanned},
		{"密码错", "tok", LoginStatusError, LoginStatusError},
		{"历史遗留的 error 大小写", "tok", "error", LoginStatusError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := newConfigService(t)
			ctx := context.Background()
			patch := map[string]string{}
			if c.token != "" {
				patch[settings.KeyJavToken] = c.token
			}
			if c.rawStatus != "" {
				patch[settings.KeyJavLoginStatus] = c.rawStatus
			}
			if len(patch) > 0 {
				if err := svc.settings.Update(ctx, patch); err != nil {
					t.Fatalf("seed: %v", err)
				}
			}
			view, err := svc.Config(ctx)
			if err != nil {
				t.Fatalf("Config: %v", err)
			}
			if view.LoginStatus != c.wantStatus {
				t.Errorf("状态 = %q, want %q", view.LoginStatus, c.wantStatus)
			}
			if view.LoginStatusText == "" {
				t.Error("状态应当带一句人话（界面直接显示它）")
			}
		})
	}
}

// TestAuthErrorFromUpstreamMarksInvalid 是这次的**核心回归**：
// 上游在任意一次请求里说「請登錄帳號」，设置里的状态就必须变成失效，
// 而不是继续显示「正常」。
func TestAuthErrorFromUpstreamMarksInvalid(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	if err := svc.settings.Update(ctx, map[string]string{
		settings.KeyJavToken:       "tok",
		settings.KeyJavLoginStatus: LoginStatusOK,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	svc.noteUpstreamAuthError(&javdb.APIError{
		Message: "請登錄帳號",
		Action:  javdb.ActionJWTVerificationError,
	})
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusInvalid {
		t.Errorf("状态应当变成 invalid，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginMessage); !strings.Contains(got, "請登錄帳號") {
		t.Errorf("应当把上游原话存下来，got %q", got)
	}

	// 封号是另一档。
	svc.noteUpstreamAuthError(&javdb.APIError{
		Message: "帳號已被禁用：系統檢測到…",
		Action:  javdb.ActionBannedUser,
	})
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusBanned {
		t.Errorf("封号应当变成 banned，got %q", got)
	}

	// 一次成功之后要能自己好回去。
	svc.noteUpstreamAuthOK()
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusOK {
		t.Errorf("token 恢复可用后状态应当回到 ok，got %q", got)
	}
}

// TestAuthErrorReportIsDeduped 钉住去重：失效 token 会让每个请求都报同一条错，
// 不去重就是把设置表写出一道雪崩（同 ltx 那次 420 条日志的坑）。
func TestAuthErrorReportIsDeduped(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	boom := &javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionJWTVerificationError}

	svc.noteUpstreamAuthError(boom)
	first := svc.settings.StringAllowEmpty(settings.KeyJavLoginCheckedAt)
	if first == "" {
		t.Fatal("第一次应当写入校验时间")
	}
	// 第二次同内容不该再写 —— 记号不变即视为没写。
	svc.noteUpstreamAuthError(boom)
	svc.authMu.Lock()
	mark := svc.lastAuthReport
	svc.authMu.Unlock()
	if mark != LoginStatusInvalid+"|"+boom.Error() {
		t.Errorf("去重记号不对: %q", mark)
	}
	// 内容变了要能再写。
	svc.noteUpstreamAuthError(&javdb.APIError{Message: "請登錄帳號", Action: javdb.ActionBannedUser})
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusBanned {
		t.Errorf("换成封号后状态应当更新，got %q", got)
	}
	_ = ctx
}

// TestLoginBannedMarksBanned 钉住账号密码那条路的封号状态：
// 用户拿着被封的号点「登录」，界面不能只说「登录失败」——
// 那会让人一直对着密码框试。
func TestLoginBannedMarksBanned(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	svc.testJavdb = &stubJavdb{loginErr: &javdb.APIError{
		Message: "帳號已被禁用：系統檢測到該帳號的瀏覽速度遠超正常用戶",
		Action:  javdb.ActionBannedUser,
	}}
	view, err := svc.StartLogin(ctx)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "AB12", "desstgdesstg", "pw"); err == nil {
		t.Fatal("封号应当报错")
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusBanned {
		t.Errorf("状态应当是 banned，got %q", got)
	}

	// 密码错是另一档：下一步动作不同。
	svc.testJavdb = &stubJavdb{loginErr: &javdb.APIError{Message: "帳號或密碼錯誤"}}
	view, err = svc.StartLogin(ctx)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "AB12", "desstgdesstg", "wrong"); err == nil {
		t.Fatal("密码错应当报错")
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusError {
		t.Errorf("密码错时状态应当是 error，got %q", got)
	}
}

// TestLoginSuccessMarksOK 钉住「成功要写 checked_at 并清掉旧错误」。
func TestLoginSuccessMarksOK(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	if err := svc.settings.Update(ctx, map[string]string{
		settings.KeyJavLoginStatus:  LoginStatusBanned,
		settings.KeyJavLoginMessage: "帳號已被禁用",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	svc.testJavdb = &stubJavdb{loginToken: "new-token"}

	view, err := svc.StartLogin(ctx)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if _, err := svc.LoginWithCaptcha(ctx, view.ChallengeID, "ab12", "desstgdesstg", "pw"); err != nil {
		t.Fatalf("LoginWithCaptcha: %v", err)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusOK {
		t.Errorf("状态应当是 ok，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavToken); got != "new-token" {
		t.Errorf("token 应当落库，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginMessage); got != "" {
		t.Errorf("旧错误信息应当清掉，got %q", got)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginCheckedAt); got == "" {
		t.Error("应当记下校验时间")
	}
}

// TestProbeJavdbVerifiesToken 钉住「测试连接」不再说谎。
//
// 老的探活打的是日榜（不需要登录），所以 token 废了照样回「连通成功」——
// 用户点「测试连接」看到绿的，点开 Top250 却是空的。
func TestProbeJavdbVerifiesToken(t *testing.T) {
	svc := newConfigService(t)
	ctx := context.Background()
	if err := svc.settings.Update(ctx, map[string]string{
		settings.KeyJavToken:       "dead-token",
		settings.KeyJavLoginStatus: LoginStatusOK,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	db := &stubJavdb{top250Err: &javdb.APIError{
		Message: "請登錄帳號",
		Action:  javdb.ActionJWTVerificationError,
	}}
	svc.testJavdb = db
	// JAVBUS 也注入桩：TestConnection 会顺带探活它，不注入就是真打外网
	// （用例会慢 40 秒，还依赖网络）。
	svc.testJavbus = &stubJavbus{}

	out := svc.TestConnection(ctx)
	if out.Javdb.OK {
		t.Fatalf("token 失效时测试连接必须是失败: %+v", out.Javdb)
	}
	if len(db.top250Calls) != 1 {
		t.Errorf("有 token 时应当拿 Top250 验，got %d 次", len(db.top250Calls))
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusInvalid {
		t.Errorf("测试连接失败应当把状态写成效，got %q", got)
	}

	// 正常情况：验过之后状态回到 ok，并且明说「Top250 可读」。
	svc.testJavdb = &stubJavdb{top250Result: []javdb.Movie{{ID: "m1"}}}
	out = svc.TestConnection(ctx)
	if !out.Javdb.OK {
		t.Fatalf("token 有效时应当成功: %+v", out.Javdb)
	}
	if !strings.Contains(out.Javdb.Message, "Top250") {
		t.Errorf("结论应当点明验的是 Top250，got %q", out.Javdb.Message)
	}
	if got := svc.settings.StringAllowEmpty(settings.KeyJavLoginStatus); got != LoginStatusOK {
		t.Errorf("验过之后状态应当是 ok，got %q", got)
	}
}
