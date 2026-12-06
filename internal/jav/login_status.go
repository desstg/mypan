package jav

import (
	"context"
	"strings"
	"time"

	"litepan/internal/domain"
	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// 登录状态取值（jav_login_status）。
//
// 为什么要有这么多档：老实现只有 ok / error 两种，而设置页把「有没有 token」
// 当成「登没登进去」显示 —— 于是 token 被上游作废之后，页面照旧写着「正常」，
// 功能却一条数据都出不来。用户的反馈原话是「客户都不知道是有没有登入，
// 或者账号封了」。所以状态必须能表达**四种不同的下一步动作**：
//
//	ok          能用
//	unverified  存下来了，但这次没验成（网络/节点问题）→ 去点「测试连接」
//	invalid     token 失效 → 重新登录 / 换个 token
//	banned      账号被封 → 换账号（重新登录没用）
//	error       账号密码登录失败（密码错、参数错）→ 改密码
const (
	LoginStatusUnknown    = "unknown"
	LoginStatusOK         = "ok"
	LoginStatusUnverified = "unverified"
	LoginStatusInvalid    = "invalid"
	LoginStatusBanned     = "banned"
	LoginStatusError      = "error"
)

// LoginStatusLabel 把状态翻成一句人话。前端也有一份（要跟着改），
// 但 API/日志/通知里同样需要 —— 所以放在这里。
func LoginStatusLabel(status string) string {
	switch status {
	case LoginStatusOK:
		return "登录有效"
	case LoginStatusUnverified:
		return "未验证"
	case LoginStatusInvalid:
		return "登录已失效"
	case LoginStatusBanned:
		return "账号已被封禁"
	case LoginStatusError:
		return "登录失败"
	default:
		return "未登录"
	}
}

// TokenLoginResult 是「用 token 登录」的结论。
type TokenLoginResult struct {
	// OK 表示 token 已经写进设置（哪怕只是「未验证」地写进去）。
	OK bool `json:"ok"`
	// Verified 表示这次真的拿它打通了一次需要登录的接口。
	Verified bool `json:"verified"`
	// Masked 是打码后的 token，供界面确认「存的是哪一串」。
	Masked string `json:"masked"`
	// Username 是从 token 里读出来的账号名（读不出来则为空）。
	Username string `json:"username,omitempty"`
	// UserID 同上。
	UserID int64 `json:"user_id,omitempty"`
	// Message 是给人看的补充说明（验活失败的原因等）。
	Message string `json:"message,omitempty"`
	// LatencyMS 是那次验活请求的耗时，网络问题时靠它看出来是慢还是错。
	LatencyMS int64 `json:"latency_ms"`
	// Status 是落库后的登录状态。
	Status string `json:"status"`
}

// LoginWithToken 校验并落库一个手工粘贴的 token。
//
// 这是**第二种登录方式**：不走账号密码，直接把 App/浏览器里那串
// `authorization: Bearer` 的值贴进来。之所以需要它：账号被上游风控封掉之后
// 账号密码这条路直接死掉，而 token 是**独立签发**的 —— 换个账号换串 token
// 就能继续用，不必把密码交出来，也不必重新实现登录流程。
//
// 落库策略（关键）：
//   - 验活通过 → 存，状态 ok；
//   - 验活被上游判定为身份问题 → **不存**，原样把上游那句话报出来。
//     错 token 存进去的后果是整个模块继续坏着，而界面以为已经修好了；
//   - 验活因网络/节点失败 → 存，但状态 unverified。
//     用户填对了地址却连不上代理时，不该让他反复粘贴同一串东西 ——
//     但也不能假装验过了，所以单独一档。
func (s *Service) LoginWithToken(ctx context.Context, token string) (TokenLoginResult, error) {
	if s.settings == nil {
		return TokenLoginResult{}, errNotReady()
	}
	raw := javdb.NormalizeToken(token)
	if raw == "" {
		return TokenLoginResult{}, domain.Errorf(domain.CodeValidation, "请先粘贴 JAVDB token")
	}
	if !javdb.LooksLikeToken(raw) {
		return TokenLoginResult{}, domain.Errorf(domain.CodeValidation,
			"这串不像 JAVDB token（应形如 xxx.yyy.zzz 三段）。在官方 App 里登录后抓到 "+
				"`authorization: Bearer …` 那一行，把 Bearer 后面整段复制过来；"+
				"或者直接用上面的「账号 / 密码」登录换一个。")
	}

	out := TokenLoginResult{Masked: maskSecret(raw)}
	if claims, ok := javdb.ParseTokenClaims(raw); ok {
		out.Username, out.UserID = claims.Username, claims.ID
	}

	client, err := s.javdbClientFor(raw)
	if err != nil {
		return out, upstreamErr(err)
	}

	// 验活就打**唯一一条必须登录**的接口：Top250 第一页第一条。
	// 选它而不是 Hot：Hot 不要 token，拿它验等于什么都没验（这正是老实现
	// 「测试连接永远通过」的原因）。
	start := time.Now()
	_, verr := client.Top250(ctx, "all", "", 1, 1)
	latency := time.Since(start).Milliseconds()
	out.LatencyMS = latency

	patch := map[string]string{
		settings.KeyJavToken:          raw,
		settings.KeyJavLoginCheckedAt: time.Now().Format(time.RFC3339),
		settings.KeyJavLastLoginAt:    time.Now().Format(time.RFC3339),
	}
	if out.Username != "" {
		patch[settings.KeyJavUsername] = out.Username
	}

	if verr != nil {
		if javdb.IsAuthError(verr) {
			// 不落库：错的 token 存下来只会让「设置页说好了、功能还是坏的」
			// 这个毛病换个形式重演一次。
			status := LoginStatusInvalid
			if javdb.IsBanned(verr) {
				status = LoginStatusBanned
			}
			out.Status = status
			out.Message = verr.Error()
			return out, upstreamErr(verr)
		}
		// 网络 / 节点 / 签名这类问题：token 本身没法判定，先存、标「未验证」。
		patch[settings.KeyJavLoginStatus] = LoginStatusUnverified
		patch[settings.KeyJavLoginMessage] = verr.Error()
		if uerr := s.settings.Update(ctx, patch); uerr != nil {
			return out, uerr
		}
		s.resetClientCache()
		s.resetAuthReport()
		out.OK = true
		out.Status = LoginStatusUnverified
		out.Message = "token 已保存，但这次没能验证（" + verr.Error() +
			"）。确认代理/节点之后点「测试连接」再验一次。"
		return out, nil
	}

	patch[settings.KeyJavLoginStatus] = LoginStatusOK
	patch[settings.KeyJavLoginMessage] = ""
	if err := s.settings.Update(ctx, patch); err != nil {
		return out, err
	}
	s.resetClientCache()
	s.resetAuthReport()
	out.OK = true
	out.Verified = true
	out.Status = LoginStatusOK
	return out, nil
}

// noteUpstreamAuthError 是 javdb.Client 的 OnAuthError 回调。
//
// 任何一次上游请求被判定为「没登录 / 被封」时走到这里，把状态落进设置 ——
// 这是「功能坏了而界面还说正常」的**唯一**根治点：状态不再只由登录那一刻决定，
// 而是跟着真实请求走。
func (s *Service) noteUpstreamAuthError(err error) {
	if s.settings == nil || err == nil {
		return
	}
	status := LoginStatusInvalid
	if javdb.IsBanned(err) {
		status = LoginStatusBanned
	}
	s.writeLoginStatus(status, err.Error())
	// 封号重登没用（只会多撞一次上游），其余情况如果有账号密码就自己重登一次。
	if status != LoginStatusBanned {
		s.maybeAutoRelogin()
	}
}

// autoReloginCooldown 是自动重登的最小间隔。
//
// 为什么要冷却：token 失效之后，一页列表就能打出几十个 auth 错（每个请求都报），
// 而每次重登都是**向上游发一次登录请求**。没有冷却的话，那等于拿自己的账号
// 去做高频登录 —— 上游判定「异常采集」正是这么来的（这个账号已经被封过一次）。
const autoReloginCooldown = 5 * time.Minute

// maybeAutoRelogin 在 token 失效后，用库里存的账号密码自动重登一次。
//
// # 为什么需要它
//
// JAVDB 的登录会话是**单一有效**的：别处（手机 App、另一台实例）一登录，
// 本地的 token 立刻作废。实测一次大约一小时就会遇上，而失效后只有 TOP250 与
// 「按实体搜」不能用 —— 用户往往几天后才发现，中间一直对着一个红字状态。
//
// # 为什么只在有账号密码时做
//
// 只贴了 token 的部署没有密码可用，重登无从谈起；而且那种部署如果自动拿
// 空凭据去登，反而会把状态搞得更乱。
//
// 重登成功时 Login() 自己会把状态写成 ok 并重建客户端，这里不用再管。
func (s *Service) maybeAutoRelogin() {
	if !s.claimRelogin() {
		return
	}
	user := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavUsername))
	pass := s.settings.StringAllowEmpty(settings.KeyJavPassword)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := s.Login(ctx, user, pass); err != nil {
			s.logWarn("jav auto relogin failed", "user", user, "err", err)
			return
		}
		s.logInfo("jav auto relogin ok", "user", user)
	}()
}

