package settings

import (
	"litepan/internal/announcement"
	"litepan/internal/domain"
)

// 全局设置：默认值在代码，DB 仅存用户改过的项。

// 设置键。oauth 复用 domain 常量，保证与驱动层读取一致。
const (
	KeyOAuthServerURL              = domain.SettingOAuthServerURL
	KeyCacheEnabled                = "cache_enabled"
	KeyCacheTTL                    = "cache_ttl"
	KeyCacheMaxItems               = "cache_max_items"
	KeyCacheMemoryLimitMB          = "cache_memory_limit_mb"
	KeyCachePersistenceEnabled     = "cache_persistence_enabled"
	KeyCachePersistenceIntervalMin = "cache_persistence_interval_minutes"
	KeyUploadTaskConcurrency       = "upload_task_concurrency"
	KeyBuiltinOfflineTempDir       = "builtin_offline_temp_dir"
	KeyBuiltinOfflineMaxSpeedMB    = "builtin_offline_max_speed_mb"
	KeyBuiltinOfflineBTPort        = "builtin_offline_bt_port"
	KeyWebDAVCacheEnabled          = "webdav_cache_enabled"
	KeyFuseReadCacheEnabled        = "fuse_read_cache_enabled"
	KeyFuseReadCacheMaxGB          = "fuse_read_cache_max_gb"
	KeyFuseReadCacheRetentionDays  = "fuse_read_cache_retention_days"
	KeyFuseReadCacheEvictionPolicy = "fuse_read_cache_eviction_policy"
	KeyAuthActiveRefresh           = "auth_active_refresh_enabled"
	KeyAccountShowProfile          = "account_show_profile"
	KeyAccountShowMembership       = "account_show_membership"
	KeyLogLevel                    = "log_level"
	KeyLogRetentionDays            = "log_retention_days"
	KeyLogErrorAckAt               = "log_error_ack_at"
	KeyAnnouncementReadVersion     = "announcement_read_version"
	KeyAnnouncementURL             = "announcement_url"

	// 全局出站代理。TMDB（目录整理 / STRM 刮削 / 分类整理）与 TG 频道抓取共用这一份 ——
	// 以前它们各有一套 mo_proxy_* / tg_bot_proxy_*，同一个代理要在两个页面各填一遍。
	// 裸名键，和 announcement_url / log_level 一样属于「其他设置」页。
	KeyProxyEnabled  = "proxy_enabled"
	KeyProxyURL      = "proxy_url"
	KeyProxyUsername = "proxy_username"
	// KeyProxyPassword 标 Sensitive：后端回传的是掩码，密码不出浏览器。
	// 代价是通用表单不能直接渲染它（见 SystemSettings.vue 的 PROXY_PASSWORD_KEY 特判）。
	KeyProxyPassword = "proxy_password"

	KeyEmbyEnabled             = "emby_enabled"
	KeyEmbyProxyInstances      = "emby_proxy_instances"
	KeyFnosEnabled             = "fnos_enabled"
	KeyFnosName                = "fnos_name"
	KeyFnosURL                 = "fnos_url"
	KeyFnosProxyPort           = "fnos_proxy_port"
	KeyFnosStrmPathMaps        = "fnos_strm_path_maps"
	KeyFnosDirectSTRMClients   = "fnos_direct_strm_clients"
	KeyStrmToken               = "strm_token"
	KeyStrmBaseURL             = "strm_base_url"
	KeyStrmSignatureEnabled    = "strm_signature_enabled"
	KeyStrmDefaultScanInterval = "strm_default_scan_interval"
	// KeyStrmHostPathMaps 是「容器路径 → 宿主机路径」的映射，详情页的「源媒体信息」
	// 用它把 /app/strm/... 显示成 NAS 上真实能看到的那条路径。
	//
	// 与飞牛的 KeyFnosStrmPathMaps 是**两回事**：那个是给飞牛反代做路径换算用的，
	// 这个是纯展示。之所以不共用一份：两者的用途、出错后果都不一样，
	// 共用会让「改这个影响了那个」变得很难解释。
	KeyStrmHostPathMaps       = "strm_host_path_maps"
	KeyStrmDefaultExtensions  = "strm_default_extensions"
	KeyStrmISOFilenameEnabled = "strm_iso_filename_enabled"
	KeyStrmMinFileSizeMB      = "strm_min_file_size_mb"
	KeyStrmConflictPolicy     = "strm_conflict_policy"
	// KeyStrmEpisodeUpgrade 是「洗版」：同一集有多份画质不同的文件时，
	// 关（默认）= 本地已有那份优先、只在首次扫描时挑最好的；
	// 开 = 永远挑最好的，更好的出现就替换。见 internal/strm/episode_dedup.go。
	KeyStrmEpisodeUpgrade        = "strm_episode_upgrade"
	KeyStrmTaskConcurrency       = "strm_task_concurrency"
	KeyStrmMetadataExtensions    = "strm_metadata_extensions"
	KeyStrmMetadataMaxSizeMB     = "strm_metadata_max_size_mb"
	KeyStrmMetadataParentEnabled = "strm_metadata_parent_enabled"
	KeyStrmMetadataSyncMode      = "strm_metadata_sync_mode"
	KeyStrmTool115TreeEnabled    = "strm_tool_115_tree_enabled"

	// KeyStrmJavMetaItems 是「番号元数据」那六个开关（媒体类型选「番号影片」时生效）。
	//
	// 值是一个 JSON 对象（见 JavMetaItems），**不是**「;」分隔的列表 —— 全不勾时
	// 列表会是空串，而空串在本项目里表示「没存过、回落默认值」，那个坑会让
	// 「一个都不要」永远存不下去。理由与默认值都写在 javmeta.go。
	KeyStrmJavMetaItems = "strm_jav_metadata_items"
	// KeyStrmJavWallHiddenDirs 是番号海报墙上**整档隐藏**的一级目录名（JSON 数组）。
	//
	// Default 刻意留空串（= 「没存过」）：默认隐藏的是分类规则里那条兜底规则**当前**的
	// 目标目录（默认叫「未匹配」），用户把它改名后隐藏的必须跟着改 —— 这是改动前写死
	// 取末条规则那个行为。一旦用户保存过，就是他当场勾选的那份名单。
	// 细节与「为什么不能用空串表示空列表」见 javwallhidden.go。
	KeyStrmJavWallHiddenDirs = "strm_jav_wall_hidden_dirs"
	// KeyStrmWallLocalDirs 是「海报墙上额外挂的**本地目录**」（JSON 数组，见 walldirs.go）。
	//
	// 这些目录不在任何 STRM 任务之下（是别的工具产出的媒体库目录），所以不能靠
	// `resolveTask` 反查；用户注册一份，墙的下拉里就多一个可选项。
	//
	// Default 用 `[]` 而不是空串：与 KeyStrmJavWallHiddenDirs 那个坑同源 ——
	// 空串在本项目里表示「没存过」，而「一个本地目录都没加」是个有效状态。
	KeyStrmWallLocalDirs     = "strm_wall_local_dirs"
	KeyLocalUploadEnabled    = "local_upload_enabled"
	KeyLocalUploadMappings   = "local_upload_mappings"
	KeyCoverExtractEnabled   = "cover_extract_enabled"
	KeyCoverExtractStyle     = "cover_extract_style"
	KeyQuarkTVEnabled        = "quark_tv_enabled"
	KeyQuarkTVPlayMode       = "quark_tv_play_mode"
	KeyQuarkTVClientListMode = "quark_tv_client_list_mode"
	KeyQuarkTVProxyClients   = "quark_tv_proxy_clients"
	KeyStrmScrapeWriteMode   = "strm_scrape_write_mode"
	// KeyStrmScrapeAIBackfill 控制「本地目录刮削时，规则认不出的那批要不要交给 AI 补认」。
	//
	// 它为什么是个**设置项**而不是请求参数：那件事会**花钱**（AI 按量计费），
	// 得由用户自己勾；而入口只有一颗「开始刮削」，没有第二颗按钮去承载这个意图了。
	KeyStrmScrapeAIBackfill = "strm_scrape_ai_backfill"
	KeyStrmScrapeScopes     = "strm_scrape_scopes"

	KeyMOTmdbAPIKey            = "mo_tmdb_api_key"
	KeyMOTmdbLanguage          = "mo_tmdb_language"
	KeyMOTmdbAPIHost           = "mo_tmdb_api_host"
	KeyMOTmdbImageHost         = "mo_tmdb_image_host"
	KeyMOAPIRequestIntervalMS  = "mo_api_request_interval_ms"
	KeyMOTmdbRequestIntervalMS = "mo_tmdb_request_interval_ms"
	KeyMOFileExtensions        = "mo_file_extensions"
	KeyMOMetadataExtensions    = "mo_metadata_extensions"
	KeyMOMediaTagOrder         = "mo_media_tag_order"
	KeyMOAlignMediaTags        = "mo_align_media_tags"
	KeyMOMaxWorksPerRun        = "mo_max_works_per_run"
	KeyMOOverwriteExisting     = "mo_overwrite_existing"
	KeyMOQuarantineDuplicates  = "mo_quarantine_duplicates"
	KeyMOQuarantineDirName     = "mo_quarantine_dir_name"
	KeyAIOrganizeEnabled       = "ai_organize_enabled"
	KeyAIOrganizeInstances     = "ai_organize_instances"
	KeyAIOrganizeBaseURL       = "ai_organize_base_url"
	KeyAIOrganizeAPIKey        = "ai_organize_api_key"
	KeyAIOrganizeModel         = "ai_organize_model"
	KeyMOClassificationEnabled = "mo_classification_enabled"
	KeyMOClassificationConfig  = "mo_classification_config"

	// 番号匹配方案（与 TMDB 方案并行、互斥）。
	KeyMOJavRules         = "mo_jav_rules"
	KeyMOJavDeleteSmall   = "mo_jav_delete_small"
	KeyMOJavSmallFileMB   = "mo_jav_small_file_mb"
	KeyMOJavCleanEmpty    = "mo_jav_clean_empty_dirs"
	KeyMOJavMaxDirs       = "mo_jav_max_dirs"
	KeyMOJavDeleteTypes   = "mo_jav_delete_types"
	KeyMOJavDeleteExclude = "mo_jav_delete_exclude_types"

	// TG 影片订阅。这些项全部 Hidden —— 不希望在「系统设置」里出现第二个入口，
	// 只在该功能自己的配置弹窗里通过 /api/tg-subscribe/config 读写。
	//
	// 取消息方式已从 Bot API 长轮询改为抓 t.me 公开网页预览（见 internal/tgsubscribe/preview），
	// 所以 token / API 反代地址 / update offset 这几个键都不再存在；
	// 代理也已收敛成全局的 proxy_*，不再有 tg_bot_proxy_*。
	// 键名里的 tg_bot 是历史遗留，改名要动数据迁移，收益不抵风险。
	KeyTGBotEnabled          = "tg_bot_enabled"
	KeyTGBotAutoPush         = "tg_bot_auto_push"
	KeyTGBotDefaultAccountID = "tg_bot_default_account_id"
	KeyTGBotDefaultParentID  = "tg_bot_default_parent_id"
	KeyTGBotDefaultPath      = "tg_bot_default_display_path"
	KeyTGBotProfileID        = "tg_bot_default_quality_profile_id"
	KeyTGBotCollectWindowMin = "tg_bot_collect_window_min"
	KeyTGBotMaxPushPerHour   = "tg_bot_max_push_per_hour"
	KeyTGBotLastPollAt       = "tg_bot_last_poll_at"
	KeyTGBotStatus           = "tg_bot_status"
	KeyTGBotStatusMessage    = "tg_bot_status_message"

	// 网页预览抓取的调参项。前两个暴露到前端表单，后两个只在排障时改。
	KeyTGPreviewPollIntervalSec = "tg_preview_poll_interval_sec"
	KeyTGPreviewBackfillPages   = "tg_preview_backfill_pages"
	KeyTGPreviewRequestGapMs    = "tg_preview_request_gap_ms"
	KeyTGPreviewTimeoutSec      = "tg_preview_timeout_sec"

	// 网盘搜索（拿片名去外部聚合搜索站点搜磁力）。
	//
	// 与频道抓取是互补的两条路：抓取是「推」（资源得恰好出现在用户订阅的频道里），
	// 搜索是「拉」（不依赖用户加了哪些频道）。默认关闭 —— 它依赖第三方站点，
	// 且结果质量参差，得用户自己确认过才该开。
	KeyTGWebSearchEnabled    = "tg_websearch_enabled"
	KeyTGWebSearchBaseURL    = "tg_websearch_base_url"
	KeyTGWebSearchCloudTypes = "tg_websearch_cloud_types"
	KeyTGWebSearchToken      = "tg_websearch_token"
	KeyTGWebSearchUseProxy   = "tg_websearch_use_proxy"
	KeyTGWebSearchTimeoutSec = "tg_websearch_timeout_sec"
	// 自动搜索：按固定间隔替还没收齐的订阅主动搜。
	//
	// 间隔**刻意与频道抓取间隔分开**，不做成一个设置。两者成本差着量级：抓取是
	// 「一个频道一页」，一个订阅搜一轮要打 3 个关键词、每个关键词一次最长 30 秒超时。
	// 共用 600 秒的抓取间隔意味着 3 条订阅每 10 分钟往外站发 9 个请求 —— 外部搜索站
	// 没有程序配额，合成一个数字会把这个事实藏起来，用户调完频道间隔就顺带打爆外站。
	KeyTGWebSearchAuto        = "tg_websearch_auto"
	KeyTGWebSearchIntervalSec = "tg_websearch_interval_sec"

	// KeyTGRecommendedSeeded 记录「内置推荐频道已经入库过一次」。
	//
	// 一次性播种的**唯一**凭据：靠它才能做到「首次启动自动添加」，同时保证
	// 用户删掉某个推荐频道之后不会被下次启动塞回来。
	KeyTGRecommendedSeeded = "tg_recommended_seeded"

	// KeyTGRecommendedPending 是「播种时没加成功的推荐频道」的用户名列表（逗号分隔）。
	//
	// 有它才能把两件事分开：**没加成功**（该给用户一个补加入口）与
	// **用户自己删掉的**（不该再冒出来）。没有这个区分的话，用户删掉一个默认频道，
	// 界面上就会立刻多出一行「未添加 · 补加」，看起来像是删除没生效。
	KeyTGRecommendedPending = "tg_recommended_pending"

	// —————————————— 番号（JAV）模块 ——————————————
	//
	// 与 TG 影片订阅同一形态：这些项全部 Hidden，只在该功能自己的配置弹窗里
	// 通过 /api/jav/config 读写。理由同上面 TG 那一段 —— 不希望「系统设置」里
	// 出现第二个入口，两边各改一半会让人分不清哪个生效。
	//
	// 代理**不在这里**：已经收敛成全局 proxy_*，这一页只留一个 jav_use_proxy 开关。
	// 以前 mo_proxy_* / tg_bot_proxy_* 各自一套，同一个代理要在两个页面各填一遍。

	// KeyJavEnabled 控制「番号」分组要不要出现在订阅页的 Tab 栏里。
	//
	// 它是唯一一个**不在**番号设置弹窗里读、而由主页面直接读的开关 ——
	// 关掉之后连弹窗入口本身都要消失，所以不能指望用户先进弹窗去关。
	KeyJavEnabled = "jav_enabled"

	// 认证与凭据。
	KeyJavUsername     = "jav_username"
	KeyJavPassword     = "jav_password"
	KeyJavToken        = "jav_token"
	KeyJavLoginStatus  = "jav_login_status"
	KeyJavLoginMessage = "jav_login_message"
	KeyJavLastLoginAt  = "jav_last_login_at"
	// KeyJavLoginCheckedAt 是**最近一次真实校验** token 的时刻。
	//
	// 与 last_login_at 的区别：那个是「填账号密码/粘贴 token 的时刻」，
	// 这个是「上游真的认了这串 token 的时刻」（每次带 token 的请求成功或失败
	// 都会刷新）。判断「现在还能不能用」只能看它。
	KeyJavLoginCheckedAt = "jav_login_checked_at"

	// 网络。
	KeyJavAPIBase = "jav_api_base"
	// KeyJavDeviceID / KeyJavDeviceSecret 是 JAVDB App API（X-JD v2）的设备凭据。
	//
	// 2026-12 起上游要求每个请求用「已登记设备」的 secret 做 HMAC 签名；设备由
	// POST /api/v2/devices 自动登记。登记一次长期有效，所以必须落库：不然每次
	// 重建客户端都当成新设备重新登记。secret 等同凭据，标 Sensitive。
	KeyJavDeviceID     = "jav_api_device_id"
	KeyJavDeviceSecret = "jav_api_device_secret"
	// KeyJavSiteBase 是 JAVDB **官网**的地址，与 api_base 是两个域名。
	//
	// 只在「清单里的影片」用得上：上游 API 没有「按清单 id 取影片」的接口
	// （`/v1/lists/{id}` 只给元数据、`/v1/lists/{id}/movies` 是 404），
	// 而按清单名去搜是**模糊匹配影片标题**、搜出来的根本不是清单成员 ——
	// 只能去官网的清单页抓 HTML，与源码同一条路。
	KeyJavSiteBase   = "jav_site_base"
	KeyJavAPINodes   = "jav_api_nodes"
	KeyJavJavbusBase = "jav_javbus_base"
	// —— LTX 资源库（Jasna-LTX）——
	//
	// 详情页「LTX 链接」那一档的数据源。它不提供账号密码登录，用的是
	// **同步码（sync code）**：一串服务器发的凭据，用来认「这是不是同一个浏览器」。
	//
	// ⚠️ 这一站有 Cloudflare + Turnstile + 自建加密三层防护，**必须有 trawl**
	// 才能取到数据。trawl 的会话会自动过 Turnstile（FlareSolverr 过不了）。
	KeyJavLTXBase = "jav_ltx_base"
	// KeyJavLTXSyncCode 是同步码。Sensitive：它等同于登录凭据。
	KeyJavLTXSyncCode = "jav_ltx_sync_code"
	// KeyJavLTXTrawlURL 是 trawl 服务地址（如 http://192.168.31.4:8191）。
	//
	// 与 strm_flaresolverr_url 分开一个键：那个是刮削用的通用出口，这个专供
	// LTX 那一档 —— 两者可能指向不同实例，也可能只有一个被启用。
	KeyJavLTXTrawlURL = "jav_ltx_trawl_url"

	// KeyJavLTXCatalogOffset 是「目录驱动入库」的扫描线（已处理到 LTX 目录的第几条）。
	//
	// 落库而不是放内存：那条后台循环是长期的补库工作（LTX 站 2026-12 约 6987 条），
	// 重启之后从头再走一遍虽然幂等，但每重启一次就要把已处理过的几千条重新翻一遍 ——
	// 那是白烧 trawl 唯一的浏览器池。见 jav/ltx_catalog.go。
	KeyJavLTXCatalogOffset = "jav_ltx_catalog_offset"
	// KeyJavLTXUseProxy 控制 trawl 出网要不要走全局代理。
	//
	// ⚠️ 实测**必须开**：trawl 直连本站会被判 `datacenter-ip-blocked`
	// （拿到 cf_clearance 但跳转永远不完成）。默认 true。
	KeyJavLTXUseProxy = "jav_ltx_use_proxy"
	// KeyJavThePornDBKey 是 theporndb（**欧美片**的官方 API）的密钥。
	//
	// 键名留在 jav_ 下是因为它确实是番号刮削的键；但**它只在「海报墙 → 设置 →
	// STRM 刮削设置」里露出**（与 TMDB API Key 并排）—— 刮削相关的设置都归那一页。
	// 没配 = 欧美那档少一家源（那档本来就几乎全空：471 部里 470 部缺简介）。
	KeyJavThePornDBKey = "jav_theporndb_key"
	// KeyStrmFlareSolverrURL 是 FlareSolverr 的地址（第三段出口：破 Cloudflare 盾 / 年龄墙）。
	//
	// 与刮削其它设置一样，**只在「海报墙 → 设置」里露出**。
	// 空 = 不启用（那两个站就补不上，其余档不受影响）。
	KeyStrmFlareSolverrURL = "strm_flaresolverr_url"
	// KeyJavTranslateEnabled 控制刮削时要不要用 AI 把**非中文**的简介/标题翻成中文。
	//
	// 与 FlareSolverr / theporndb 一样，**只在「海报墙 → 设置」里露出**（刮削设置都归那一页）。
	KeyJavTranslateEnabled = "jav_translate_enabled"
	// KeyJavTranslateFields 是「翻哪些字段」（JSON 字符串数组，如 `["summary","title"]`）。
	//
	// 用 JSON 数组而不是逗号串：全不选时逗号串是空串，而空串会被设置层当「没存过」
	// 回落默认值 —— 于是「一个都不翻」存不下去（与 KeyStrmJavMetaItems 同一个坑）。
	KeyJavTranslateFields = "jav_translate_fields"
	// KeyJavTranslatePrompt 是用户自定义的翻译提示词。空 = 用内置那份。
	KeyJavTranslatePrompt = "jav_translate_prompt"
	KeyJavUseProxy        = "jav_use_proxy"
	KeyJavMinIntervalMS   = "jav_min_interval_ms"
	KeyJavRequestGapMS    = "jav_request_gap_ms"
	// KeyJavImageGapMS 是**图片**那一条通道的间隔，与 request_gap 分开。
	//
	// # 为什么不复用 request_gap_ms
	//
	// 那个是「两次上游请求之间的间隔」，管的是**文字类**请求：简介补缺链（打 4 个
	// **不同**外站）、榜单、影库同步。图片完全不同 —— 它只在**生成元数据**那一步
	// 发生（封面 1 张 + 剧照 N 张），而且全部打**同一个**图床（JAVDB 的 CDN）。
	//
	// 两者的合适节奏差一个数量级：文字链要客气（4 个站、封了就没简介），
	// 而图床能承受更密（实测 200ms 稳定，一个 107 部的任务从一两个小时缩到十几分钟）。
	// 合成一个数就只能取保守的那个，等于把图片拖慢十倍。
	//
	// 0 = 不节流（不推荐：一个 107 部的任务会连发上千次图床请求）。
	KeyJavImageGapMS = "jav_image_gap_ms"
	KeyJavTimeoutSec = "jav_timeout_sec"
	KeyJavRetry      = "jav_retry"

	// 订阅调度。分成**两组互不相干的调度**，与源码设置页的两个区块一一对应：
	//
	//   「订阅配置」   sub_check_enabled + daily_times / check_interval
	//                  → 到点**检查全部订阅**（刷新命中数据），**不推送**。
	//   「自动同步在线订阅」 sub_sync_enabled + sync_times
	//                  → 到点**推送**（等价于订阅页的「执行订阅」）。
	//
	// 分成两组不是历史包袱而是刻意的：检查是只读的、便宜的、可以频繁跑；
	// 推送会真往网盘塞任务、占配额、可能触发风控。把两者绑在一个开关上，
	// 用户就没法「先让它每小时检查一遍看看匹配得对不对，但先别推」。
	KeyJavSubCheckEnabled = "jav_sub_check_enabled"
	KeyJavSubDailyTimes   = "jav_sub_daily_times"
	// 单位是**分钟**（源码界面上写的就是「检查间隔（分钟）」），下限 120。
	// 只在「每日检查时间」为空时生效 —— 设了每日时间点就以它为准。
	KeyJavSubCheckIntervalMin = "jav_sub_check_interval_min"

	KeyJavSubSyncEnabled = "jav_sub_sync_enabled"
	KeyJavSubSyncTimes   = "jav_sub_sync_times"
	// 每轮每订阅最多推几部。
	//
	// 源码每轮每订阅**只推 1 部**（`_run_subscription_full_push` 里逐订阅调一次
	// auto_push），于是一个 43 部的演员订阅按一天两次要 21 天才推得完。这里有意
	// 偏离：一轮内连着推几部，之间仍按「间隔范围」随机停顿 —— 风控看的是提交
	// 速率，不是「这是第几轮」。想回到源码行为就把它设成 1。
	KeyJavSubPushBatch = "jav_sub_push_batch"

	KeyJavSubConcurrency    = "jav_sub_concurrency"
	KeyJavSubRetryEnabled   = "jav_sub_retry_enabled"
	KeyJavSubIntervalMinSec = "jav_sub_interval_min_sec"
	KeyJavSubIntervalMaxSec = "jav_sub_interval_max_sec"
	KeyJavSubTimeoutSec     = "jav_sub_timeout_sec"
	KeyJavSubLastRunAt      = "jav_sub_last_run_at"
	KeyJavSubLastPushAt     = "jav_sub_last_push_at"

	// KeyJavSidecarEnabled 控制推送成功后要不要在资源所在目录写 `<番号>.json`。
	//
	// 默认**开**：它不做任何多余的上游请求，也不改推送行为，只是在推送已有结论
	// 之后多写一个几 KB 的文件；而它记下的东西（演员、片商、封面与剧照的原始地址、
	// 落盘时的真实文件名）一旦没记，将来想建 nfo、给 Emby 补图都只能回上游重刮，
	// 而 JAVDB 会封号。见 internal/jav/sidecar.go。
	KeyJavSidecarEnabled = "jav_sidecar_enabled"

	// KeyJavSidecarSyncEnabled 控制后台要不要把库里**已经有的**元数据回写进
	// 本地那份侧车 json（见 internal/jav/loops.go 的 sidecarSyncLoop）。
	//
	// 与 KeyJavSidecarEnabled 是两个问题：那个是「推送时写不写侧车」，
	// 这个是「推送之后，库里补齐的演员/导演/时长要不要补回那份侧车」。
	//
	// 默认**开**：整条链不打上游（只读库 + 写本地文件），所以既没有封号风险，
	// 也没有理由默认关 —— 而关掉的话，那批「推送时库里还没演员」的侧车
	// （实测 76 份里 22 份）会永远空着，nfo 里也跟着永远缺。
	KeyJavSidecarSyncEnabled = "jav_sidecar_sync_enabled"

	// KeyJavDetailBackfillEnabled 控制后台要不要给**从没抓过详情**的影片补一次详情
	// （见 internal/jav/loops.go 的 detailBackfillLoop）。
	//
	// 这是**唯一一条会大量打上游的**回填循环：实测真库 15007 部里 12813 部
	// 从没抓过详情（榜单/影库同步入库的只有 number/title/cover），而按现有闸门
	// （min_interval 500ms + request_gap 1000ms）算，全量跑完约 **6.4 小时**。
	//
	// 默认**开**（2026-10-07 用户要求改的）。原来默认关，理由是「会持续几小时占用
	// 上游通道，该由用户看过说明再决定」；但实测下来那个理由站不住：
	//
	//   · 回填**只影响显示**（演员/简介/剧照/评分这些），不影响匹配与推送，
	//     所以「晚点再开」的唯一后果就是详情页长期是空的 —— 而用户装了却不补，
	//     等于这一项永远不生效；
	//   · 闸门本来就很保守：**攒够 200 部才开工**、每轮有时间预算、用户一回来
	//     立刻收手（见 loops.go 的 detailBackfillLoop）。它不会跟用户的浏览抢通道；
	//   · 已补好的不会重跑，所以「开着」的总成本是有上限的。
	//
	// 想省上游配额的人仍然可以随时关掉，下一轮就停。
	KeyJavDetailBackfillEnabled = "jav_detail_backfill_enabled"

	// KeyJavDetailBackfillBudgetMin 是详情回填**每轮的时间预算**（分钟）。
	//
	// 到点就收手、把剩下的留给下一轮 —— 与 check.go 的 actorFilmographyIngestBudget
	// 同一条思路（按时间封顶才是「一轮别跑太久」这个意图的直接表达）。
	KeyJavDetailBackfillBudgetMin = "jav_detail_backfill_budget_min"

	// 番号海报水印（见 internal/jav/emby/watermark.go）：贴不贴、贴多大、离边多远。
	//
	// 三个键分开是因为它们回答的是不同问题：
	//   * Enabled 决定**自动**那条路（重刮 / 扫描生成海报）贴不贴 —— 默认关；
	//   * Scale / Margin 是"自己的偏好"，手裁与自动两条路都用。
	//
	// 边距单独一个键（而不是写死 1/16）：用户要的就是微调它 ——
	// "还要靠边一点" 这句话本身就是一次调参。
	KeyJavWatermarkEnabled = "jav_watermark_enabled"
	KeyJavWatermarkScale   = "jav_watermark_scale"
	KeyJavWatermarkMargin  = "jav_watermark_margin"
	// KeyJavWatermarkDir 是**用户自己那套图标**放哪（空 = 用内置的）。
	// 目录里的文件必须与内置同名（4k/8k/leak/sub/umr/ltx + .png），缺的落回内置 ——
	// 这样换其中一张不必凑齐六个。
	KeyJavWatermarkDir = "jav_watermark_dir"

	// 推送默认目标。订阅自身留空时回落到这里。
	KeyJavDefaultAccountID    = "jav_default_account_id"
	KeyJavDefaultParentID     = "jav_default_parent_id"
	KeyJavDefaultPath         = "jav_default_display_path"
	KeyJavDefaultPushProvider = "jav_default_push_provider"

	// 媒体库同步。
	KeyJavLibrarySyncEnabled = "jav_library_sync_enabled"
	KeyJavLibraryTimes       = "jav_library_times"
	KeyJavLibraryCron        = "jav_library_cron"
	KeyJavLibraryBackfillN   = "jav_library_backfill_batch"
	KeyJavLibraryBackfillMS  = "jav_library_backfill_pause_ms"
	KeyJavLibraryLastRunAt   = "jav_library_last_run_at"
	KeyJavLibrarySyncStatus  = "jav_library_sync_status"
	KeyJavLibrarySyncMessage = "jav_library_sync_message"
)

