package jav

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"litepan/internal/domain"
	"litepan/internal/jav/javdb"
	"litepan/internal/settings"
)

// Node 是一个 JAVDB API 镜像节点。
type Node struct {
	Name string `json:"name"`
	Base string `json:"base"`
}

// ConfigView 是「番号相关设置」要读的全部配置。
type ConfigView struct {
	// Enabled 控制「番号」分组要不要出现在订阅页的 Tab 栏里。
	Enabled bool `json:"enabled"`

	// —— 认证 ——
	//
	// 密码与 token **从不回传**，只报「配没配过」。回传了就会有一个必然发生的
	// 事故：前端把掩码当成用户改动回写，一保存就把字面量 ****** 写进库 ——
	// 与 settings/registry.go 的 secretSpec 那段警告是同一件事。
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
	HasToken    bool   `json:"has_token"`
	// LoginStatus 是**真实**的登录状态，取值见 login_status.go：
	// ok / unverified / invalid / banned / error / unknown。
	//
	// 它不再只由「登录成功那一刻」决定：之后任何一次请求被上游拒绝（token 被作废、
	// 账号被封）都会把它改掉。用 has_token 当状态判据是上一版的老毛病 ——
	// 「有 token」和「token 还能用」是两件事。
	LoginStatus string `json:"login_status"`
	// LoginStatusText 是上面那个状态的中文说法，供界面直接显示。
	LoginStatusText string `json:"login_status_text"`
	// LoginMessage 是上游原话（如「帳號已被禁用：…」），不是空话术。
	LoginMessage string `json:"login_message"`
	LastLoginAt  string `json:"last_login_at"`
	// LoginCheckedAt 是最近一次**真实校验**的时刻（成功或失败都会刷新）。
	LoginCheckedAt string `json:"login_checked_at"`

	// —— 网络 ——
	APIBase    string `json:"api_base"`
	APINodes   []Node `json:"api_nodes"`
	JavbusBase string `json:"javbus_base"`
	// SiteBase 是 JAVDB **官网**的地址（与 api_base 是两个域名）。
	//
	// 只有「清单里的影片」与「演员/系列/片商/导演的作品」这两档用得上 ——
	// 它们都得抓官网 HTML（上游 API 没有「按 id 取作品」的接口）。
	// 空串表示用内置默认（镜像域名 javdb580.com）。
	SiteBase string `json:"site_base"`
	// —— LTX 资源库（详情页「LTX 链接」那一档）——
	//
	// 它不提供账号密码登录，用的是**同步码**（sync code）：站点发的一串凭据，
	// 用来认「是不是同一个浏览器」。所以这里只有地址 + 「有没有配过同步码」，
	// 同步码本身**从不回传**（与 password/token 同样的处理）。
	//
	// LTXReady 表示「trawl 配没配」—— 没配的话这一档整体不可用，
	// 界面上要能直白地告诉用户原因，而不是让他对着空列表猜。
	LTXBase     string `json:"ltx_base"`
	LTXHasCode  bool   `json:"ltx_has_sync_code"`
	LTXTrawlURL string `json:"ltx_trawl_url"`
	LTXReady    bool   `json:"ltx_ready"`
	UseProxy    bool   `json:"use_proxy"`
	// ProxyReady 是「用户自己配了代理并且开着」，仅供界面回显开关状态。
	ProxyReady bool `json:"proxy_ready"`
	// EffectiveProxy 是**实际会走的那条路**，用来消除一个必然会出现的困惑：
	// 用户没在 LitePan 里配代理，抓取却通了 —— 因为没配时会跟随系统环境变量
	// （HTTP_PROXY / HTTPS_PROXY）。不显示出来的话，他既不知道现在经过了什么，
	// 也不知道关掉环境变量会怎样。
	EffectiveProxy string `json:"effective_proxy"`
	MinIntervalMS  int    `json:"min_interval_ms"`
	RequestGapMS   int    `json:"request_gap_ms"`
	TimeoutSec     int    `json:"timeout_sec"`
	Retry          int    `json:"retry"`

	// —— 订阅调度（两组，互不相干）——
	SubCheckEnabled     bool     `json:"sub_check_enabled"`
	SubDailyTimes       []string `json:"sub_daily_times"`
	SubCheckIntervalMin int      `json:"sub_check_interval_min"`
	SubSyncEnabled      bool     `json:"sub_sync_enabled"`
	SubSyncTimes        []string `json:"sub_sync_times"`
	SubPushBatch        int      `json:"sub_push_batch"`
	SubConcurrency      int      `json:"sub_concurrency"`
	SubRetryEnabled     bool     `json:"sub_retry_enabled"`
	SubIntervalMinSec   int      `json:"sub_interval_min_sec"`
	SubIntervalMaxSec   int      `json:"sub_interval_max_sec"`
	SubTimeoutSec       int      `json:"sub_timeout_sec"`

	// SidecarEnabled 控制推送成功后要不要在资源所在目录写 `<番号>.json`
	// （元数据侧车，见 sidecar.go）。默认开。
	SidecarEnabled bool `json:"sidecar_enabled"`

	// SidecarSyncEnabled 控制后台要不要把库里**已经有的**元数据回写进本地那份侧车
	// （见 loops.go 的 sidecarSyncLoop）。默认开。
	//
	// 与 SidecarEnabled 是两个问题：那个是「推送时写不写」，这个是
	// 「推送之后，库里补齐的演员/导演/时长要不要补回那份侧车」。
	SidecarSyncEnabled bool `json:"sidecar_sync_enabled"`

	// DetailBackfillEnabled 控制后台要不要给**从没抓过详情**的影片补详情
	// （见 loops.go 的 detailBackfillLoop）。默认**关** —— 它是全模块唯一一条会
	// 持续几小时占用上游通道的长活（实测真库 12813 部 × 1.8 秒 ≈ 6.4 小时）。
	DetailBackfillEnabled bool `json:"detail_backfill_enabled"`
	// DetailBackfillBudgetMin 是每轮的时间预算（分钟）。到点收手，剩下的留给下一轮。
	DetailBackfillBudgetMin int `json:"detail_backfill_budget_min"`
	// ImageGapMS 是**图片**那条通道的间隔（见 settings.KeyJavImageGapMS 的说明）。
	ImageGapMS int `json:"image_gap_ms"`

	// —— 番号海报水印（见 internal/jav/emby/watermark.go）——
	//
	// WatermarkEnabled 只管**自动**那条路（重刮 / 扫描生成海报）贴不贴，默认关；
	// 编辑页手动裁剪时贴不贴由那一页上的勾选决定，与它无关。
	//
	// Scale / Margin 是百分数（18 = 水印宽占海报宽的 18%；6 = 边距占水印宽的 6%），
	// 两条路都用 —— 它们是"自己的偏好"，不是"这条路的开关"。
	WatermarkEnabled bool `json:"watermark_enabled"`
	WatermarkScale   int  `json:"watermark_scale"`
	WatermarkMargin  int  `json:"watermark_margin"`

	// —— 推送默认目标 ——
	DefaultAccountID    int64  `json:"default_account_id"`
	DefaultParentID     string `json:"default_parent_id"`
	DefaultDisplayPath  string `json:"default_display_path"`
	DefaultPushProvider string `json:"default_push_provider"`

	// —— 媒体库同步 ——
	LibrarySyncEnabled bool `json:"library_sync_enabled"`
	// LibraryTimes 是「每天这些时刻刷新」的时间点列表（HH:MM，已排序）。
	//
	// **优先于 LibraryCron**：非空就按它触发，cron 只作老配置的兼容保留。
	// 换成时间点是因为 cron 那五个字段要求用户自己会写 —— 设置页上真正被用到的
	// 只有「每天几点」，而一句 `0 */6 * * *` 既读不出含义，也表达不了
	// 「04:00 / 09:00 / 12:00」这种不均匀的一天多次。订阅那两组调度早就是这个形态了。
	LibraryTimes       []string `json:"library_times"`
	LibraryCron        string   `json:"library_cron"`
	LibraryNextRunAt   string   `json:"library_next_run_at"`
	LibraryLastRunAt   string   `json:"library_last_run_at"`
	LibrarySyncStatus  string   `json:"library_sync_status"`
	LibrarySyncMessage string   `json:"library_sync_message"`
}