// claimRelogin 取得「这次可以尝试重登」的许可（受冷却 + 有没有账号密码约束）。
//
// 返回 false 表示不该登：没账号密码、或者刚登过（冷却中）。
func (s *Service) claimRelogin() bool {
	if s.settings == nil {
		return false
	}
	if strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavUsername)) == "" ||
		s.settings.StringAllowEmpty(settings.KeyJavPassword) == "" {
		return false
	}
	s.reloginMu.Lock()
	defer s.reloginMu.Unlock()
	if time.Since(s.reloginAt) < autoReloginCooldown {
		return false
	}
	// **先记账再动手**：登录失败时客户端还会再报一次 auth 错，
	// 记账放在后面就会自己把自己递归进去。
	s.reloginAt = time.Now()
	return true
}

// autoReloginSync 当场重登一次（同步），返回是否成功。
//
// 给「请求当场就需要 token」的分支用：TOP250 在 token 为空时是**本地直接拒**
// （不发出请求、也就不会触发 OnAuthError 回调），异步重登救不了这一次请求 ——
// 只能在这里当场登完再打一次。
func (s *Service) autoReloginSync(ctx context.Context) bool {
	if !s.claimRelogin() {
		return false
	}
	user := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavUsername))
	pass := s.settings.StringAllowEmpty(settings.KeyJavPassword)
	if _, err := s.Login(ctx, user, pass); err != nil {
		s.logWarn("jav auto relogin failed", "user", user, "err", err)
		return false
	}
	s.logInfo("jav auto relogin ok", "user", user)
	return true
}