// Type 决定后台表单控件与校验方式。
type Type string

const (
	TypeString Type = "string"
	TypeInt    Type = "int"
	TypeBool   Type = "bool"
	TypeSelect Type = "select"
)

// Option 是 select 类型的可选项。
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Spec 声明单个全局设置的元数据，驱动后台表单渲染与写入校验。
type Spec struct {
	Key         string
	Type        Type
	Category    string
	Label       string
	Description string
	Default     string // 默认值的规范字符串形式（与 configs 表存储一致）
	Unit        string
	Min, Max    *int     // 仅 TypeInt
	Options     []Option // 仅 TypeSelect
	Sensitive   bool
	Hidden      bool
	// normalize 对字符串值做规范化/兜底（如 OAuth 地址校验），nil 表示不处理。
	normalize func(string) string
}

// Category 是设置分组，用于后台分区展示。
type Category struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func intp(n int) *int { return &n }

// defaultSpecs 是全部全局设置的有序声明。新增全局设置只改这里。
func boolSpec(key, category, label, description, def string) Spec {
	return Spec{Key: key, Type: TypeBool, Category: category, Label: label, Description: description, Default: def}
}

func stringSpec(key, category, label, description, def string) Spec {
	return Spec{Key: key, Type: TypeString, Category: category, Label: label, Description: description, Default: def}
}