// ConfigInput 是写配置的入参。
//
// 密码/token 用「空串 = 不修改」：它们从不回传，前端也就无从「原样回写」，
// 只能靠留空表达「保持原样」。
type ConfigInput struct {
	Enabled bool `json:"enabled"`

	Username string `json:"username"`
	Password string `json:"password"`
	Token    string `json:"token"`

	APIBase    string `json:"api_base"`
	JavbusBase string `json:"javbus_base"`
	SiteBase   string `json:"site_base"`
	// LTXBase / LTXSyncCode / LTXTrawlURL 是 LTX 资源库那一档。
	// LTXSyncCode 空串 = 不修改（与 password/token 同一约定）。
	LTXBase       string `json:"ltx_base"`
	LTXSyncCode   string `json:"ltx_sync_code"`
	LTXTrawlURL   string `json:"ltx_trawl_url"`
	UseProxy      bool   `json:"use_proxy"`
	MinIntervalMS *int   `json:"min_interval_ms"`
	RequestGapMS  *int   `json:"request_gap_ms"`
	TimeoutSec    *int   `json:"timeout_sec"`
	Retry         *int   `json:"retry"`

	SubCheckEnabled     *bool    `json:"sub_check_enabled"`
	SubDailyTimes       []string `json:"sub_daily_times"`
	SubCheckIntervalMin *int     `json:"sub_check_interval_min"`
	SubSyncEnabled      *bool    `json:"sub_sync_enabled"`
	SubSyncTimes        []string `json:"sub_sync_times"`
	SubPushBatch        *int     `json:"sub_push_batch"`
	SubConcurrency      *int     `json:"sub_concurrency"`
	SubRetryEnabled     *bool    `json:"sub_retry_enabled"`
	SubIntervalMinSec   *int     `json:"sub_interval_min_sec"`
	SubIntervalMaxSec   *int     `json:"sub_interval_max_sec"`
	SubTimeoutSec       *int     `json:"sub_timeout_sec"`

	SidecarEnabled     *bool `json:"sidecar_enabled"`
	SidecarSyncEnabled *bool `json:"sidecar_sync_enabled"`

	DetailBackfillEnabled   *bool `json:"detail_backfill_enabled"`
	DetailBackfillBudgetMin *int  `json:"detail_backfill_budget_min"`
	ImageGapMS              *int  `json:"image_gap_ms"`

	WatermarkEnabled *bool `json:"watermark_enabled"`
	WatermarkScale   *int  `json:"watermark_scale"`
	WatermarkMargin  *int  `json:"watermark_margin"`

	DefaultAccountID    *int64 `json:"default_account_id"`
	DefaultParentID     string `json:"default_parent_id"`
	DefaultDisplayPath  string `json:"default_display_path"`
	DefaultPushProvider string `json:"default_push_provider"`

	LibrarySyncEnabled *bool    `json:"library_sync_enabled"`
	LibraryTimes       []string `json:"library_times"`
	LibraryCron        string   `json:"library_cron"`
}

