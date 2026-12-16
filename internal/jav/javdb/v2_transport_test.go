package javdb

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// v2Capture 记录一个 httptest 服务器收到的请求并校验 X-JD v2 签名。
type v2Capture struct {
	t             *testing.T
	mu            sync.Mutex
	registrations int
	requests      int
	nonces        []string
	lastErr       string
}

// verify 校验请求签名：sign == HMAC(key, canonical(实际发出的 method/path/query/body/...))。
func (v *v2Capture) verify(r *http.Request, key, lastID string) ([]byte, bool) {
	v.t.Helper()
	body, _ := io.ReadAll(r.Body)
	ts := r.Header.Get("X-JD-Ts")
	nonce := r.Header.Get("X-JD-Nonce")
	canonical := v2Canonical(r.Method, r.URL.Path, r.URL.RawQuery, body, ts, nonce, lastID)
	want := v2Sign(key, canonical)
	got := r.Header.Get("X-JD-Sign")
	if ts == "" || nonce == "" || got == "" || got != want {
		v.mu.Lock()
		v.lastErr = "签名不匹配: header=" + got + " want=" + want + " canonical=" + canonical
		v.mu.Unlock()
		return body, false
	}
	v.mu.Lock()
	v.nonces = append(v.nonces, nonce)
	v.mu.Unlock()
	return body, true
}

func (v *v2Capture) fail(w http.ResponseWriter, msg string) {
	v.mu.Lock()
	v.lastErr = msg
	v.mu.Unlock()
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(`{"success":0,"action":"TestFailure","message":"` + msg + `"}`))
}