// secretSpec 是 stringSpec 的 Sensitive 版本：后端下发时把值掩成 ******。
//
// 用它的时候前端必须自己处理「留空表示不修改」—— 通用表单会把掩码当成用户改动，
// 一保存就把字面量 ****** 写进库。参考 SystemSettings.vue 里代理密码那一段。
func secretSpec(key, category, label, description string) Spec {
	return Spec{Key: key, Type: TypeString, Category: category, Label: label, Description: description, Sensitive: true}
}

func intSpec(key, category, label, description, def, unit string, min, max int) Spec {
	return Spec{Key: key, Type: TypeInt, Category: category, Label: label, Description: description, Default: def, Unit: unit, Min: intp(min), Max: intp(max)}
}

func selectSpec(key, category, label, description, def string, options []Option) Spec {
	return Spec{Key: key, Type: TypeSelect, Category: category, Label: label, Description: description, Default: def, Options: options}
}

func defaultSpecs() []Spec {
	return []Spec{
		boolSpec(KeyCacheEnabled, "performance", "启用元数据缓存", "关闭后所有目录列表都直连网盘，不走缓存。", "true"),
		intSpec(KeyCacheTTL, "performance", "全局缓存时间", "缓存过期时间", "30", "分钟", 0, 1440),
		intSpec(KeyCacheMaxItems, "performance", "缓存条目上限", "元数据缓存最多保留的条目数，超出按 LRU 淘汰。", "10000", "条", 1000, 1000000),
		intSpec(KeyCacheMemoryLimitMB, "performance", "缓存内存上限", "元数据缓存的字节软上限，接近上限触发分级淘汰。", "128", "MB", 64, 16384),
		boolSpec(KeyCachePersistenceEnabled, "performance", "启用缓存持久化", "定时将未过期元数据缓存写入磁盘，重启后恢复。", "true"),
		intSpec(KeyCachePersistenceIntervalMin, "performance", "持久化快照间隔", "缓存写入磁盘的间隔，修改后立即生效。", "10", "分钟", 1, 1440),
		intSpec(KeyUploadTaskConcurrency, "performance", "任务并发数", "上传、跨盘下载和内置下载三个队列各自使用该并发上限，队列之间不共享槽位；修改后立即生效。", "3", "个", 1, 5),
		stringSpec(KeyBuiltinOfflineTempDir, "performance", "内置离线临时目录", "内置下载器缓存文件所在的容器内路径；Docker 请先把宿主机目录映射进容器。修改后新任务立即使用。", "data/builtin_offline"),
		intSpec(KeyBuiltinOfflineMaxSpeedMB, "performance", "内置离线限速", "HTTP 与 Magnet 共用的全局下载限速；填 0 表示不限速。", "0", "MB/s", 0, 10240),
		intSpec(KeyBuiltinOfflineBTPort, "performance", "磁力下载端口", "用于磁力/BT 下载连接其他节点；Docker Bridge 网络需同时映射同一 TCP/UDP 端口，Host 网络无需映射。填 0 表示随机端口，修改后立即应用。", "42069", "", 0, 65535),
		boolSpec(KeyWebDAVCacheEnabled, "performance", "WebDAV 路径与 PROPFIND 缓存", "开启后缓存 WebDAV 路径解析与 PROPFIND 响应，减少客户端列目录时的网盘 API 调用。", "true"),
		boolSpec(KeyFuseReadCacheEnabled, "performance", "FUSE 读缓存", "开启后 FUSE 读取过的文件块会写入本地磁盘，与元数据缓存无关。在「文件共享 → 本地挂载」页配置。", "false"),
		intSpec(KeyFuseReadCacheMaxGB, "performance", "FUSE 读缓存容量上限", "磁盘块缓存最大占用，在「文件共享 → 本地挂载」页配置。", "10", "GB", 1, 500),
		intSpec(KeyFuseReadCacheRetentionDays, "performance", "FUSE 读缓存保留天数", "超过该天数的缓存块会被删除，在「文件共享 → 本地挂载」页配置。", "7", "天", 1, 90),
		selectSpec(KeyFuseReadCacheEvictionPolicy, "performance", "FUSE 读缓存淘汰策略", "容量满时的淘汰方式，在「文件共享 → 本地挂载」页配置。", "lru", []Option{
			{Value: "lru", Label: "最近最少使用（LRU）"},
			{Value: "large_file", Label: "大文件优先"},
		}),
		boolSpec(KeyAuthActiveRefresh, "system", "智能主动认证刷新", "后台按 token 有效期预刷新、Cookie 健康检查；关闭后仅保留被动刷新。", "true"),
		boolSpec(KeyAccountShowProfile, "account_display", "显示账号信息", "在网盘账号卡片第二行显示昵称、手机号或邮箱；关闭后显示创建时间。", "true"),
		boolSpec(KeyAccountShowMembership, "account_display", "显示会员标签", "在网盘账号名称后显示该网盘返回的 VIP 或 SVIP 标签。", "true"),
		selectSpec(KeyLogLevel, "system", "日志级别", "控制控制台与落盘日志的最低级别；认证调度、刷新结果等默认可在 Info 查看。", "info", []Option{
			{Value: "debug", Label: "Debug（调试）"},
			{Value: "info", Label: "Info（常规）"},
			{Value: "warn", Label: "Warn（警告）"},
			{Value: "error", Label: "Error（错误）"},
		}),
		intSpec(KeyLogRetentionDays, "system", "日志保留天数", "按天落盘日志的保留期。自动清理与日志页手动清理都会按该天数删除更早的旧日志。", "30", "天", 1, 365),
		{Key: KeyEmbyEnabled, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyEmbyProxyInstances, Type: TypeString, Default: "[]", Sensitive: true, Hidden: true},
		boolSpec(KeyFnosEnabled, "fnos", "启用飞牛影视反代", "开启后且填写反代端口时，MyPan 会启动飞牛影视反代服务。", "false"),
		stringSpec(KeyFnosName, "fnos", "飞牛影视配置名称", "飞牛影视反代配置的名称，仅用于界面区分。", "飞牛影视"),
		stringSpec(KeyFnosURL, "fnos", "飞牛影视地址", "飞牛影视服务地址，默认端口 8005，例如 http://192.168.1.10:8005。", ""),
		stringSpec(KeyFnosProxyPort, "fnos", "反代端口", "可留空。填写并启用后，MyPan 会在该端口启动飞牛影视反代服务。", ""),
		stringSpec(KeyFnosStrmPathMaps, "fnos", "飞牛 STRM 目录", "填写 Docker 中映射到 /app/strm 的左边路径。例：/vol1/.../MyPanGO:/app/strm → 填 /vol1/.../MyPanGO。两边相同可留空。", ""),
		{Key: KeyFnosDirectSTRMClients, Type: TypeString, Default: "Infuse", Hidden: true},
		stringSpec(KeyStrmToken, "strm", "STRM 播放令牌", "STRM 播放路径鉴权令牌，请在系统设置「API 秘钥」中管理。", ""),
		stringSpec(KeyStrmHostPathMaps, "strm", "宿主机路径映射", "详情页「源媒体信息」里显示文件路径时用。每行一条 `容器内路径:宿主机路径`，例如 /app/strm:/volume1/docker/MyPan/strm。留空则显示容器内路径。", ""),
		stringSpec(KeyStrmBaseURL, "strm", "STRM 基础地址", "生成本地 .strm 时使用的站点基址（例如 https://example.com）。留空时使用当前服务监听地址。", ""),
		boolSpec(KeyStrmSignatureEnabled, "strm", "启用 STRM 路径签名", "开启后 /api/strm/play 路径必须携带有效签名。", "false"),
		intSpec(KeyStrmDefaultScanInterval, "strm", "STRM 默认扫描间隔", "新建任务未指定扫描间隔时使用。", "360", "分钟", 1, 1440),
		stringSpec(KeyStrmDefaultExtensions, "strm", "默认同步文件类型", "STRM 任务未单独指定扩展名时使用，英文分号分隔。", "mp4;mkv;avi;mov;wmv;flv;ts;m2ts;mpg;mpeg;webm;m4v;iso;rmvb;mp3;flac;aac;wav;m4a"),
		boolSpec(KeyStrmISOFilenameEnabled, "strm", "ISO 使用 .iso.strm 文件名", "开启后网盘 .iso 文件生成“文件名.iso.strm”，方便 Infuse 识别 ISO。关闭时保持现有“文件名.strm”命名。", "false"),
		intSpec(KeyStrmMinFileSizeMB, "strm", "小文件过滤", "忽略小于该大小的媒体文件，0 表示不过滤。", "0", "MB", 0, 10240),
		stringSpec(KeyStrmConflictPolicy, "strm", "同名冲突策略", "同目录同名不同后缀时保留哪一个：size_desc / size_asc / name_asc。", "size_desc"),
		boolSpec(KeyStrmEpisodeUpgrade, "strm", "同集洗版", "同一集有多份不同画质的文件时：关 = 先到先得（本地已有的那份不动，只在首次生成时挑最清楚的）；开 = 永远保留最清楚的那份，更好的出现就替换旧的 .strm。", "false"),
		intSpec(KeyStrmTaskConcurrency, "strm", "STRM 任务并发", "同时运行的 STRM 扫描任务上限。", "3", "", 1, 10),
		stringSpec(KeyStrmMetadataExtensions, "strm", "元数据扩展名", "任务开启同步元数据时使用的扩展名，英文分号分隔。", "srt;ass;ssa;sub;sup;idx;vtt;nfo;jpg;jpeg;png;webp;bmp;gif"),
		intSpec(KeyStrmMetadataMaxSizeMB, "strm", "元数据大小上限", "同步元数据时忽略超过该大小的文件。", "10", "MB", 1, 1024),
		boolSpec(KeyStrmMetadataParentEnabled, "strm", "父目录元数据同步", "子目录有影片时，也同步父目录下的海报、nfo 等元数据。", "true"),
		boolSpec(KeyStrmTool115TreeEnabled, "strm", "115 网盘 STRM 增强（目录树清单模式）", "开启后 115Open 账号的 STRM 任务改用全量清单一次拉取整棵目录树，把「每目录一次列表请求」压成 1~3 次；配了分支的任务维持原逻辑。目录路径映射会在首轮建缓存，因此首轮耗时与原来相当，第二轮起才明显变快。", "false"),
		// Hidden：它由「STRM 设置」页里那排复选框读写，不该在「系统设置」的通用表单里
		// 露出一个裸 JSON 输入框。
		{
			Key:       KeyStrmJavMetaItems,
			Type:      TypeString,
			Default:   DefaultJavMetaItems().Encode(),
			Hidden:    true,
			normalize: normalizeJavMetaItems,
		},
		// 同上：由「STRM 设置」页与番号墙页头那个「全部目录」按钮读写。
		// Default 是空串（= 没存过），读侧动态回落分类规则的兜底目录名。
		{
			Key:       KeyStrmJavWallHiddenDirs,
			Type:      TypeString,
			Default:   "",
			Hidden:    true,
			normalize: normalizeJavWallHiddenDirsValue,
		},
		// 海报墙上挂的本地目录。同上：由墙页头那颗按钮读写，不该在「系统设置」的
		// 通用表单里露出一个裸 JSON 输入框。
		{
			Key:       KeyStrmWallLocalDirs,
			Type:      TypeString,
			Default:   "[]",
			Hidden:    true,
			normalize: normalizeWallLocalDirsValue,
		},

		selectSpec(KeyStrmMetadataSyncMode, "strm", "元数据同步策略", "local_primary=保留本地并从云端补缺；cloud_primary=本地目录与云端保持一致；bidirectional=本地与云端互相补缺。", "local_primary", []Option{
			{Value: "cloud_primary", Label: "网盘元数据为主"},
			{Value: "local_primary", Label: "本地元数据补缺"},
			{Value: "bidirectional", Label: "本地与云端互补"},
		}),
		stringSpec(KeyStrmScrapeWriteMode, "strm", "STRM 刮削写入策略", "missing_only=仅补缺；overwrite=覆盖已有 nfo/海报。", "missing_only"),
		boolSpec(KeyStrmScrapeAIBackfill, "strm", "AI 补认识别",
			"开启后，**本地目录**数据源刮削时，规则解析不出片名的作品会交给 AI 认一次，认出片名再搜 TMDB。\n只补认不出的，规则能搜到的一秒都不多等；AI 没配置好时这一项不起作用（点了也不出错）。\nSTRM 任务永远不走 AI —— 那套的时间与结果与改造前保持一致。", "true"),
		{Key: KeyStrmScrapeScopes, Type: TypeString, Default: "{}", Hidden: true},

		// 全局代理。顺序即卡片上的行序（Snapshot 复用声明顺序）。
		boolSpec(KeyProxyEnabled, "proxy", "启用代理",
			"**默认关闭**：代理地址因环境而异，请按自己网络的实际情况填写。\n开启后，TMDB（目录整理 / STRM 刮削 / 分类整理）与 TG 频道抓取都经此代理出站。其它功能（网盘 API、播放串流）不走代理。\n填好地址后，可以先用卡片下方的「测试连通」验证一遍再保存。", "false"),
		stringSpec(KeyProxyURL, "proxy", "代理地址",
			"HTTP/HTTPS 代理地址，例如 http://127.0.0.1:7890。暂不支持 socks5 —— 请填代理软件提供的 HTTP 端口。", ""),
		stringSpec(KeyProxyUsername, "proxy", "代理用户名", "代理认证用户名，无认证可留空。", ""),
		secretSpec(KeyProxyPassword, "proxy", "代理密码", "代理认证密码，无认证可留空。"),

		stringSpec(KeyMOTmdbAPIKey, "media_organize", "TMDB API Key", "The Movie Database API 密钥。", ""),
		stringSpec(KeyMOTmdbLanguage, "media_organize", "TMDB 搜索语言", "TMDB 搜索与详情语言，例如 zh-CN。", "zh-CN"),
		stringSpec(KeyMOTmdbAPIHost, "media_organize", "TMDB API 主域名", "自建反代时填写主域名，程序自动补 /3。", "https://api.themoviedb.org"),
		stringSpec(KeyMOTmdbImageHost, "media_organize", "TMDB 图片主域名", "自建反代时填写主域名，程序自动补 /t/p。", "https://image.tmdb.org"),
		intSpec(KeyMOAPIRequestIntervalMS, "media_organize", "API 额外补偿间隔", "网盘 API 请求之间的额外等待时间。", "300", "毫秒", 50, 10000),
		intSpec(KeyMOTmdbRequestIntervalMS, "media_organize", "TMDB 请求间隔", "两次 TMDB API 请求之间的最小间隔。", "250", "毫秒", 100, 5000),
		stringSpec(KeyMOFileExtensions, "media_organize", "媒体文件扩展名", "参与整理的媒体扩展名，英文分号分隔。", "mkv;mp4;avi;ts;mov;wmv;iso;m2ts;rmvb;flv;m4v;webm"),
		stringSpec(KeyMOMetadataExtensions, "media_organize", "元数据文件扩展名", "随媒体一起整理的元数据扩展名，英文分号分隔。", "nfo;ass;ssa;srt;sub;idx;sup;vtt;jpg;jpeg;png;webp;bmp"),
		stringSpec(KeyMOMediaTagOrder, "media_organize", "媒体信息标签排序", "重命名时媒体标签的排列顺序，JSON 数组字符串。", `["screen_size","video_codec","audio_codec","audio_channels"]`),
		boolSpec(KeyMOAlignMediaTags, "media_organize", "强迫症模式", "同后缀文件保持媒体信息标签一致。", "false"),
		intSpec(KeyMOMaxWorksPerRun, "media_organize", "每次最多整理作品数", "单次执行最多处理的作品数，0 表示不限制。", "50", "", 0, 10000),
		boolSpec(KeyMOOverwriteExisting, "media_organize", "同名冲突时覆盖", "目标位置已有同名文件时覆盖，默认跳过。", "false"),
		boolSpec(KeyMOQuarantineDuplicates, "media_organize", "同集重复时移入冗余目录", "目标目录里已经有同一集（无论文件名、画质是否相同）时，把它移进冗余目录而不是跳过，方便手动删除。开启「同名冲突时覆盖」时改为直接替换。", "true"),
		stringSpec(KeyMOQuarantineDirName, "media_organize", "冗余目录名", "存放重复集的目录名，建在整理目标根目录下。", "冗余"),
		{
			// 番号规则是结构化数据（三个规则表），走独立的 /jav-rules 端点读写，
			// 和 mo_classification_config 一样只在注册表里占个位。
			Key:     KeyMOJavRules,
			Type:    TypeString,
			Default: "{}",
			Hidden:  true,
		},
		boolSpec(KeyMOJavDeleteSmall, "media_organize", "番号·清理小文件", "番号匹配时删除小于阈值且非元数据的文件。默认关闭，开启后请务必先看预览。", "false"),
		intSpec(KeyMOJavSmallFileMB, "media_organize", "番号·小文件阈值", "小于该大小的文件会被删除，单位 MB。", "300", "MB", 1, 102400),
		boolSpec(KeyMOJavCleanEmpty, "media_organize", "番号·清理空目录", "番号整理后删除源目录里已空的子目录。只删空目录，不影响有内容的目录。", "true"),
		intSpec(KeyMOJavMaxDirs, "media_organize", "番号·扫描目录上限", "单次扫描最多遍历的目录数，防止超大目录树把任务卡死。", "500", "", 10, 100000),
		stringSpec(KeyMOJavDeleteTypes, "media_organize", "番号·可删除的文件类型", "只有这些扩展名在小文件清理时会被删（英文分号分隔）；留空表示不限类型。", ""),
		stringSpec(KeyMOJavDeleteExclude, "media_organize", "番号·不删除的文件类型", "这些扩展名永远不会被小文件清理删掉（英文分号分隔）；留空表示不排除任何类型。", "nfo;ass;ssa;srt;sub;idx;sup;vtt;jpg;jpeg;png;webp;bmp;json"),
		{
			Key:     KeyAIOrganizeEnabled,
			Type:    TypeBool,
			Default: "false",
			Hidden:  true,
		},
		{
			Key:       KeyAIOrganizeInstances,
			Type:      TypeString,
			Default:   "[]",
			Sensitive: true,
			Hidden:    true,
		},
		{
			Key:     KeyAIOrganizeBaseURL,
			Type:    TypeString,
			Default: "https://api.deepseek.com",
			Hidden:  true,
		},
		{
			Key:       KeyAIOrganizeAPIKey,
			Type:      TypeString,
			Default:   "",
			Sensitive: true,
			Hidden:    true,
		},
		{
			Key:     KeyAIOrganizeModel,
			Type:    TypeString,
			Default: "deepseek-chat",
			Hidden:  true,
		},
		{
			Key:     KeyMOClassificationEnabled,
			Type:    TypeBool,
			Default: "false",
			Hidden:  true,
		},
		{
			Key:     KeyMOClassificationConfig,
			Type:    TypeString,
			Default: "",
			Hidden:  true,
		},
		{
			Key:         KeyOAuthServerURL,
			Type:        TypeString,
			Category:    "system",
			Label:       "OAuth 代理服务地址",
			Description: "添加账号时「自动获取 Token」经此服务转发。留空或无效地址将回落默认值。本地调试可填 http://127.0.0.1:8000。",
			Default:     domain.DefaultOAuthServerURL,
			normalize:   domain.NormalizeOAuthServerURL,
		},
		{
			Key:     KeyLogErrorAckAt,
			Type:    TypeString,
			Default: "",
			Hidden:  true,
		},
		{
			Key:     KeyAnnouncementReadVersion,
			Type:    TypeString,
			Default: "",
			Hidden:  true,
		},
		stringSpec(KeyAnnouncementURL, "announcement", "公告地址",
			"后台公告 JSON 的地址。程序会定期拉取该文件并缓存，用于后台的更新通告与「关于」弹窗。留空则使用内置默认地址。",
			announcement.DefaultURL),
		{
			Key:     KeyLocalUploadEnabled,
			Type:    TypeBool,
			Default: "false",
			Hidden:  true,
		},
		{
			Key:     KeyLocalUploadMappings,
			Type:    TypeString,
			Default: "[]",
			Hidden:  true,
		},
		{
			Key:     KeyCoverExtractEnabled,
			Type:    TypeBool,
			Default: "false",
			Hidden:  true,
		},
		{
			// 海报默认样式（JSON）：shape/height/panel_color/opacity/text_color/packaged
			Key:     KeyCoverExtractStyle,
			Type:    TypeString,
			Default: "",
			Hidden:  true,
		},
		{
			Key:     KeyQuarkTVEnabled,
			Type:    TypeBool,
			Default: "false",
			Hidden:  true,
		},
		{
			Key:     KeyQuarkTVPlayMode,
			Type:    TypeString,
			Default: "adaptive",
			Hidden:  true,
		},
		{
			Key:     KeyQuarkTVClientListMode,
			Type:    TypeString,
			Default: "proxy_list",
			Hidden:  true,
		},
		{
			Key:     KeyQuarkTVProxyClients,
			Type:    TypeString,
			Default: "vidhub",
			Hidden:  true,
		},

		// TG 影片订阅：全部 Hidden，由功能自己的配置弹窗读写。
		//
		// tg_bot_auto_push **默认 true**（2026-09-29 用户要求改成默认开）。
		// 改之前这里是 false，理由写在原来的注释里：这是「真的会往网盘写东西」的开关，
		// 想让人先跑一段观察模式。用户明确要默认开 —— 那套安全设计改成由**界面上的
		// 确认弹窗**承担（见 TGSettingsPanel 的 toggleAutoPush：手动打开时会弹一次确认，
		// 讲清「会按画质方案自动推送到网盘并开始下载」）。
		//
		// ⚠️ 改的是**默认值**：只影响「库里没存过这一项」的全新安装。
		// 已经存过值的实例（包括开发机那份 tg_bot_auto_push=true）不会被改写 ——
		// settings 的读侧是「库里没有才回落 Default」，不会拿 Default 覆盖已存值。
		{Key: KeyTGBotEnabled, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyTGBotAutoPush, Type: TypeBool, Default: "true", Hidden: true},
		{Key: KeyTGBotDefaultAccountID, Type: TypeString, Default: "0", Hidden: true},
		{Key: KeyTGBotDefaultParentID, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyTGBotDefaultPath, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyTGBotProfileID, Type: TypeString, Default: "0", Hidden: true},
		{Key: KeyTGBotCollectWindowMin, Type: TypeInt, Default: "5", Min: intp(0), Max: intp(1440), Hidden: true},
		{Key: KeyTGBotMaxPushPerHour, Type: TypeInt, Default: "20", Min: intp(1), Max: intp(500), Hidden: true},
		{Key: KeyTGBotLastPollAt, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyTGBotStatus, Type: TypeString, Default: "unknown", Hidden: true},
		{Key: KeyTGBotStatusMessage, Type: TypeString, Default: "", Hidden: true},

		// 网页预览抓取。t.me/s/ 不是给程序用的接口，没有公开配额，
		// 默认值刻意保守：10 分钟一轮、每请求间隔 2 秒。
		{Key: KeyTGPreviewPollIntervalSec, Type: TypeInt, Default: "600", Min: intp(30), Max: intp(86400), Hidden: true},
		{Key: KeyTGPreviewBackfillPages, Type: TypeInt, Default: "1", Min: intp(0), Max: intp(20), Hidden: true},
		{Key: KeyTGPreviewRequestGapMs, Type: TypeInt, Default: "2000", Min: intp(0), Max: intp(30000), Hidden: true},
		{Key: KeyTGPreviewTimeoutSec, Type: TypeInt, Default: "20", Min: intp(5), Max: intp(120), Hidden: true},
		// 网盘搜索。超时默认 30 秒 —— 实测该接口带 cloud_types 过滤约 5 秒，
		// 不限类型时要 15~30 秒；给宽一点，否则会把它当成失败。
		{Key: KeyTGWebSearchEnabled, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyTGWebSearchBaseURL, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyTGWebSearchCloudTypes, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyTGWebSearchToken, Type: TypeString, Default: "", Hidden: true},
		// 默认不走代理：搜索站是国内的，直连就通，而全局代理是为 t.me/TMDB 配的。
		{Key: KeyTGWebSearchUseProxy, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyTGWebSearchTimeoutSec, Type: TypeInt, Default: "30", Min: intp(5), Max: intp(180), Hidden: true},
		// 自动搜索默认关闭；打开后默认 6 小时一轮。下限 15 分钟是给外部站点的护栏
		// ——它没有程序配额，而这轮询是无人值守的，填太小会一直打。
		{Key: KeyTGWebSearchAuto, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyTGWebSearchIntervalSec, Type: TypeInt, Default: "21600", Min: intp(900), Max: intp(604800), Hidden: true},
		// 一次性播种的标记与「没加成功的清单」，纯内部状态。
		{Key: KeyTGRecommendedSeeded, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyTGRecommendedPending, Type: TypeString, Default: "", Hidden: true},

		// 番号（JAV）模块。全部 Hidden，见上面常量块里的说明。
		//
		// jav_enabled 默认 true：番号是这一版的主功能，装完就该看得见。
		// 不想要的人自己去「番号相关设置」里关掉，而不是让所有人先去找开关。
		{Key: KeyJavEnabled, Type: TypeBool, Default: "true", Hidden: true},

		{Key: KeyJavUsername, Type: TypeString, Default: "", Hidden: true},
		// password/token 从不出现在任何响应里，API 侧只回「有没有配过」。
		{Key: KeyJavPassword, Type: TypeString, Default: "", Sensitive: true, Hidden: true},
		{Key: KeyJavToken, Type: TypeString, Default: "", Sensitive: true, Hidden: true},
		{Key: KeyJavLoginStatus, Type: TypeString, Default: "unknown", Hidden: true},
		{Key: KeyJavLoginMessage, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavLastLoginAt, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavLoginCheckedAt, Type: TypeString, Default: "", Hidden: true},

		// 默认用当前 App 实际使用的国内线路 apidd.spthgb.com。旧默认 jdforrepam.com
		// 仍支持 v2 签名（国际线路），已存了旧值的部署不需要改。
		{Key: KeyJavAPIBase, Type: TypeString, Default: "https://apidd.spthgb.com/api", Hidden: true},
		// X-JD v2 设备凭据（自动登记后由服务回写）。
		{Key: KeyJavDeviceID, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavDeviceSecret, Type: TypeString, Default: "", Sensitive: true, Hidden: true},
		// 三个官方镜像。域名被墙时换一个，或在这里改 Base。
		{Key: KeyJavAPINodes, Type: TypeString, Default: `[{"name":"apidd.spthgb.com","base":"https://apidd.spthgb.com/api"},{"name":"apidd.czssdgz.com","base":"https://apidd.czssdgz.com/api"},{"name":"jdforrepam.com","base":"https://jdforrepam.com/api"}]`, Hidden: true},
		{Key: KeyJavJavbusBase, Type: TypeString, Default: "https://www.javbus.com", Hidden: true},
		// 欧美片刮削源的 API key。**Sensitive**：它是密钥，下发时要掩码（见 secretSpec
		// 那段警告：前端把掩码当改动回写就会把字面量 ****** 存进库）。
		{Key: KeyJavThePornDBKey, Type: TypeString, Default: "", Sensitive: true, Hidden: true},
		// FlareSolverr 地址（内网地址，不是密钥，所以不 Sensitive）。
		{Key: KeyStrmFlareSolverrURL, Type: TypeString, Default: "", Hidden: true},
		// AI 翻译三个键（开关 / 字段 / 提示词）。
		{Key: KeyJavTranslateEnabled, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyJavTranslateFields, Type: TypeString, Default: `["summary"]`, Hidden: true},
		{Key: KeyJavTranslatePrompt, Type: TypeString, Default: "", Hidden: true},
		// 官网地址。上游给的清单分享链接里指向的就是 javdb580.com 这类镜像，而且
		// **javdb.com 本身在境内根本连不上**（实测直连 code 000、走代理是被地区封锁页
		// 顶上）。默认因此用镜像域名：留 javdb.com 会让「清单里的影片」「演员/系列/
		// 片商/导演的作品」两档永远是空的，而界面上看不出任何异常。
		{Key: KeyJavSiteBase, Type: TypeString, Default: "https://javdb580.com", Hidden: true},
		// —— LTX 资源库 ——
		//
		// 站点地址（可在设置里换镜像）+ 同步码 + FlareSolverr 会话名。
		// 同步码 Sensitive：它等同于登录凭据，下发时掩码。
		{Key: KeyJavLTXBase, Type: TypeString, Default: "https://ltxlib.dpdns.org", Hidden: true},
		{Key: KeyJavLTXSyncCode, Type: TypeString, Default: "", Sensitive: true, Hidden: true},
		// trawl 地址（内网地址，不是密钥）。空 = 这一档不可用。
		{Key: KeyJavLTXTrawlURL, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavLTXCatalogOffset, Type: TypeString, Default: "0", Hidden: true},
		// 默认开：直连会被 Cloudflare 判机房 IP（见键定义处）。
		{Key: KeyJavLTXUseProxy, Type: TypeBool, Default: "true", Hidden: true},
		// 默认开代理：JAVDB 与 JAVBUS 都是境外站，国内直连基本不通。
		// 这是与网盘搜索相反的一侧 —— 那个站是国内的，默认 false。
		{Key: KeyJavUseProxy, Type: TypeBool, Default: "true", Hidden: true},
		// min_interval 是 JAVDB 侧的限流（对方有签名鉴权，抓猛了会被封），
		// request_gap 是 JAVBUS 侧的 —— 另一个域名、另一份预算，不要合并成一个数。
		{Key: KeyJavMinIntervalMS, Type: TypeInt, Default: "500", Min: intp(0), Max: intp(10000), Hidden: true},
		{Key: KeyJavRequestGapMS, Type: TypeInt, Default: "1000", Min: intp(0), Max: intp(30000), Hidden: true},
		// 图片间隔：默认 200ms（见 KeyJavImageGapMS 的说明 —— 它管的是「生成元数据」
		// 那一步的封面上传与剧照下载，全是同一个图床）。
		{Key: KeyJavImageGapMS, Type: TypeInt, Default: "200", Min: intp(0), Max: intp(30000), Hidden: true},
		{Key: KeyJavTimeoutSec, Type: TypeInt, Default: "20", Min: intp(5), Max: intp(120), Hidden: true},
		{Key: KeyJavRetry, Type: TypeInt, Default: "3", Min: intp(0), Max: intp(10), Hidden: true},

		// 两组调度都默认关闭。检查虽是只读的，但它会真的去抓 JAVDB/JAVBUS，
		// 装完就默默地每隔几分钟打一次外站不是好默认；推送更是（同
		// tg_bot_auto_push 的安全设计：先跑一段观察模式，确认候选挑得对再开）。
		{Key: KeyJavSubCheckEnabled, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyJavSubDailyTimes, Type: TypeString, Default: "[]", Hidden: true},
		// 下限 120 分钟照搬源码（界面上写着「最小120分钟」）。上限给到 7 天。
		{Key: KeyJavSubCheckIntervalMin, Type: TypeInt, Default: "120", Min: intp(120), Max: intp(10080), Hidden: true},
		{Key: KeyJavSubSyncEnabled, Type: TypeBool, Default: "false", Hidden: true},
		// 同步时间表的默认值照搬源码：一天两次。
		{Key: KeyJavSubSyncTimes, Type: TypeString, Default: `["08:00","20:00"]`, Hidden: true},
		// 并发默认 2 是照搬源码的 PUSH_CONCURRENCY = Semaphore(2)：
		// 同时往同一个网盘提交超过两个离线任务正是触发风控的典型姿势。
		{Key: KeyJavSubConcurrency, Type: TypeInt, Default: "2", Min: intp(1), Max: intp(5), Hidden: true},
		// 默认 5：一轮 5 部、之间隔 3~10 秒，约半分钟推完，提交速率仍在
		// 既有的「间隔范围」护栏之内。想更密就往上调，代价见上面那条注释。
		{Key: KeyJavSubPushBatch, Type: TypeInt, Default: "5", Min: intp(1), Max: intp(50), Hidden: true},
		// 默认开，与源码一致。关了之后推送失败不再换下一颗磁链重试。
		{Key: KeyJavSubRetryEnabled, Type: TypeBool, Default: "true", Hidden: true},
		// 推送之间的随机间隔，用来把并发提交在时间上摊开。
		{Key: KeyJavSubIntervalMinSec, Type: TypeInt, Default: "3", Min: intp(0), Max: intp(600), Hidden: true},
		{Key: KeyJavSubIntervalMaxSec, Type: TypeInt, Default: "10", Min: intp(0), Max: intp(600), Hidden: true},
		{Key: KeyJavSubTimeoutSec, Type: TypeInt, Default: "30", Min: intp(5), Max: intp(300), Hidden: true},
		{Key: KeyJavSubLastRunAt, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavSubLastPushAt, Type: TypeString, Default: "", Hidden: true},

		// 默认 true，与「装完就该看得见」的 jav_enabled 同一个取向：它只是
		// 在推送成功之后多写一个几 KB 的 JSON，不做多余的上游请求。
		// 不想要的人自己去「番号相关设置」里关掉。
		{Key: KeyJavSidecarEnabled, Type: TypeBool, Default: "true", Hidden: true},
		// 同上，默认 true。这条链**不打上游**（读库 + 写本地 json/nfo），
		// 所以没有「默默替你打了几千次上游」的顾虑。
		{Key: KeyJavSidecarSyncEnabled, Type: TypeBool, Default: "true", Hidden: true},
		// 默认**关**：这条会持续几小时占用上游通道（12813 部 × 1.8 秒 ≈ 6.4 小时）。
		// 该由用户看过说明再决定什么时候开 —— 与上面那条「不打上游、默认开」相反，
		// 差别就在这一点上。
		{Key: KeyJavDetailBackfillEnabled, Type: TypeBool, Default: "true", Hidden: true},
		// 每轮预算默认 30 分钟：一轮约补 1000 部，13 轮跑完；用户随时能关。
		{Key: KeyJavDetailBackfillBudgetMin, Type: TypeInt, Default: "30", Min: intp(1), Max: intp(1440), Hidden: true},

		// 水印：默认**关**（自动那条路不贴），大小 18%（真图出样张定的），
		// 边距 6%（1/16）。两个数值都是百分数，前端滑杆直接用整数。
		{Key: KeyJavWatermarkEnabled, Type: TypeBool, Default: "false", Hidden: true},
		{Key: KeyJavWatermarkScale, Type: TypeInt, Default: "24", Min: intp(5), Max: intp(50), Hidden: true},
		{Key: KeyJavWatermarkMargin, Type: TypeInt, Default: "2", Min: intp(0), Max: intp(20), Hidden: true},
		{Key: KeyJavWatermarkDir, Type: TypeString, Default: "", Hidden: true},

		{Key: KeyJavDefaultAccountID, Type: TypeString, Default: "0", Hidden: true},
		{Key: KeyJavDefaultParentID, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavDefaultPath, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavDefaultPushProvider, Type: TypeSelect, Default: "auto", Hidden: true, Options: []Option{
			{Value: "auto", Label: "自动"},
			{Value: "native", Label: "网盘离线"},
			{Value: "builtin", Label: "内置下载器"},
		}},

		{Key: KeyJavLibrarySyncEnabled, Type: TypeBool, Default: "false", Hidden: true},
		// 每天这些时刻刷新（HH:MM 列表）。**优先于下面那条 cron**：非空就按它触发，
		// 空才退回 cron。
		//
		// 默认**空**而不是给一组时间点：老用户的库里已经有 jav_library_cron，
		// 新键一上来就带默认值等于把所有人的排期悄悄改掉（自定义过 cron 的
		// 会从「每周日三点」变成「每天四次」）。空 = 维持原样，等用户在设置页里自己加。
		{Key: KeyJavLibraryTimes, Type: TypeString, Default: "[]", Hidden: true},
		// 与源码 config.py 的 sync_cron 默认值一致：每 6 小时一轮全库同步。
		{Key: KeyJavLibraryCron, Type: TypeString, Default: "0 */6 * * *", Hidden: true},
		// 每批 20 部、条目间停顿 0.3 秒，与源码 start_library_quality_backfill 一致。
		// 质检要逐条查 /Items/{id}，一个几千部的库全量跑会持续压着服务器，
		// 所以是「空闲时慢慢补」而不是一次拉完。
		{Key: KeyJavLibraryBackfillN, Type: TypeInt, Default: "20", Min: intp(0), Max: intp(500), Hidden: true},
		{Key: KeyJavLibraryBackfillMS, Type: TypeInt, Default: "300", Min: intp(0), Max: intp(10000), Hidden: true},
		{Key: KeyJavLibraryLastRunAt, Type: TypeString, Default: "", Hidden: true},
		{Key: KeyJavLibrarySyncStatus, Type: TypeString, Default: "unknown", Hidden: true},
		{Key: KeyJavLibrarySyncMessage, Type: TypeString, Default: "", Hidden: true},
	}
}

// categories 返回有序分组定义；只保留当前实际用到的分组。
func categories() []Category {
	return []Category{
		{ID: "system", Label: "系统设置"},
		{ID: "account_display", Label: "网盘账号显示"},
		{ID: "announcement", Label: "后台公告"},
		{ID: "proxy", Label: "网络代理"},
		{ID: "performance", Label: "性能设置"},
		{ID: "strm", Label: "STRM 设置"},
		{ID: "media_organize", Label: "媒体整理设置"},
	}
}