// ConnectionResult 是一次探活的结论。
type ConnectionResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
	// Detail 放「连上了谁」这类补充信息（媒体服务器的 ServerName、
	// JAVDB 的 token 有效期之类），没内容时为空。
	Detail string `json:"detail,omitempty"`
}

// TestConnectionResult 是 JAVDB + JAVBUS 的探活结论。
type TestConnectionResult struct {
	Javdb  ConnectionResult `json:"javdb"`
	Javbus ConnectionResult `json:"javbus"`
	// LoggedIn 表示这次探活是否顺带完成了登录（配了账号密码但没 token 时）。
	LoggedIn bool `json:"logged_in"`
}

// ————————————————————— 读 —————————————————————

// ConfigView 汇总配置。
func (s *Service) Config(ctx context.Context) (ConfigView, error) {
	if s.settings == nil {
		return ConfigView{}, errNotReady()
	}

	// 状态要**归一化**再用：历史库里存的是 ""/"ok"/"error" 三种，
	// 而「有没有 token」不等于「能不能用」—— 老实现把前者当后者显示，
	// 于是 token 失效之后界面照旧写着「正常」。
	hasToken := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavToken)) != ""
	status := loginStatusOf(s.settings.StringAllowEmpty(settings.KeyJavLoginStatus), hasToken)
	loginMessage := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLoginMessage))
	if !hasToken && status == LoginStatusInvalid {
		// 没有 token 却说「登录已失效」是自相矛盾的（失效的是谁？）。
		// 这一档只在「清掉 token 之后、状态还留着上次的 invalid」时出现 ——
		// 界面该说「未登录」，用户才知道下一步是去登。
		// 上游那句「請登錄帳號」也要一起收掉：状态已经是「未登录」，
		// 再挂一句错误文案只会让人以为哪里坏了。
		status = LoginStatusUnknown
		loginMessage = ""
	}

	view := ConfigView{
		Enabled:         s.Enabled(),
		Username:        strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavUsername)),
		HasPassword:     strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavPassword)) != "",
		HasToken:        hasToken,
		LoginStatus:     status,
		LoginMessage:    loginMessage,
		LoginStatusText: LoginStatusLabel(status),
		LastLoginAt:     s.settings.StringAllowEmpty(settings.KeyJavLastLoginAt),
		LoginCheckedAt:  s.settings.StringAllowEmpty(settings.KeyJavLoginCheckedAt),

		APIBase:     strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavAPIBase)),
		APINodes:    s.apiNodes(),
		JavbusBase:  strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavJavbusBase)),
		SiteBase:    strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavSiteBase)),
		LTXBase:     strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLTXBase)),
		LTXHasCode:  strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLTXSyncCode)) != "",
		LTXTrawlURL: strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLTXTrawlURL)),
		// 这一档要过 Cloudflare + Turnstile，没有 FlareSolverr 就取不到数据。
		// 界面据此决定要不要显示「先去配 FlareSolverr」的提示。
		LTXReady:       strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLTXTrawlURL)) != "",
		UseProxy:       s.settings.Bool(settings.KeyJavUseProxy),
		ProxyReady:     s.useProxy(),
		EffectiveProxy: s.effectiveProxyLabel(),
		MinIntervalMS:  s.settings.Int(settings.KeyJavMinIntervalMS),
		RequestGapMS:   s.settings.Int(settings.KeyJavRequestGapMS),
		TimeoutSec:     s.settings.Int(settings.KeyJavTimeoutSec),
		Retry:          s.settings.Int(settings.KeyJavRetry),

		SubCheckEnabled:     s.settings.Bool(settings.KeyJavSubCheckEnabled),
		SubDailyTimes:       s.stringList(settings.KeyJavSubDailyTimes),
		SubCheckIntervalMin: s.settings.Int(settings.KeyJavSubCheckIntervalMin),
		SubSyncEnabled:      s.settings.Bool(settings.KeyJavSubSyncEnabled),
		SubSyncTimes:        s.stringList(settings.KeyJavSubSyncTimes),
		SubPushBatch:        s.settings.Int(settings.KeyJavSubPushBatch),
		SubConcurrency:      s.settings.Int(settings.KeyJavSubConcurrency),
		SubRetryEnabled:     s.settings.Bool(settings.KeyJavSubRetryEnabled),
		SubIntervalMinSec:   s.settings.Int(settings.KeyJavSubIntervalMinSec),
		SubIntervalMaxSec:   s.settings.Int(settings.KeyJavSubIntervalMaxSec),
		SubTimeoutSec:       s.settings.Int(settings.KeyJavSubTimeoutSec),

		SidecarEnabled:     s.sidecarEnabled(),
		SidecarSyncEnabled: s.sidecarSyncEnabled(),

		DetailBackfillEnabled:   s.settings.Bool(settings.KeyJavDetailBackfillEnabled),
		DetailBackfillBudgetMin: s.settings.Int(settings.KeyJavDetailBackfillBudgetMin),
		ImageGapMS:              s.settings.Int(settings.KeyJavImageGapMS),

		WatermarkEnabled: s.WatermarkEnabled(),
		WatermarkScale:   s.WatermarkScalePercent(),
		WatermarkMargin:  s.WatermarkMarginPercent(),

		DefaultParentID:     strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavDefaultParentID)),
		DefaultDisplayPath:  strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavDefaultPath)),
		DefaultPushProvider: strings.TrimSpace(s.settings.String(settings.KeyJavDefaultPushProvider)),

		LibrarySyncEnabled: s.settings.Bool(settings.KeyJavLibrarySyncEnabled),
		LibraryTimes:       s.stringList(settings.KeyJavLibraryTimes),
		LibraryCron:        strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLibraryCron)),
		LibraryLastRunAt:   s.settings.StringAllowEmpty(settings.KeyJavLibraryLastRunAt),
		LibrarySyncStatus:  strings.TrimSpace(s.settings.String(settings.KeyJavLibrarySyncStatus)),
		LibrarySyncMessage: strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavLibrarySyncMessage)),
	}

	if raw := strings.TrimSpace(s.settings.String(settings.KeyJavDefaultAccountID)); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			view.DefaultAccountID = v
		}
	}

	view.LibraryNextRunAt = nextRunAt(view.LibraryTimes, view.LibraryCron)
	_ = ctx
	return view, nil
}

