package javdb

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func sampleToken(payload string) string {
	return b64(`{"alg":"HS256"}`) + "." + b64(payload) + ".sig"
}

// TestAuthActionClassification 钉住「怎么认出上游的认证失败」。
//
// JAVDB 的认证失败是 **HTTP 200 + success:0 + action**，只看状态码永远发现不了。
func TestAuthActionClassification(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		action string
		banned bool
	}{
		{"token 失效（action）", &APIError{Message: "請登錄帳號", Action: ActionJWTVerificationError}, ActionJWTVerificationError, false},
		{"账号被封（action）", &APIError{Message: "帳號已被禁用：系統檢測到…", Action: ActionBannedUser}, ActionBannedUser, true},
		{"只有 message 的登录墙", &APIError{Message: "請登錄帳號"}, ActionJWTVerificationError, false},
		{"只有 message 的封号", &APIError{Message: "帳號已被禁用"}, ActionBannedUser, true},
		{"普通错误", &APIError{Message: "參數不能爲空: username"}, "", false},
		{"网络错误", errors.New("网络错误: i/o timeout"), "", false},
		{"nil", nil, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AuthAction(c.err); got != c.action {
				t.Errorf("AuthAction = %q, want %q", got, c.action)
			}
			if got := IsBanned(c.err); got != c.banned {
				t.Errorf("IsBanned = %v, want %v", got, c.banned)
			}
			if got := IsAuthError(c.err); got != (c.action != "") {
				t.Errorf("IsAuthError = %v", got)
			}
		})
	}
}

// TestParseTokenClaims 从真实形状的 token 里读身份。
// 用实测拿到的那串（账号 desstgdesstg / id 5236393）。
func TestParseTokenClaims(t *testing.T) {
	const real = "eyJhbGciOiJIUzI1NiJ9.eyJpZCI6NTIzNjM5MywidXNlcm5hbWUiOiJkZXNzdGdkZXNzdGcifQ.O8tmCbKHmMojYpt8SXRz7-7hiM1Xh3LC5FV6_emiviU"
	claims, ok := ParseTokenClaims(real)
	if !ok {
		t.Fatal("应当能从真实 token 读出身份")
	}
	if claims.ID != 5236393 || claims.Username != "desstgdesstg" {
		t.Errorf("claims = %+v", claims)
	}
	// 带 Bearer 前缀也能读（用户从抓包里整行复制是常态）。
	if _, ok := ParseTokenClaims("Bearer " + real); !ok {
		t.Error("带 Bearer 前缀应当也能读")
	}
	// 读不出来不是错误路径，只是拿不到身份。
	for _, bad := range []string{"", "abc", "a.b", "a.b.c"} {
		if _, ok := ParseTokenClaims(bad); ok {
			t.Errorf("%q 不该读出身份", bad)
		}
	}
}

// TestLooksLikeToken 钉住输入校验的宽严：
// 宽到能接受真 token 的各种粘贴形态，严到能拦住密码/半截复制。
func TestLooksLikeToken(t *testing.T) {
	real := sampleToken(`{"id":1,"username":"x"}`)
	if !LooksLikeToken(real) {
		t.Error("正常 token 应当通过")
	}
	if !LooksLikeToken("Bearer " + real) {
		t.Error("带 Bearer 前缀应当通过（NormalizeToken 会剥掉）")
	}
	for _, bad := range []string{"", "   ", "desstg668006", "eyJhbGciOiJIUzI1NiJ9", real[:20], "a.b.c"} {
		if LooksLikeToken(bad) {
			t.Errorf("%q 不该被当成 token", bad)
		}
	}
}

// TestNormalizeToken 钉住「粘贴容错」：用户复制到的往往是整行。
func TestNormalizeToken(t *testing.T) {
	real := sampleToken(`{"id":1,"username":"x"}`)
	cases := map[string]string{
		real:               real,
		"  " + real + "  ": real,
		"Bearer " + real:   real,
		"bearer " + real:   real,
		"Bearer  " + real:  real,
		`"` + real + `"`:   real,
		"":                 "",
	}
	for in, want := range cases {
		if got := NormalizeToken(in); got != want {
			t.Errorf("NormalizeToken(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAuthErrorReportedOnce 钉住客户端侧的去重：同一个失效 token 会被
// 每个请求打到，不上报几百次。
func TestAuthErrorReportedOnce(t *testing.T) {
	var got []string
	c, err := New(Options{OnAuthError: func(err error) { got = append(got, err.Error()) }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	boom := &APIError{Message: "請登錄帳號", Action: ActionJWTVerificationError}
	c.reportAuthError(boom)
	c.reportAuthError(boom)
	if len(got) != 1 {
		t.Fatalf("同一内容应当只上报一次，got %d", len(got))
	}
	// 换了内容要能再报。
	c.reportAuthError(&APIError{Message: "帳號已被禁用", Action: ActionBannedUser})
	if len(got) != 2 {
		t.Fatalf("换内容应当再报一次，got %d", len(got))
	}
	// 非认证错误不上报。
	c.reportAuthError(&APIError{Message: "參數不能爲空: username"})
	if len(got) != 2 {
		t.Fatalf("非认证错误不该上报，got %d", len(got))
	}
}

// TestAuthOKClearsDedupe 钉住「恢复后能自己好回去」：
// 成功一次要清记号，好让下一次失效还能再报。
func TestAuthOKClearsDedupe(t *testing.T) {
	var errs, oks int
	c, err := New(Options{
		OnAuthError: func(error) { errs++ },
		OnAuthOK:    func() { oks++ },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	boom := &APIError{Message: "請登錄帳號", Action: ActionJWTVerificationError}
	c.reportAuthError(boom)
	c.reportAuthOK()
	if oks != 1 {
		t.Fatalf("成功时应当通知一次，got %d", oks)
	}
	// 记号已清：同一个错误能再报一次。
	c.reportAuthError(boom)
	if errs != 2 {
		t.Fatalf("恢复后再失效应当再报，got %d 次", errs)
	}
	// 没报过错的客户端，成功不该触发回调（否则每次请求都写一次库）。
	c2, _ := New(Options{OnAuthOK: func() { oks++ }})
	c2.reportAuthOK()
	if oks != 1 {
		t.Errorf("没有失效记录时不该触发 OnAuthOK，got %d", oks)
	}
}

// TestBannedMessageNotMistakenForTokenError 钉住封号与 token 失效分得开：
// 两者在界面上的下一步动作不同（换账号 vs 重新登录）。
func TestBannedMessageNotMistakenForTokenError(t *testing.T) {
	banned := &APIError{
		Message: "帳號已被禁用：系統檢測到該帳號的瀏覽速度遠超正常用戶，判定為異常採集行為。",
		Action:  ActionBannedUser,
	}
	if !IsBanned(banned) {
		t.Error("应当判定为封号")
	}
	if !IsAuthError(banned) {
		t.Error("封号也属于身份问题")
	}
	if !strings.Contains(banned.Error(), "禁用") {
		t.Error("错误文案应当保留上游原话")
	}
}