// noteUpstreamAuthOK 在「需要 token 的接口成功」时把状态翻回 ok。
//
// 与上面那个成对存在：token 换了 / 账号解封了，界面得能自己好回去，
// 不能让用户再去点一次登录才知道。
func (s *Service) noteUpstreamAuthOK() {
	if s.settings == nil {
		return
	}
	// 只在「当前状态是坏的」时才写，避免每次请求都摸一次库。
	if cur := s.settings.StringAllowEmpty(settings.KeyJavLoginStatus); cur == LoginStatusOK {
		return
	}
	s.writeLoginStatus(LoginStatusOK, "")
}

// writeLoginStatus 写状态并去重。
//
// 去重是必须的：token 失效之后，后台订阅检查 + 用户刷新会在一分钟内打出几十次
// auth 错，每次都写库既没必要也会把设置表的写锁占住。**只有状态真的变了才写**，
// 所以稳态下这条路径的代价是零。
//
// 同步写而不是异步：写库只在「状态变化」那一次发生，而同步写让
// 「上游报错 → 界面显示失效」之间没有时间窗（异步实现里，用户可能正好
// 在那一瞬间刷新页面，看到的还是旧状态）。
func (s *Service) writeLoginStatus(status, message string) {
	key := status + "|" + message
	s.authMu.Lock()
	if s.lastAuthReport == key {
		s.authMu.Unlock()
		return
	}
	s.lastAuthReport = key
	s.authMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.settings.UpdateSilent(ctx, map[string]string{
		settings.KeyJavLoginStatus:    status,
		settings.KeyJavLoginMessage:   message,
		settings.KeyJavLoginCheckedAt: time.Now().Format(time.RFC3339),
	})
}

// resetAuthReport 清掉去重记号（登录成功后调用）。
func (s *Service) resetAuthReport() {
	s.authMu.Lock()
	s.lastAuthReport = ""
	s.authMu.Unlock()
}

// resetClientCache 让下一次取客户端时按新的设置重建。
func (s *Service) resetClientCache() {
	s.clientMu.Lock()
	s.dbClient, s.dbKey = nil, ""
	s.clientMu.Unlock()
}

// loginStatusOf 归一化库里的状态串：历史库里有 ""、有 "ok"、有 "error"。
func loginStatusOf(raw string, hasToken bool) string {
	switch strings.TrimSpace(raw) {
	case LoginStatusOK, LoginStatusUnverified, LoginStatusInvalid, LoginStatusBanned, LoginStatusError:
		return strings.TrimSpace(raw)
	}
	if hasToken {
		// 老库：有 token 但状态是空的 → 只能说「已配置」，不许显示成正常。
		return LoginStatusUnverified
	}
	return LoginStatusUnknown
}