// apiNodes 解析设置的节点列表。解析不出来时回落到内置的三个官方镜像。
func (s *Service) apiNodes() []Node {
	raw := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavAPINodes))
	if raw != "" {
		var nodes []Node
		if err := json.Unmarshal([]byte(raw), &nodes); err == nil && len(nodes) > 0 {
			return nodes
		}
	}
	// 设置被清空或写坏时回落内置值：节点列表是「域名被墙时唯一的自救入口」，
	// 让它变成一个空下拉框等于把唯一的出路堵上。
	return defaultAPINodes()
}

// defaultAPINodes 是三个官方镜像，与源码 config.py 的 API_NODES 一致。
func defaultAPINodes() []Node {
	return []Node{
		{Name: "jdforrepam.com", Base: "https://jdforrepam.com/api"},
		{Name: "apidd.spthgb.com", Base: "https://apidd.spthgb.com/api"},
		{Name: "apidd.czssdgz.com", Base: "https://apidd.czssdgz.com/api"},
	}
}

// stringList 读一个 JSON 字符串数组设置。
func (s *Service) stringList(key string) []string {
	raw := strings.TrimSpace(s.settings.StringAllowEmpty(key))
	if raw == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
}

// nextRunAt 算「下次触发」，算不出来返回空串。
//
// 优先看时间点列表（`times`），没有时才退回 cron —— 两者的优先级与
// libraryPollerLoop 里的判断必须**完全一致**，否则界面显示的下次触发
// 会和实际调度对不上。
//
// 返回空串而非报错：表达式写坏不该让整个配置页打不开，
// 前端把它显示成「没有可触发的时间」就够了。
func nextRunAt(times []string, expr string) string {
	if next, ok := nextDailyTime(times, time.Now()); ok {
		return next.Format(time.RFC3339)
	}
	spec, ok := parseCron(expr)
	if !ok {
		return ""
	}
	next, ok := spec.Next(time.Now())
	if !ok {
		return ""
	}
	return next.Format(time.RFC3339)
}

// nextDailyTime 在「每天这些时刻」里找 after 之后最先到的那个。
//
// 同一天按 HH:MM 字符串比大小即可（定长零填充，字典序就是时间序），
// 全都已过就落到明天的第一个。
func nextDailyTime(times []string, after time.Time) (time.Time, bool) {
	var first time.Time
	found := false
	for _, raw := range times {
		h, m, ok := parseClock(raw)
		if !ok {
			continue
		}
		t := time.Date(after.Year(), after.Month(), after.Day(), h, m, 0, 0, after.Location())
		if !t.After(after) {
			t = t.AddDate(0, 0, 1)
		}
		if !found || t.Before(first) {
			first, found = t, true
		}
	}
	return first, found
}