// TestV2DeviceRegistrationThenSignedRequests 钉住新传输层的主路径：
//   - 没有设备凭据时先 POST {origin}/api/v2/devices（X-JD-Key + 内置密钥签名）登记；
//   - 之后每个业务请求带 x-jd-device/ts/nonce/sign 四个头，用设备 secret 签名；
//   - 同一个客户端复用登记结果，每次请求 nonce 都不同；
//   - 登记成功会回调 OnDeviceRegistered（上层据此落库）。
func TestV2DeviceRegistrationThenSignedRequests(t *testing.T) {
	cap := &v2Capture{t: t}
	const devID, devSecret = "dev-abc", "secret-xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/devices":
			cap.mu.Lock()
			cap.registrations++
			cap.mu.Unlock()
			if r.Method != http.MethodPost || r.Header.Get("X-JD-Key") != v2AppKeyID || r.Header.Get("X-JD-Device") != "" {
				cap.fail(w, "登记请求头不对")
				return
			}
			if !strings.HasPrefix(r.Header.Get("User-Agent"), "Dart/3.14") {
				cap.fail(w, "登记 UA 不对: "+r.Header.Get("User-Agent"))
				return
			}
			body, ok := cap.verify(r, v2AppHMACKey, v2AppKeyID)
			if !ok {
				cap.fail(w, "登记签名错误")
				return
			}
			if string(body) != `{"platform":"android","app_version":"official","app_version_number":"1.9.44"}` {
				cap.fail(w, "登记 body 不对: "+string(body))
				return
			}
			_, _ = w.Write([]byte(`{"success":1,"data":{"device_id":"` + devID + `","device_secret":"` + devSecret + `","server_time":1797388697}}`))
		case "/api/v1/rankings":
			cap.mu.Lock()
			cap.requests++
			cap.mu.Unlock()
			if r.Header.Get("X-JD-Device") != devID || r.Header.Get("jdSignature") != "" {
				cap.fail(w, "业务请求应只带 v2 头: "+r.Header.Get("X-JD-Device"))
				return
			}
			if _, ok := cap.verify(r, devSecret, devID); !ok {
				cap.fail(w, "业务签名错误")
				return
			}
			if r.Header.Get("Authorization") != "" {
				cap.fail(w, "没配 token 时不该带 authorization")
				return
			}
			_, _ = w.Write([]byte(`{"success":1,"data":{"movies":[{"id":"x","number":"ABF-387"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var saved [][2]string
	c, err := New(Options{
		APIBase: srv.URL + "/api", Retries: 1,
		OnDeviceRegistered: func(id, secret string) { saved = append(saved, [2]string{id, secret}) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := 0; i < 2; i++ {
		movies, err := c.Hot(context.Background(), "daily", "1")
		if err != nil {
			t.Fatalf("Hot #%d: %v（lastErr=%s）", i+1, err, cap.lastErr)
		}
		if len(movies) != 1 || movies[0].Number != "ABF-387" {
			t.Fatalf("解析结果不对：%+v", movies)
		}
	}
	if cap.registrations != 1 {
		t.Errorf("同一客户端只应登记一次，实际 %d", cap.registrations)
	}
	if cap.requests != 2 {
		t.Errorf("业务请求应为 2 次，实际 %d", cap.requests)
	}
	if len(saved) != 1 || saved[0] != [2]string{devID, devSecret} {
		t.Errorf("OnDeviceRegistered 回调不对: %v", saved)
	}
	if id, secret := c.DeviceCredentials(); id != devID || secret != devSecret {
		t.Errorf("DeviceCredentials = %q/%q", id, secret)
	}
	if len(cap.nonces) != 3 || cap.nonces[0] == cap.nonces[1] || cap.nonces[1] == cap.nonces[2] {
		t.Errorf("nonce 每次请求都必须不同: %v", cap.nonces)
	}
}

// TestV2DeviceExpiredTriggersReregistration 钉住 DeviceExpired → 重新登记 → 用新凭据重签重试。
func TestV2DeviceExpiredTriggersReregistration(t *testing.T) {
	cap := &v2Capture{t: t}
	type pair struct{ id, secret string }
	// 初始带的是 dev-1（服务端判过期），所以第一次登记应当发下新设备 dev-2。
	pairs := []pair{{"dev-2", "secret-2"}}
	byID := map[string]string{"dev-1": "secret-1", "dev-2": "secret-2"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/devices":
			cap.mu.Lock()
			n := cap.registrations
			cap.registrations++
			cap.mu.Unlock()
			if n >= len(pairs) {
				cap.fail(w, "登记次数超出预期")
				return
			}
			if _, ok := cap.verify(r, v2AppHMACKey, v2AppKeyID); !ok {
				cap.fail(w, "登记签名错误")
				return
			}
			p := pairs[n]
			_, _ = w.Write([]byte(`{"success":1,"data":{"device_id":"` + p.id + `","device_secret":"` + p.secret + `"}}`))
		case "/api/v1/rankings":
			id := r.Header.Get("X-JD-Device")
			secret, ok := byID[id]
			if !ok {
				cap.fail(w, "未知设备 "+id)
				return
			}
			if _, ok := cap.verify(r, secret, id); !ok {
				cap.fail(w, "签名错误")
				return
			}
			if id == "dev-1" {
				_, _ = w.Write([]byte(`{"success":0,"action":"DeviceExpired","message":"設備已過期"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":1,"data":{"movies":[{"id":"m2","number":"SSIS-002"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var saved [][2]string
	c, err := New(Options{
		APIBase: srv.URL + "/api", Retries: 1, DeviceID: "dev-1", DeviceSecret: "secret-1",
		OnDeviceRegistered: func(id, secret string) { saved = append(saved, [2]string{id, secret}) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	movies, err := c.Hot(context.Background(), "daily", "1")
	if err != nil {
		t.Fatalf("设备过期后应当重新登记并重试成功: %v（lastErr=%s）", err, cap.lastErr)
	}
	if len(movies) != 1 || movies[0].Number != "SSIS-002" {
		t.Fatalf("应当拿到重试后的结果: %+v", movies)
	}
	if cap.registrations != 1 {
		t.Errorf("应当只重新登记一次，实际 %d", cap.registrations)
	}
	if len(saved) != 1 || saved[0] != [2]string{"dev-2", "secret-2"} {
		t.Errorf("新设备凭据应回调上层保存: %v", saved)
	}
	if id, _ := c.DeviceCredentials(); id != "dev-2" {
		t.Errorf("客户端应换用新设备，got %q", id)
	}
}

// TestFetchLoginCaptchaAndLogin 钉住两步图形验证码登录：
//
//	POST /v1/auth/captcha（匿名、签名）→ captcha_key + base64 GIF + expires_in
//	POST /v1/sessions（匿名、urlencoded body、body 哈希进签名）→ token
func TestFetchLoginCaptchaAndLogin(t *testing.T) {
	cap := &v2Capture{t: t}
	const devID, devSecret = "dev-abc", "secret-xyz"
	const gifB64 = "R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw=="
	var gotForm url.Values
	var gotSessions int
	var wrong = false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/captcha":
			if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
				cap.fail(w, "取验证码应为匿名 POST，参数不进 query")
				return
			}
			body, ok := cap.verify(r, devSecret, devID)
			if !ok || len(body) != 0 {
				cap.fail(w, "取验证码签名错误或带了 body")
				return
			}
			_, _ = w.Write([]byte(`{"success":1,"data":{"captcha_type":"image","captcha_key":"key-123","image":"` + gifB64 + `","expires_in":300}}`))
		case "/api/v1/sessions":
			gotSessions++
			if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
				cap.fail(w, "登录应为匿名 POST，表单进 body")
				return
			}
			if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
				cap.fail(w, "登录 Content-Type 不对: "+ct)
				return
			}
			body, ok := cap.verify(r, devSecret, devID)
			if !ok {
				cap.fail(w, "登录签名错误")
				return
			}
			form, err := url.ParseQuery(string(body))
			if err != nil {
				cap.fail(w, "登录 body 不是合法表单")
				return
			}
			gotForm = form
			if wrong {
				_, _ = w.Write([]byte(`{"success":0,"action":"InvalidCaptcha","message":"驗證碼錯誤"}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":1,"data":{"token":"tok-abc.def.ghi"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(Options{APIBase: srv.URL + "/api", Retries: 1, DeviceID: devID, DeviceSecret: devSecret})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	lc, err := c.FetchLoginCaptcha(ctx)
	if err != nil {
		t.Fatalf("FetchLoginCaptcha: %v（lastErr=%s）", err, cap.lastErr)
	}
	if lc.Type != "image" || lc.Key != "key-123" || lc.ExpiresIn.String() != "5m0s" {
		t.Fatalf("captcha 字段不对: type=%q key=%q ttl=%v", lc.Type, lc.Key, lc.ExpiresIn)
	}
	if want, _ := base64.StdEncoding.DecodeString(gifB64); string(lc.Image) != string(want) {
		t.Fatalf("验证码图片解码不对: %q", lc.Image)
	}

	// 缺验证码时本地直接拒，不发请求。
	if _, err := c.LoginWithCaptcha(ctx, "u@example.com", "pw", "key-123", "   "); err == nil {
		t.Fatal("空验证码应当报错")
	}

	token, err := c.LoginWithCaptcha(ctx, " desstgdesstg@163.com ", "pw-open", "key-123", " AB12 ")
	if err != nil {
		t.Fatalf("LoginWithCaptcha: %v（lastErr=%s）", err, cap.lastErr)
	}
	if token != "tok-abc.def.ghi" || c.Token() != token {
		t.Fatalf("token 不对: %q / c.Token=%q", token, c.Token())
	}
	want := map[string]string{
		"username": "desstgdesstg@163.com", "password": "pw-open",
		"captcha_key": "key-123", "captcha": "ab12",
		"platform": "android", "system_version": "12", "app_channel": "official",
		"app_version": "official", "app_version_number": "1.9.44",
		"device_name": "ALT-AL10", "device_model": "Huawei/ALT-AL10",
	}
	for k, v := range want {
		if gotForm.Get(k) != v {
			t.Errorf("表单 %s = %q, want %q", k, gotForm.Get(k), v)
		}
	}
	if u := gotForm.Get("device_uuid"); len(u) != 36 || strings.Count(u, "-") != 4 {
		t.Errorf("device_uuid 应为随机 v4 UUID，got %q", u)
	}

	// 验证码错误：上游的 message/action 原样带出，且不更新 token。
	wrong = true
	_, err = c.LoginWithCaptcha(ctx, "desstgdesstg@163.com", "pw-open", "key-456", "zzzz")
	var ae *APIError
	if err == nil || !strings.Contains(err.Error(), "驗證碼錯誤") {
		t.Fatalf("验证码错误应返回上游文案，got %v", err)
	}
	if jsonErr, ok := err.(*APIError); ok {
		ae = jsonErr
	}
	if ae == nil || ae.Action != "InvalidCaptcha" {
		t.Errorf("action 应保留: %+v", err)
	}
	if c.Token() != token {
		t.Errorf("登录失败不该改掉已有 token，got %q", c.Token())
	}
	if gotSessions != 2 {
		t.Errorf("应提交两次登录（成功+失败），实际 %d", gotSessions)
	}
}