// parseClock 解析 HH:MM。与前端 time 输入框的口径一致（允许 8:05 这种不补零的写法）。
func parseClock(raw string) (int, int, bool) {
	hh, mm, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(hh))
	m, err2 := strconv.Atoi(strings.TrimSpace(mm))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

// ————————————————————— 写 —————————————————————

// UpdateConfig 写配置。
func (s *Service) UpdateConfig(ctx context.Context, in ConfigInput) error {
	if s.settings == nil {
		return errNotReady()
	}

	// 推送通道是 select 类型，空串不在可选值里，写进去会被设置层拒掉。
	// 空 = 「没指定」，回落成 auto 才是它该有的意思。
	pushProvider := strings.TrimSpace(in.DefaultPushProvider)
	if pushProvider == "" {
		pushProvider = "auto"
	}

	patch := map[string]string{
		settings.KeyJavEnabled:             boolString(in.Enabled),
		settings.KeyJavAPIBase:             strings.TrimSpace(in.APIBase),
		settings.KeyJavJavbusBase:          strings.TrimSpace(in.JavbusBase),
		settings.KeyJavSiteBase:            strings.TrimSpace(in.SiteBase),
		settings.KeyJavLTXBase:             strings.TrimSpace(in.LTXBase),
		settings.KeyJavLTXTrawlURL:         strings.TrimSpace(in.LTXTrawlURL),
		settings.KeyJavUseProxy:            boolString(in.UseProxy),
		settings.KeyJavDefaultParentID:     strings.TrimSpace(in.DefaultParentID),
		settings.KeyJavDefaultPath:         strings.TrimSpace(in.DefaultDisplayPath),
		settings.KeyJavDefaultPushProvider: pushProvider,
		settings.KeyJavUsername:            strings.TrimSpace(in.Username),
	}

	// 凭据留空 = 不修改。空串写进去会静默清掉用户的 token，
	// 而界面上那个输入框本来就是空的（从不回传），用户根本没有「清空」的意图。
	if v := strings.TrimSpace(in.Password); v != "" {
		patch[settings.KeyJavPassword] = v
	}
	if v := strings.TrimSpace(in.Token); v != "" {
		patch[settings.KeyJavToken] = v
	}
	// 同步码同理：它是 LTX 站的登录凭据，界面从不回传，留空 = 保持原样。
	if v := strings.TrimSpace(in.LTXSyncCode); v != "" {
		patch[settings.KeyJavLTXSyncCode] = v
	}

	if in.MinIntervalMS != nil {
		patch[settings.KeyJavMinIntervalMS] = strconv.Itoa(*in.MinIntervalMS)
	}
	if in.RequestGapMS != nil {
		patch[settings.KeyJavRequestGapMS] = strconv.Itoa(*in.RequestGapMS)
	}
	if in.TimeoutSec != nil {
		patch[settings.KeyJavTimeoutSec] = strconv.Itoa(*in.TimeoutSec)
	}
	if in.Retry != nil {
		patch[settings.KeyJavRetry] = strconv.Itoa(*in.Retry)
	}

	if in.SubCheckEnabled != nil {
		patch[settings.KeyJavSubCheckEnabled] = boolString(*in.SubCheckEnabled)
	}
	if in.SubDailyTimes != nil {
		patch[settings.KeyJavSubDailyTimes] = jsonStringList(in.SubDailyTimes)
	}
	if in.SubCheckIntervalMin != nil {
		patch[settings.KeyJavSubCheckIntervalMin] = strconv.Itoa(*in.SubCheckIntervalMin)
	}
	if in.SubSyncEnabled != nil {
		patch[settings.KeyJavSubSyncEnabled] = boolString(*in.SubSyncEnabled)
	}
	if in.SubSyncTimes != nil {
		patch[settings.KeyJavSubSyncTimes] = jsonStringList(in.SubSyncTimes)
	}
	if in.SubPushBatch != nil {
		patch[settings.KeyJavSubPushBatch] = strconv.Itoa(*in.SubPushBatch)
	}
	if in.SubConcurrency != nil {
		patch[settings.KeyJavSubConcurrency] = strconv.Itoa(*in.SubConcurrency)
	}
	if in.SubRetryEnabled != nil {
		patch[settings.KeyJavSubRetryEnabled] = boolString(*in.SubRetryEnabled)
	}
	if in.SubIntervalMinSec != nil {
		patch[settings.KeyJavSubIntervalMinSec] = strconv.Itoa(*in.SubIntervalMinSec)
	}
	if in.SubIntervalMaxSec != nil {
		patch[settings.KeyJavSubIntervalMaxSec] = strconv.Itoa(*in.SubIntervalMaxSec)
	}
	if in.SubTimeoutSec != nil {
		patch[settings.KeyJavSubTimeoutSec] = strconv.Itoa(*in.SubTimeoutSec)
	}
	if in.SidecarEnabled != nil {
		patch[settings.KeyJavSidecarEnabled] = boolString(*in.SidecarEnabled)
	}
	if in.SidecarSyncEnabled != nil {
		patch[settings.KeyJavSidecarSyncEnabled] = boolString(*in.SidecarSyncEnabled)
	}
	if in.DetailBackfillEnabled != nil {
		patch[settings.KeyJavDetailBackfillEnabled] = boolString(*in.DetailBackfillEnabled)
	}
	if in.ImageGapMS != nil {
		patch[settings.KeyJavImageGapMS] = strconv.Itoa(*in.ImageGapMS)
	}
	if in.DetailBackfillBudgetMin != nil {
		patch[settings.KeyJavDetailBackfillBudgetMin] = strconv.Itoa(*in.DetailBackfillBudgetMin)
	}
	if in.WatermarkEnabled != nil {
		patch[settings.KeyJavWatermarkEnabled] = boolString(*in.WatermarkEnabled)
	}
	if in.WatermarkScale != nil {
		patch[settings.KeyJavWatermarkScale] = strconv.Itoa(*in.WatermarkScale)
	}
	if in.WatermarkMargin != nil {
		patch[settings.KeyJavWatermarkMargin] = strconv.Itoa(*in.WatermarkMargin)
	}

	if in.DefaultAccountID != nil {
		patch[settings.KeyJavDefaultAccountID] = strconv.FormatInt(*in.DefaultAccountID, 10)
	}

	if in.LibrarySyncEnabled != nil {
		patch[settings.KeyJavLibrarySyncEnabled] = boolString(*in.LibrarySyncEnabled)
	}
	if in.LibraryTimes != nil {
		// 写入时严格：格式不对当场拒。静默丢掉一个时间点，用户看到的是
		// 「明明设了 12:00，却从来没在那时候刷新过」，而界面上那个胶囊还好端端挂着。
		cleaned, err := normalizeTimes(in.LibraryTimes)
		if err != nil {
			return err
		}
		patch[settings.KeyJavLibraryTimes] = jsonStringList(cleaned)
	}
	if cron := strings.TrimSpace(in.LibraryCron); cron != "" {
		// 写入时严格校验：表达式写坏了就在保存这一刻告诉他，
		// 而不是等调度循环默默什么都不做、几天后才发现没同步过。
		if _, ok := parseCron(cron); !ok {
			return domain.Errorf(domain.CodeValidation,
				"定时刷新计划的 cron 表达式无效：%s（格式：分 时 日 月 星期）", cron)
		}
		patch[settings.KeyJavLibraryCron] = cron
	}

	if err := s.settings.Update(ctx, patch); err != nil {
		return err
	}
	s.clientMu.Lock()
	s.dbClient, s.dbKey = nil, ""
	s.busClient, s.busKey = nil, ""
	s.clientMu.Unlock()
	return nil
}

// ————————————————————— 登录与探活 —————————————————————

// Login 用账号密码换 token 并落库。
func (s *Service) Login(ctx context.Context, username, password string) (string, error) {
	if s.settings == nil {
		return "", errNotReady()
	}
	if strings.TrimSpace(username) == "" {
		username = strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavUsername))
	}
	if strings.TrimSpace(password) == "" {
		password = s.settings.StringAllowEmpty(settings.KeyJavPassword)
	}
	if strings.TrimSpace(username) == "" || password == "" {
		return "", domain.Errorf(domain.CodeValidation, "请先填写 JAVDB 账号与密码")
	}

	client, err := s.javdbClient()
	if err != nil {
		return "", err
	}
	token, err := client.Login(ctx, username, password)
	if err != nil {
		// 登录失败原样带出上游的 message：那里写着「账号或密码错误」这类
		// 用户能直接行动的原因，包一层反而丢信息。
		//
		// **封号要单独一档**：它的下一步动作不是「改密码」而是「换账号」，
		// 混在 error 里用户会一直对着密码框试。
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
		settings.KeyJavUsername:       strings.TrimSpace(username),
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

// Logout 退出登录：清掉 token 与密码，让这台实例立刻回到「匿名」状态。
//
// # 为什么要有这个按钮
//
// 用户的诉求很直接：**不想登了就退出来，少一个被封的理由**。上游是按账号
// 行为判风控的（这个号已经因为「浏览速度远超正常用户」被封过一次），
// 而只要库里还留着 token，后台的订阅检查、磁链补扫、详情补缺就会一直带着
// 登录身份打上游 —— 用户看不到这些请求，也没法从界面上关掉。
//
// 清掉 token 之后：所有请求都不再带 authorization；榜单/搜索/磁链/刮削
// 会自动改走官网 HTML 通道（仍然可用，只是 TOP250 与「按实体搜」不可用）。
//
// 保留 `jav_username`：它不参与任何请求，留着只是让下次登录少打一遍账号。
func (s *Service) Logout(ctx context.Context) error {
	if s.settings == nil {
		return errNotReady()
	}
	if err := s.settings.Update(ctx, map[string]string{
		settings.KeyJavToken:          "",
		settings.KeyJavPassword:       "",
		settings.KeyJavLoginStatus:    LoginStatusUnknown,
		settings.KeyJavLoginMessage:   "",
		settings.KeyJavLoginCheckedAt: time.Now().Format(time.RFC3339),
	}); err != nil {
		return err
	}
	// 客户端缓存里还握着 token，必须重建；去重记号也要清 ——
	// 否则下次登录成功时状态可能因为记号相同而不写库。
	s.resetClientCache()
	s.resetAuthReport()
	return nil
}

// TestConnection 同时探活 JAVDB 与 JAVBUS。
//
// 两边分开报结论：一个通一个不通是很常见的状态（比如 JAVDB 的节点被墙、
// JAVBUS 还活着），合并成一句「连接失败」会让人不知道该修哪一边。
func (s *Service) TestConnection(ctx context.Context) TestConnectionResult {
	var out TestConnectionResult
	s.probeJavdb(ctx, &out)
	s.probeJavbus(ctx, &out)
	return out
}

func (s *Service) probeJavdb(ctx context.Context, out *TestConnectionResult) {
	client, err := s.javdbClient()
	if err != nil {
		out.Javdb = ConnectionResult{Message: err.Error()}
		return
	}

	token := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavToken))
	username := strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavUsername))

	// 配了账号密码但还没 token 时顺手登录一次：这正是用户点「测试连接」
	// 最想确认的事，让他再去找「登录」按钮是多余的。
	if token == "" && username != "" {
		start := time.Now()
		token, err := s.Login(ctx, "", "")
		latency := time.Since(start).Milliseconds()
		if err != nil {
			out.Javdb = ConnectionResult{Message: "登录失败：" + err.Error(), LatencyMS: latency}
			return
		}
		out.LoggedIn = true
		out.Javdb = ConnectionResult{OK: true, Message: "登录成功", LatencyMS: latency,
			Detail: "token " + maskSecret(token)}
		return
	}

	// 有 token 时**必须验 token**，不能再拿日榜探活。
	//
	// 这是「设置页说正常、功能却用不了」的另一半根因：日榜（Hot）不需要登录，
	// 所以 token 早就废了它照样 200 —— 测试连接永远回「连通成功」，
	// 而用户点开 Top250 是一片空白。Top250 是唯一一条必须登录的接口，
	// 拿它验才有意义。
	if token != "" {
		start := time.Now()
		movies, err := client.Top250(ctx, "all", "", 1, 1)
		latency := time.Since(start).Milliseconds()
		if err != nil {
			msg := err.Error()
			// 认证类错误在这里落库：用户点「测试连接」就是在确认「还能不能用」。
			if javdb.IsAuthError(err) {
				status := LoginStatusInvalid
				if javdb.IsBanned(err) {
					status = LoginStatusBanned
				}
				s.writeLoginStatus(status, msg)
				msg = LoginStatusLabel(status) + "：" + msg
			}
			out.Javdb = ConnectionResult{Message: msg, LatencyMS: latency}
			return
		}
		// 验过了：状态翻回正常（这里同步写，探活本来就是个慢操作，
		// 而且用户点这一下就是想要一个确定结论）。
		if err := s.settings.Update(ctx, map[string]string{
			settings.KeyJavLoginStatus:    LoginStatusOK,
			settings.KeyJavLoginMessage:   "",
			settings.KeyJavLoginCheckedAt: time.Now().Format(time.RFC3339),
		}); err != nil {
			out.Javdb = ConnectionResult{Message: err.Error(), LatencyMS: latency}
			return
		}
		s.resetAuthReport()
		out.LoggedIn = true
		detail := "token " + maskSecret(token)
		if len(movies) == 0 {
			detail += "（Top250 返回 0 条，可能是该分类为空）"
		}
		out.Javdb = ConnectionResult{OK: true, Message: "登录有效（Top250 可读）",
			LatencyMS: latency, Detail: detail}
		return
	}

	start := time.Now()
	// 没有 token 时只能探签名与节点：日榜不需要登录、一次请求就回。
	_, err = client.Hot(ctx, "daily", "0")
	latency := time.Since(start).Milliseconds()
	if err != nil {
		out.Javdb = ConnectionResult{Message: err.Error(), LatencyMS: latency}
		return
	}
	out.Javdb = ConnectionResult{OK: true, Message: "连通成功（未登录，Top250 不可用）", LatencyMS: latency}
}

func (s *Service) probeJavbus(ctx context.Context, out *TestConnectionResult) {
	client, err := s.javbusClient()
	if err != nil {
		out.Javbus = ConnectionResult{Message: err.Error()}
		return
	}
	// 拿一个一定有页面的老番号探活。用真实番号而不是首页：
	// 首页能打开但详情页结构变了的情况是存在的，那时只有详情页能暴露问题。
	start := time.Now()
	msg, err := client.Test(ctx, "SSIS-001")
	latency := time.Since(start).Milliseconds()
	if err != nil {
		out.Javbus = ConnectionResult{Message: err.Error(), LatencyMS: latency}
		return
	}
	out.Javbus = ConnectionResult{OK: true, Message: msg, LatencyMS: latency}
}

// TestNodes 依次探活每个 API 节点，返回延迟。
func (s *Service) TestNodes(ctx context.Context) []ConnectionResult {
	nodes := s.apiNodes()
	results := make([]ConnectionResult, 0, len(nodes))
	for _, node := range nodes {
		start := time.Now()
		client, err := javdb.New(javdb.Options{
			APIBase:  node.Base,
			Token:    strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavToken)),
			Timeout:  s.timeout(),
			Retries:  1, // 测速场景只打一次：重试会把真实延迟盖掉
			ProxyURL: s.proxyURL(),
		})
		if err != nil {
			results = append(results, ConnectionResult{Message: err.Error()})
			continue
		}
		// 探活用日榜（同上）。
		_, err = client.Hot(ctx, "daily", "0")
		latency := time.Since(start).Milliseconds()
		if err != nil {
			results = append(results, ConnectionResult{Message: err.Error(), LatencyMS: latency})
			continue
		}
		results = append(results, ConnectionResult{OK: true, Message: "连通", LatencyMS: latency})
	}
	return results
}

// ————————————————————— 工具 —————————————————————

// maskSecret 把凭据打个码，只留头尾。日志与探活详情里用它，
// 免得 token 出现在界面上或日志里。
func maskSecret(v string) string {
	v = strings.TrimSpace(v)
	if len(v) <= 8 {
		return "******"
	}
	return v[:4] + "******" + v[len(v)-4:]
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// normalizeTimes 校验并规整一组 HH:MM：补零、去重、排序。
//
// 空列表是**合法值**（表示「没有时间点，回到 cron」），所以不能像
// jsonStringList 那样把空串默默丢掉再当没事发生 —— 非空项格式不对就报错。
func normalizeTimes(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		h, m, ok := parseClock(raw)
		if !ok {
			return nil, domain.Errorf(domain.CodeValidation,
				"刷新时间格式应为 HH:MM（24 小时制）：%s", raw)
		}
		v := fmt.Sprintf("%02d:%02d", h, m)
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sortStrings(out)
	return out, nil
}

// jsonStringList 把一组字符串收成 JSON 数组：去空白、去重、排序。
//
// 排序并去重不只是好看：同一组时间点每次保存得到同一个字符串，
// 前端靠比较前后串判断「有没有改动」，顺序不稳定会一直误报未保存。
func jsonStringList(values []string) string {
	cleaned := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		cleaned = append(cleaned, v)
	}
	sortStrings(cleaned)
	b, err := json.Marshal(cleaned)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// IsNotFound 报告错误是不是「没找到」。API 层据此决定 404 还是 500。
func IsNotFound(err error) bool {
	var ae *domain.AppError
	if errors.As(err, &ae) {
		return ae.Code == domain.CodeNotFound
	}
	return false
}

// WatermarkEnabled 报告「自动那条路（重刮 / 扫描）要不要贴水印」。默认关。
func (s *Service) WatermarkEnabled() bool {
	if s == nil || s.settings == nil {
		return false
	}
	return s.settings.Bool(settings.KeyJavWatermarkEnabled)
}

// WatermarkScalePercent 是水印宽度占海报宽度的百分比（18 = 18%）。
func (s *Service) WatermarkScalePercent() int {
	return s.watermarkPercent(settings.KeyJavWatermarkScale, watermarkDefaultScale)
}

// WatermarkMarginPercent 是贴边距占水印宽度的百分比（6 = 6%）。
func (s *Service) WatermarkMarginPercent() int {
	return s.watermarkPercent(settings.KeyJavWatermarkMargin, watermarkDefaultMargin)
}

// watermarkPercent 读一个百分数设置，越界/没配时回落默认。
//
// 为什么在这里夹一道而不是只靠 registry 的 Min/Max：这两个值会**直接参与图像计算**
// （比例 * 海报宽度），而设置是可以被别的路径写进去的（比如旧版本的配置项）。
// 夹一道的代价是两行，收益是"绝不会因为一个 0 或 999 把海报贴花"。
func (s *Service) watermarkPercent(key string, def int) int {
	if s == nil || s.settings == nil {
		return def
	}
	v := s.settings.Int(key)
	if v <= 0 {
		return def
	}
	if v > 100 {
		return 100
	}
	return v
}

const (
	// watermarkDefaultScale / watermarkDefaultMargin 与 emby 包的默认值同源
	// （那里是浮点比例，这里是百分数）。改一处要一起改。
	//
	// 24 是用户 2026-09-30 定的（此前 18）。**这个默认值要动就四个地方一起动**：
	// 这里、internal/strm/service.go 的同名常量、settings/registry.go 那条
	// Default: "18"、以及前端 StrmSettingsPanel.vue 的兜底值。
	// 只改这里等于「新库是 24、老库重置后变回 18」，两边不一致最难查。
	watermarkDefaultScale  = 24
	watermarkDefaultMargin = 2
)

// WatermarkDir 是用户自己那套水印图标放的目录（空 = 用内置）。
//
// 导出给接线层用（见 internal/app/wire_services.go）：strm 那边要读它去装图标，
// 但那个包不该知道设置键名。
func (s *Service) WatermarkDir() string {
	if s == nil || s.settings == nil {
		return ""
	}
	return strings.TrimSpace(s.settings.StringAllowEmpty(settings.KeyJavWatermarkDir))
}
