package api

import (
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"litepan/internal/account"
	"litepan/internal/accountprofile"
	"litepan/internal/adminauth"
	"litepan/internal/aiorganize"
	"litepan/internal/announcement"
	"litepan/internal/apikey"
	"litepan/internal/auth"
	"litepan/internal/automation"
	"litepan/internal/backuprestore"
	"litepan/internal/cache"
	"litepan/internal/cacheretention"
	"litepan/internal/classifyorganize"
	"litepan/internal/coverextract"
	"litepan/internal/crosstransfer"
	"litepan/internal/domain"
	"litepan/internal/embyproxy"
	"litepan/internal/favorites"
	"litepan/internal/file"
	"litepan/internal/fnosproxy"
	"litepan/internal/fusemount"
	"litepan/internal/jav"
	"litepan/internal/logx"
	"litepan/internal/mediaorganize"
	"litepan/internal/notification"
	"litepan/internal/offlinedownload"
	"litepan/internal/playback"
	"litepan/internal/quarktv"
	"litepan/internal/searchtransfer"
	"litepan/internal/settings"
	"litepan/internal/share/dav"
	"litepan/internal/spacecleanup"
	"litepan/internal/strm"
	"litepan/internal/strmscrape"
	"litepan/internal/tgsubscribe"
	"litepan/internal/upload"
)

//go:embed web
var webFS embed.FS

// Deps 是 API 层所需依赖（只依赖接口/服务，不感知具体存储实现）。
type Deps struct {
	Logs              *logx.Manager
	AccountSvc        *account.Service
	AccountProfile    *accountprofile.Service
	Accounts          domain.AccountRepository
	Configs           domain.ConfigRepository
	Settings          *settings.Service
	Cache             *cache.Service
	ListHitTracker    *cache.HitTracker
	Files             *file.Service
	Favorites         *favorites.Service
	Uploads           *upload.Manager
	OfflineDownloads  *offlinedownload.Service
	Playback          *playback.Service
	Strm              *strm.Service
	CacheRetention    *cacheretention.Service
	MediaOrganize     *mediaorganize.Service
	AIOrganize        *aiorganize.Service
	ClassifyOrganize  *classifyorganize.Service
	StrmScrape        *strmscrape.Service
	Automation        *automation.Service
	Fuse              *fusemount.Service
	CrossTransfer     *crosstransfer.Service
	EmbyProxy         *embyproxy.Service
	FnosProxy         *fnosproxy.Service
	QuarkTV           *quarktv.Service
	ApiKeys           *apikey.Service
	Auth              *auth.Service
	AuthSched         *auth.Scheduler
	AdminAuth         *adminauth.Service
	Notifications     *notification.Service
	Announcement      *announcement.Service
	BackupRestore     *backuprestore.Service
	SpaceCleanup      *spacecleanup.Service
	CoverExtract      *coverextract.Service
	TGSubscribe       *tgsubscribe.Service
	SearchTransfer    *searchtransfer.Service
	JAV               *jav.Service
	DataDir           string
	StrmDir           string
	OnSettingsUpdated func(map[string]string)
}

// Handler 持有处理请求所需的依赖。
type Handler struct {
	bootID            string
	logs              *logx.Manager
	log               *slog.Logger
	accountSvc        *account.Service
	accountProfile    *accountprofile.Service
	settings          *settings.Service
	cache             *cache.Service
	listHits          *cache.HitTracker
	files             *file.Service
	favorites         *favorites.Service
	uploads           *upload.Manager
	offlineDownloads  *offlinedownload.Service
	playback          *playback.Service
	strm              *strm.Service
	cacheRetention    *cacheretention.Service
	mediaOrganize     *mediaorganize.Service
	aiOrganize        *aiorganize.Service
	classifyOrganize  *classifyorganize.Service
	strmScrape        *strmscrape.Service
	automation        *automation.Service
	fuse              *fusemount.Service
	crossTransfer     *crosstransfer.Service
	embyProxy         *embyproxy.Service
	fnosProxy         *fnosproxy.Service
	quarktv           *quarktv.Service
	apiKeys           *apikey.Service
	auth              *auth.Service
	authSched         *auth.Scheduler
	adminAuth         *adminauth.Service
	notifications     *notification.Service
	announcement      *announcement.Service
	backupRestore     *backuprestore.Service
	spaceCleanup      *spacecleanup.Service
	coverExtract      *coverextract.Service
	tgSubscribe       *tgsubscribe.Service
	searchTransfer    *searchtransfer.Service
	jav               *jav.Service
	dataDir           string
	strmDir           string
	onSettingsUpdated func(map[string]string)

	devMu       sync.Mutex
	devUnlocked bool
}

// NewRouter 装配并返回 HTTP 路由（含内嵌管理页面）。
func NewRouter(d Deps) http.Handler {
	apiLog := slog.Default()
	if d.Logs != nil {
		apiLog = d.Logs.For(logx.ModuleAPI)
	}
	h := &Handler{
		bootID:            uuid.NewString(),
		logs:              d.Logs,
		log:               apiLog,
		accountSvc:        d.AccountSvc,
		accountProfile:    d.AccountProfile,
		settings:          d.Settings,
		cache:             d.Cache,
		listHits:          d.ListHitTracker,
		files:             d.Files,
		favorites:         d.Favorites,
		uploads:           d.Uploads,
		offlineDownloads:  d.OfflineDownloads,
		playback:          d.Playback,
		strm:              d.Strm,
		cacheRetention:    d.CacheRetention,
		mediaOrganize:     d.MediaOrganize,
		aiOrganize:        d.AIOrganize,
		classifyOrganize:  d.ClassifyOrganize,
		strmScrape:        d.StrmScrape,
		automation:        d.Automation,
		fuse:              d.Fuse,
		crossTransfer:     d.CrossTransfer,
		embyProxy:         d.EmbyProxy,
		fnosProxy:         d.FnosProxy,
		quarktv:           d.QuarkTV,
		apiKeys:           d.ApiKeys,
		auth:              d.Auth,
		authSched:         d.AuthSched,
		adminAuth:         d.AdminAuth,
		notifications:     d.Notifications,
		announcement:      d.Announcement,
		backupRestore:     d.BackupRestore,
		spaceCleanup:      d.SpaceCleanup,
		coverExtract:      d.CoverExtract,
		tgSubscribe:       d.TGSubscribe,
		searchTransfer:    d.SearchTransfer,
		jav:               d.JAV,
		dataDir:           d.DataDir,
		strmDir:           d.StrmDir,
		onSettingsUpdated: d.OnSettingsUpdated,
	}

	r := chi.NewRouter()
	r.Use(trackResponseCommit)
	r.Use(chimw.RequestID)
	r.Use(h.attachRequestLogger)
	r.Use(h.logSlowDashboardRequests)
	r.Use(chimw.Recoverer)

	r.Route("/api", func(r chi.Router) {
		r.Get("/internal/cover-source/{token}", h.coverExtractSource)
		r.Get("/health", h.health)
		r.Get("/auth/status", h.authStatus)
		r.Post("/auth/login", h.authLogin)
		r.Post("/auth/logout", h.authLogout)
		r.Post("/auth/reset-password", h.authResetPassword)
		r.Get("/strm/play/{account_id}/{file_key}/t/{token}/n/{filename}", h.strmPlay)
		r.Head("/strm/play/{account_id}/{file_key}/t/{token}/n/{filename}", h.strmPlay)
		r.Get("/strm/play/{account_id}/{file_key}/t/{token}/n/{filename}/s/{signature}", h.strmPlay)
		r.Head("/strm/play/{account_id}/{file_key}/t/{token}/n/{filename}/s/{signature}", h.strmPlay)
		r.Route("/public", func(r chi.Router) {
			r.Use(h.requirePublicOrAdmin)
			r.Get("/accounts", h.publicAccounts)
			r.Get("/system-config", h.publicSystemConfig)
			r.Get("/cache/hit-rate", h.publicCacheHitRate)
		})
		r.Route("/open", func(r chi.Router) {
			r.Post("/automation/events", h.automationWebhook)
		})
		r.Group(func(r chi.Router) {
			r.Use(h.requireAdmin)
			r.Route("/cross-transfer", func(r chi.Router) {
				r.Get("/routes", h.crossTransferRoutes)
				r.Post("/scan", h.crossTransferScan)
				r.Post("/scan/stream", h.crossTransferScanStream)
				r.Post("/probe", h.crossTransferProbe)
				r.Post("/execute", h.crossTransferExecute)
				r.Post("/plain-enqueue", h.crossTransferPlainEnqueue)
			})
			r.Get("/logs", h.listLogs)
			r.Get("/logs/stats", h.logStats)
			r.Post("/logs/ack-errors", h.ackRecentErrors)
			r.Post("/logs/cleanup", h.cleanupLogs)
			r.Post("/logs/cleanup/keep-today", h.cleanupLogsKeepToday)
			r.Post("/logs/cleanup/all", h.cleanupLogsAll)
			r.Route("/admin", func(r chi.Router) {
				r.Get("/system-config", h.adminSystemConfig)
				r.Route("/backups", func(r chi.Router) {
					r.Get("/", h.listBackups)
					r.Post("/", h.createBackup)
					r.Post("/import", h.importBackup)
					r.Get("/status", h.backupRestoreStatus)
					r.Post("/status/ack", h.acknowledgeRestoreStatus)
					r.Delete("/pending", h.cancelPendingRestore)
					r.Post("/restart", h.restartForRestore)
					r.Get("/{id}/download", h.downloadBackup)
					r.Post("/{id}/restore", h.prepareBackupRestore)
					r.Delete("/{id}", h.deleteBackup)
				})
				r.Post("/update-credentials", h.adminUpdateCredentials)
				r.Post("/webdav-config", h.adminWebDAVConfig)
				r.Get("/emby/configs", h.listEmbyConfigs)
				r.Put("/emby/configs", h.replaceEmbyConfigs)
				r.Post("/emby/test", h.testEmbyConfig)
				r.Get("/emby/libraries", h.listEmbyLibraries)
				r.Post("/emby/refresh", h.refreshEmbyLibrary)
				r.Get("/fnos/config", h.getFnosConfig)
				r.Put("/fnos/config", h.updateFnosConfig)
				r.Post("/fnos/test", h.testFnosConfig)
				r.Get("/local-fs/browse", h.browseLocalFS)
				r.Get("/drivers", h.listDrivers)
				r.Get("/dev/state", h.getDevState)
				r.Post("/dev/unlock", h.unlockDevMode)
				r.Get("/accounts", h.listAccounts)
				r.Post("/accounts", h.createAccount)
				r.Get("/accounts/{id}", h.getAccount)
				r.Put("/accounts/{id}", h.updateAccount)
				r.Delete("/accounts/{id}", h.deleteAccount)
				r.Post("/accounts/{id}/toggle", h.toggleAccount)
				r.Post("/accounts/{id}/set-default", h.setDefaultAccount)
				r.Post("/accounts/{id}/refresh-auth", h.refreshAccountAuth)
				r.Post("/accounts/{id}/refresh-profile", h.refreshAccountProfile)
				r.Get("/settings", h.getSettings)
				r.Put("/settings", h.updateSettings)
				// 代理连通性探测。**不写入任何设置**，纯探测 ——
				// 用户可以拿表单里还没保存的草稿来测，测通了再保存。
				r.Post("/settings/test-proxy", h.testProxySettings)
				r.Route("/api-keys", func(r chi.Router) {
					r.Get("/", h.listApiKeys)
					r.Post("/", h.createApiKey)
					r.Post("/strm/rotate", h.rotateStrmKey)
					r.Put("/{id}", h.updateApiKey)
					r.Post("/{id}/toggle", h.toggleApiKey)
					r.Delete("/{id}", h.deleteApiKey)
				})
				r.Get("/cache/stats", h.cacheStats)
				r.Get("/cache/stats/{id}", h.accountCacheStats)
				r.Post("/clear-cache", h.clearCache)
				r.Route("/cache-retention", func(r chi.Router) {
					r.Get("/configs", h.listRetentionTasks)
					r.Get("/stats", h.getRetentionStats)
					r.Get("/defaults", h.retentionDefaults)
					r.Get("/startup", h.retentionStartupRemaining)
					r.Post("/configs", h.createRetentionTask)
					r.Put("/configs/{id}", h.updateRetentionTask)
					r.Delete("/configs/{id}", h.deleteRetentionTask)
					r.Post("/configs/{id}/toggle", h.toggleRetentionTask)
					r.Post("/configs/{id}/refresh", h.refreshRetentionTask)
					r.Post("/configs/{id}/force-stop", h.forceStopRetentionTask)
					r.Post("/configs/{id}/ack-scope-warn", h.ackRetentionScopeWarn)
				})
				r.Get("/notifications", h.listNotifications)
				r.Get("/notifications/unread-count", h.notificationUnreadCount)
				r.Post("/notifications/read-all", h.markAllNotificationsRead)
				r.Delete("/notifications", h.deleteAllNotifications)
				r.Post("/notifications/{id}/read", h.markNotificationRead)
				r.Delete("/notifications/{id}", h.deleteNotification)
				r.Get("/announcement", h.getAnnouncement)
				r.Post("/announcement/read", h.markAnnouncementRead)
				r.Route("/strm", func(r chi.Router) {
					r.Get("/startup", h.strmStartupRemaining)
					r.Get("/tasks", h.listStrmTasks)
					r.Post("/tasks", h.createStrmTask)
					r.Put("/tasks/{id}", h.updateStrmTask)
					r.Delete("/tasks/{id}", h.deleteStrmTask)
					r.Post("/tasks/{id}/toggle", h.toggleStrmTask)
					r.Post("/tasks/{id}/run", h.runStrmTaskNow)
					r.Post("/tasks/{id}/force-stop", h.forceStopStrmTask)
					r.Get("/tasks/{id}/branches", h.listStrmBranches)
					r.Post("/tasks/{id}/branches", h.createStrmBranch)
					r.Put("/tasks/{id}/branches/{branch_id}", h.updateStrmBranch)
					r.Delete("/tasks/{id}/branches/{branch_id}", h.deleteStrmBranch)
					r.Get("/settings", h.getStrmSettings)
					r.Put("/settings", h.updateStrmSettings)
					r.Post("/replace-base-url", h.replaceStrmBaseURL)
					r.Get("/replace-base-url/progress", h.getStrmReplaceBaseURLProgress)
					r.Post("/tasks/precheck-account-repair", h.precheckStrmAccountRepair)
					r.Post("/tasks/repair-account-references", h.repairStrmAccountReferences)
					r.Post("/generate-current-directory", h.generateCurrentDirectoryStrm)
					r.Post("/directory-status", h.checkStrmDirectoryStatus)
				})
				r.Route("/tools/115-strm", func(r chi.Router) {
					r.Get("/status", h.get115StrmToolStatus)
					r.Post("/enabled", h.set115StrmToolEnabled)
					r.Post("/cache/clear", h.clear115StrmDirCache)
				})
				r.Route("/tools/local-upload", func(r chi.Router) {
					r.Get("/config", h.getLocalUploadConfig)
					r.Put("/config", h.updateLocalUploadConfig)
					r.Post("/browse", h.browseLocalUpload)
					r.Post("/upload", h.createLocalUploadTasks)
				})
				r.Route("/tools/ai-organize", func(r chi.Router) {
					r.Get("/config", h.getAIOrganizeConfig)
					r.Put("/config", h.updateAIOrganizeConfig)
					r.Post("/test", h.testAIOrganizeConfig)
				})
				r.Route("/tools/classification", func(r chi.Router) {
					r.Get("/config", h.getClassificationConfig)
					r.Put("/config", h.updateClassificationConfig)
					r.Post("/tmdb-detail", h.lookupClassificationTMDBDetail)
				})
				r.Route("/tools/quarktv", func(r chi.Router) {
					r.Get("/status", h.getQuarkTVStatus)
					r.Post("/enabled", h.setQuarkTVEnabled)
					r.Get("/accounts", h.listQuarkTVAccounts)
					r.Post("/bind/start", h.startQuarkTVBind)
					r.Post("/bind/poll", h.pollQuarkTVBind)
					r.Put("/binding/settings", h.updateQuarkTVBindingSettings)
					r.Delete("/bind", h.unbindQuarkTV)
				})
				r.Route("/tools/cleanup", func(r chi.Router) {
					r.Post("/scan", h.scanSpaceCleanup)
					r.Post("/execute", h.executeSpaceCleanup)
					r.Get("/report", h.latestSpaceCleanupReport)
				})
				r.Route("/tools/cover-extract", func(r chi.Router) {
					r.Put("/enabled", h.updateCoverExtractEnabled)
					r.Get("/files", h.listCoverExtractFiles)
					r.Post("/files", h.addCoverExtractFile)
					r.Delete("/files", h.clearCoverExtractFiles)
					r.Delete("/files/{id}", h.removeCoverExtractFile)
					r.Delete("/files/{id}/frames/{frameID}", h.removeCoverFrame)
					r.Put("/files/{id}/target", h.updateCoverExtractTarget)
					r.Post("/extract", h.extractCoverFrames)
					r.Get("/images/{id}", h.coverExtractImage)
					r.Post("/save", h.saveCoverFrame)
					r.Post("/save-composed", h.saveComposedCover)
					r.Get("/runtime", h.coverExtractRuntime)
					r.Post("/runtime/download", h.downloadCoverExtractRuntime)
					r.Get("/style", h.getCoverStyle)
					r.Put("/style", h.putCoverStyle)
				})
				r.Route("/media-organize", func(r chi.Router) {
					r.Get("/tasks", h.listMediaOrganizeTasks)
					r.Post("/tasks", h.createMediaOrganizeTask)
					r.Put("/tasks/{id}", h.updateMediaOrganizeTask)
					r.Delete("/tasks/{id}", h.deleteMediaOrganizeTask)
					r.Post("/tasks/{id}/plan", h.planMediaOrganizeTask)
					r.Get("/tasks/{id}/plan", h.getMediaOrganizePlan)
					r.Delete("/tasks/{id}/plan", h.deleteMediaOrganizePlan)
					r.Put("/tasks/{id}/plan/actions/{action_id}", h.updateMediaOrganizePlanAction)
					r.Delete("/tasks/{id}/plan/actions/{action_id}", h.deleteMediaOrganizePlanAction)
					r.Post("/tasks/{id}/plan/actions/batch-delete", h.batchDeleteMediaOrganizePlanActions)
					r.Post("/tasks/{id}/apply", h.applyMediaOrganizeTask)
					r.Post("/tasks/{id}/run", h.runMediaOrganizeTask)
					r.Post("/tasks/{id}/stop", h.stopMediaOrganizeTask)
					r.Get("/tasks/{id}/logs", h.getMediaOrganizeLogs)
					r.Get("/tasks/{id}/progress", h.getMediaOrganizeProgress)
					r.Get("/settings", h.getMediaOrganizeSettings)
					r.Put("/settings", h.updateMediaOrganizeSettings)
					r.Get("/guess-file", h.guessMediaOrganizeFile)
					r.Post("/test-tmdb", h.testMediaOrganizeTMDB)
					r.Get("/search-tmdb", h.searchMediaOrganizeTMDB)
					r.Post("/tasks/{id}/bindings", h.setMediaOrganizeBinding)
					// 番号匹配方案的规则设置（与 TMDB 方案并行、互斥）。
					r.Get("/jav-rules", h.getMediaOrganizeJavRules)
					r.Put("/jav-rules", h.updateMediaOrganizeJavRules)
					r.Post("/jav-preview", h.previewMediaOrganizeJavRules)
				})
				r.Route("/strm-scrape", func(r chi.Router) {
					r.Get("/settings", h.getStrmScrapeSettings)
					r.Put("/settings", h.updateStrmScrapeSettings)
					r.Get("/scope", h.getStrmScrapeScope)
					r.Put("/scope", h.updateStrmScrapeScope)
					r.Get("/scope/directories", h.listStrmScrapeScopeDirectories)
					r.Post("/run", h.runStrmScrape)
					r.Post("/stop", h.stopStrmScrape)
					r.Get("/progress", h.getStrmScrapeProgress)
					r.Get("/items", h.listStrmScrapeItems)
					r.Post("/refresh-index", h.refreshStrmScrapeIndex)
					r.Post("/rematch", h.rematchStrmScrapeItem)
					r.Post("/rescrape", h.rescrapeStrmScrapeItem)
					// 存量补抓：给已经刮过的作品补背景图 / 剧照 / 演员 / 完整 nfo。
					// 只补缺，不重写已有 nfo 的正文。
					r.Post("/backfill", h.backfillStrmScrape)
					r.Post("/mark-normal", h.markStrmScrapeNormal)
					r.Get("/poster", h.getStrmScrapePoster)
					// 「本地目录」源里的真实视频（mp4 / mkv …）—— 支持 Range，
					// 是纯视频库里「点一下就能播」的唯一出口（见 getStrmScrapeMedia）。
					r.Get("/media", h.getStrmScrapeMedia)
					// 详情抽屉：一张卡的元数据（标题/简介/演员/剧照/可播文件）。
					r.Get("/items/detail", h.getStrmScrapeItemDetail)
					// 抽屉里的「集数进度」轮询（只算逐集状态，不读元数据）。
					r.Get("/items/episodes", h.getStrmScrapeWallEpisodes)
					// 删除一部作品（电影一部 / 剧集整部）：本地作品目录 + 网盘对应目录。
					// 与番号墙那两条同一个套路：先 preview 看会删掉什么，确认后再 delete。
					// ⚠️ 这两条**会真的删本地文件与网盘目录**，前端必须先弹确认。
					r.Post("/items/delete-preview", h.previewTmdbWallDelete)
					r.Post("/items/delete", h.deleteTmdbWallDelete)

					// 海报墙挂的**本地目录**（不在任何 STRM 任务之下的媒体库目录）。
					// ⚠️ DELETE 只删注册项，**不碰磁盘**。
					r.Get("/local-dirs", h.listWallLocalDirs)
					r.Post("/local-dirs", h.createWallLocalDir)
					r.Put("/local-dirs/{id}", h.updateWallLocalDir)
					r.Delete("/local-dirs/{id}", h.deleteWallLocalDir)

					// 番号影片的海报墙（媒体类型 = 番号影片的任务）。与上面那套共用页面与
					// 服务，但数据源是本地媒体库目录，不碰 TMDB。
					r.Get("/jav-wall/items", h.listJavWallItems)
					r.Post("/jav-wall/refresh", h.refreshJavWall)
					// 「整档隐藏哪些一级目录」是**全局设置**，但入口在墙上（页头那个「全部目录」
					// 按钮），所以读写挂在这里；strm_task_id 只决定候选清单按哪个任务扫盘（0 = 不扫）。
					r.Get("/jav-wall/hidden-dirs", h.listJavWallHiddenDirs)
					r.Put("/jav-wall/hidden-dirs", h.updateJavWallHiddenDirs)
					// 「在线刮削」：打上游补齐缺的元数据（写回 json 与 nfo）。
					r.Post("/jav-wall/online-scrape", h.onlineScrapeJavWall)
					r.Get("/jav-wall/online-scrape/progress", h.getJavWallOnlineProgress)
					r.Get("/jav-wall/item", h.getJavWallItem)
					// 详情抽屉（番号那面）：演员带头像、剧照、标签、可播文件。
					r.Get("/jav-wall/item/detail", h.getJavWallItemDetail)
					r.Put("/jav-wall/item/meta", h.saveJavWallMeta)
					r.Post("/jav-wall/item/poster", h.saveJavWallPoster)
					r.Post("/jav-wall/item/rebuild", h.rebuildJavWallItem)
					r.Post("/jav-wall/item/refresh", h.refreshJavWallItem)
					// 删除一部：先 preview 看会删掉什么，确认后再 delete。
					// ⚠️ 这两条**会真的删本地文件与网盘目录**，前端必须先弹确认。
					r.Post("/jav-wall/item/delete-preview", h.previewJavWallDelete)
					r.Post("/jav-wall/item/delete", h.deleteJavWallItem)

					// 演员墙：把**所有**番号墙（每个番号任务 + 每个番号本地目录）上的演员
					// 聚起来。数据是墙上那些影片自己的侧车 / nfo，不是上游的演员库。
					// 详情要带 `key` 回来（演员 id 或 `name:<名字>`），所以走 query 而不是路径段
					// —— 名字里可能有空格 / 斜杠。
					r.Get("/jav-wall/actors", h.listJavWallActors)
					r.Get("/jav-wall/actor", h.getJavWallActorDetail)
					// TMDB 补充档案单独一条：它可以慢、可以失败，不该拖着详情一起等。
					r.Get("/jav-wall/actor/tmdb", h.getJavWallActorTMDB)
					// 资料档案（生日 / 出身 / 三围 / 头像）：avbase + JAVDB + 索引表拼出来的，
					// 同样单独一条 —— 它要打外站，慢和不通都是常态。
					r.Get("/jav-wall/actor/profile", h.getJavWallActorProfile)
					// 演员详情里那张 TMDB 人像的代理（image.tmdb.org 国内直连打不开）。
					r.Get("/jav-wall/actor/photo", h.getJavWallActorPhoto)
					// 用户**自己上传**的演员头像：三条共用一条路径，靠方法区分。
					// 存的是服务端重新编码后的 JPEG（`data/jav_actor_avatar/`），
					// 与上传时那台设备上的原文件无关 —— 换设备照样显示。
					r.Post("/jav-wall/actor/avatar", h.saveJavWallActorAvatar)
					r.Delete("/jav-wall/actor/avatar", h.deleteJavWallActorAvatar)
					r.Get("/jav-wall/actor/avatar", h.getJavWallActorAvatar)
				})
				r.Route("/automation", func(r chi.Router) {
					r.Get("/rules", h.listAutomationRules)
					r.Post("/rules", h.createAutomationRule)
					r.Put("/rules/{id}", h.updateAutomationRule)
					r.Delete("/rules/{id}", h.deleteAutomationRule)
					r.Post("/rules/{id}/toggle", h.toggleAutomationRule)
					r.Post("/rules/{id}/run", h.runAutomationRule)
					r.Post("/validate", h.validateAutomationRule)
					r.Get("/runs", h.listAutomationRuns)
					r.Post("/runs/clear", h.clearAutomationRuns)
					r.Get("/options", h.automationOptions)
				})
				r.Route("/fuse", func(r chi.Router) {
					r.Get("/status", h.fuseStatus)
					r.Put("/config", h.updateFuseConfig)
					r.Get("/read-cache", h.getFuseReadCache)
					r.Put("/read-cache", h.updateFuseReadCache)
					r.Post("/read-cache/clear", h.clearFuseReadCache)
					r.Get("/mounts", h.listFuseMounts)
					r.Post("/mounts", h.createFuseMount)
					r.Put("/mounts/{id}", h.updateFuseMount)
					r.Delete("/mounts/{id}", h.deleteFuseMount)
					r.Post("/mounts/{id}/mount", h.mountFuse)
					r.Post("/mounts/{id}/unmount", h.unmountFuse)
				})
			})
			// 番号（JAV）。
			//
			// 注册顺序纪律：静态段必须排在同位置的 {id} 之前，
			// 否则 "nodes" 会被当成一个 id。这里目前还没有 {id}，
			// 但 /config/nodes 与 /config 是同一层的兄弟，顺序一样要守住。
			r.Route("/jav", func(r chi.Router) {
				// ⚠️ **顺序**：这两条 `Use` 必须保持 javUserActivity 在前。
				// chi 的中间件按注册顺序入栈，而打点要在**鉴权之前**发生 ——
				// 「需要管理员权限」那种 401/403 **也是用户在操作**（会话过期、
				// 或在别处登录被顶掉）。把 javUserActivity 排到 requireAdmin 之后
				// 不会报错，只会静默少打点，所以这条顺序必须写在注释里。
				r.Use(h.javUserActivity)
				// 鉴权用 **PublicOrAdmin** 而不是 requireAdmin：`/config` 与
				// `/config/nodes*` 是「UI 配置由 store 下发」那一族，**不鉴权**
				// （见 router.go 上方 /public 分组的说明）。这里以前没有任何
				// 组级鉴权，各端点自己 `javReady` 一下就算 —— 加打点时顺带把整组
				// 收进 PublicOrAdmin 不是本次改动的一部分，别顺手加 requireAdmin：
				// 那会让番号页的基本配置读取对未登录者变成 401。
				//
				// 用户活动打点：后台三个 sweep 循环靠它避让（见 jav_activity.go）。
				// 挂在这一组的最外层 —— 任何一条新端点漏挂，后台就可能在用户正在搜
				// 的时候抢上游（那正是 2026-09-30 修的那个毛病）。

				r.Get("/config", h.getJavConfig)
				r.Put("/config", h.updateJavConfig)
				// 账号密码登录现在分两步：先取图形验证码，再带 captcha 提交登录。
				r.Post("/config/login/captcha", h.startJavLoginCaptcha)
				r.Post("/config/login", h.loginJav)
				// 第二种登录方式：直接贴 token（账号密码被封时的退路，见
				// jav/login_status.go 的 LoginWithToken）。与上面那条并列，
				// **不替代**它 —— 用户要求两种都留着。
				r.Post("/config/login-token", h.loginJavToken)
				// 退出登录：清掉 token 与密码。用户的诉求是「不想登了就退出来，
				// 少一个被上游风控盯上的理由」—— 清完之后后台那些请求也不再带登录身份。
				r.Post("/config/logout", h.logoutJav)
				r.Post("/config/test-connection", h.testJavConnection)
				// LTX 资源库单独一个测试端点：它走 FlareSolverr + 自建加密协议，
				// 失败原因与 JAVDB 那条完全不是一回事。
				r.Post("/config/test-ltx", h.testJavLTX)
				// 手动跑一页「LTX 目录 → 入库」。后台那条循环自己会跑，这个只是
				// 给「刚配好想立刻验一下」用的，一次一页、不自动轮询。
				r.Post("/ltx/catalog-step", h.ltxCatalogStep)
				r.Post("/config/nodes/test", h.testJavNodes)

				// 图片代理。上游封面是 XOR 混淆的、Content-Type 也是 octet-stream，
				// 直连显示不出来 —— 见 internal/jav/image.go。
				r.Get("/image", h.javImage)

				// 榜单
				r.Get("/rankings/hot", h.javHotRanking)
				r.Get("/rankings/top", h.javRanking(jav.RankingTop250))
				r.Get("/rankings/actors", h.javRanking(jav.RankingActor))

				// 搜索
				r.Get("/search", h.javSearch)
				// 按实体搜：演员 / 系列 / 片商 / 导演 / 清单。返回的是**实体候选**
				// （点一个进去才看作品），与上面那个「搜影片」是两条路。
				r.Get("/search/entities", h.javSearchEntities)
				// 某个实体的作品页（抓官网 HTML）。kind 是界面取值：
				// actor / series / maker / director / lists —— 清单在这里是**复数**，
				// 服务层会翻成上游的单数 `list`。
				r.Get("/entities/{kind}/{id}/movies", h.javEntityMovies)

				// 本地影库列表（影库页）
				r.Get("/movies", h.javLocalMovies)
				// ⚠️ by-number 必须排在同层的 {id} 之前：
				// 反过来的话 "by-number" 会被当成一个影片 id。
				r.Get("/movies/by-number", h.javMovieByNumber)
				r.Get("/movies/{id}", h.javMovieDetail)
				r.Post("/movies/{id}/ingest", h.javIngestMovie)
				// 后台跑的用户主动刷新（立刻返回；状态搭 ?local=1 的详情回去）。
				// 这两条都不在请求里跑长链（见 internal/jav/refresh.go）；
				// /ingest 自 2026-09-30 起也只抓详情、不跑补缺链，与它们的区别
				// 只剩「是否顺带刷新磁链与评论」。
				r.Post("/movies/{id}/refresh", h.javMovieRefresh)
				r.Post("/movies/{id}/magnets/refresh", h.javMovieRefreshMagnets)
				r.Get("/movies/{id}/magnets", h.javMovieMagnets)
				// 预览片地址现取：上游那份带限时签名，存的会过期。
				r.Get("/movies/{id}/preview-url", h.javMoviePreviewURL)
				// 手动推送：详情页推某一颗磁链，不依赖订阅。
				r.Post("/movies/{id}/push-magnet", h.javPushMagnet)
				r.Get("/movies/{id}/reviews", h.javMovieReviews)
				// 关联清单：点开那一档才拉，不在详情里（所以它是独立端点）。
				r.Get("/movies/{id}/related-lists", h.javMovieRelatedLists)
				// 清单里的影片：抓官网清单页 HTML（上游 API 没这个能力）。
				r.Get("/lists/{id}/movies", h.javListMovies)

				// 分享者（评论区里贴链接的人）。
				// ⚠️ followed 必须排在同层的 {id} 之前，否则 "followed" 会被当成一个用户 id
				// （/movies/by-number 那儿有一条同样的注释）。
				r.Get("/users/followed", h.javFollowedUsers)
				r.Get("/users/{id}/shares", h.javUserShares)
				r.Post("/users/{id}/follow", h.javFollowUser)
				r.Post("/users/{id}/unfollow", h.javFollowUser)

				// 演员
				r.Get("/actors/{id}/movies", h.javActorMovies)

				// 类别清单：订阅弹窗的「类别过滤」两个下拉的选项源。
				// 取自本地影库的 tags_json —— 与订阅的判定用的是同一份数据，
				// 所以不会出现「下拉里选得到、却没有任何影片能匹配」的空选项。
				r.Get("/categories", h.javCategories)

				// 订阅
				// ⚠️ completed-movies 必须排在 /subscriptions/{id} 之前，
				// 否则 "completed-movies" 会被当成一个订阅 id。
				r.Get("/subscriptions/completed-movies", h.javCompletedMovies)
				r.Get("/subscriptions", h.javListSubscriptions)
				r.Post("/subscriptions", h.javCreateSubscription)
				r.Get("/subscriptions/{id}", h.javGetSubscription)
				r.Put("/subscriptions/{id}", h.javUpdateSubscription)
				r.Delete("/subscriptions/{id}", h.javDeleteSubscription)
				r.Post("/subscriptions/{id}/status", h.javSetSubscriptionStatus)
				r.Post("/subscriptions/{id}/check", h.javCheckSubscription)
				// 检查是后台任务（见 jav_subscribe.go），跑完的结果靠这里轮询。
				r.Get("/subscriptions/{id}/check-status", h.javCheckStatus)
				r.Get("/subscriptions/{id}/candidates", h.javSubscriptionCandidates)
				r.Get("/subscriptions/{id}/runs", h.javSubscriptionRuns)
				r.Get("/subscriptions/{id}/movies", h.javSubscriptionMovies)
				r.Post("/subscriptions/{id}/movies/{movie_id}/skip", h.javSkipMovie)
				r.Post("/subscriptions/{id}/movies/{movie_id}/unskip", h.javUnskipMovie)

				// 推送
				r.Post("/subscriptions/{id}/auto-push", h.javAutoPush)
				r.Post("/subscriptions/{id}/movies/{movie_id}/subscribe", h.javSubscribeMovie)
				r.Post("/subscriptions/{id}/candidates/{candidate_id}/push", h.javPushCandidate)

				// 黑名单
				r.Get("/blacklist", h.javListBlacklist)
				r.Post("/blacklist", h.javAddBlacklist)
				// 加入黑名单那一刻记下来的影片快照（只读，给「黑名单」那一档点开看）
				r.Get("/blacklist/{id}/movies", h.javBlacklistMovies)
				r.Delete("/blacklist/{id}", h.javDeleteBlacklist)

				// 推送记录（下载记录页）
				r.Get("/push-records", h.javPushRecords)
				r.Get("/push-records/downloaders", h.javPushRecordDownloaders)
				r.Post("/push-records/batch-delete", h.javDeletePushRecords)
				r.Post("/push-records/{id}/repush", h.javRepushRecord)
				r.Post("/push-records/{id}/status", h.javSetPushRecordStatus)
				r.Delete("/push-records/{id}", h.javDeletePushRecord)

				// 媒体服务器与库同步
				r.Get("/servers", h.javListServers)
				r.Post("/servers", h.javAddServer)
				r.Put("/servers/{id}", h.javUpdateServer)
				r.Delete("/servers/{id}", h.javDeleteServer)
				r.Post("/servers/{id}/test", h.javTestServer)
				r.Post("/servers/{id}/sync", h.javSyncServer)
				r.Post("/sync", h.javSyncAll)
				r.Get("/sync/status", h.javSyncStatus)
				r.Get("/sync/schedule", h.javGetSyncSchedule)
				r.Put("/sync/schedule", h.javUpdateSyncSchedule)
				r.Get("/library/stats", h.javLibraryStats)
				r.Get("/library/items", h.javLibraryItems)
				r.Get("/library/lookup", h.javLibraryLookup)
			})

			r.Route("/tg-subscribe", func(r chi.Router) {
				// 配置
				r.Get("/config", h.getTGSubscribeConfig)
				r.Put("/config", h.updateTGSubscribeConfig)
				r.Post("/config/test", h.testTGSubscribeConnection)

				// 热门推荐（TMDB）
				r.Get("/tmdb/discover", h.tgDiscover)
				r.Get("/tmdb/search", h.tgSearch)
				r.Get("/tmdb/genres", h.tgGenres)
				r.Get("/tmdb/detail", h.tgDetail)
				r.Get("/poster", h.tgPoster)

				// 频道
				r.Get("/channels", h.listTGChannels)
				// 推荐频道：内置的候选清单，点了才会变成普通频道。放在 /channels/{id}
				// 之前注册，避免 "recommended" 被当成 id。
				r.Get("/channels/recommended", h.listRecommendedTGChannels)
				r.Post("/channels", h.createTGChannel)
				r.Put("/channels/{id}", h.updateTGChannel)
				r.Delete("/channels/{id}", h.deleteTGChannel)
				r.Post("/channels/{id}/test", h.testTGChannel)

				// 订阅
				r.Get("/subscriptions", h.listTGSubscriptions)
				r.Get("/subscriptions/by-tmdb", h.getTGSubscriptionByTMDB)
				// 批量改状态：「已订阅」页的批量操作。必须注册在 /subscriptions/{id}
				// 之前，否则 "status" 会被当成订阅 id。
				r.Post("/subscriptions/status", h.setTGSubscriptionStatusBatch)
				r.Get("/subscriptions/{id}", h.getTGSubscription)
				r.Post("/subscriptions", h.createTGSubscription)
				r.Put("/subscriptions/{id}", h.updateTGSubscription)
				r.Delete("/subscriptions/{id}", h.deleteTGSubscription)
				r.Post("/subscriptions/{id}/status", h.setTGSubscriptionStatus)
				r.Post("/subscriptions/{id}/reset", h.resetTGSubscription)
				// 搜这条订阅的历史帖（补增订前发过的内容）。手动触发、只落库不推送。
				r.Post("/subscriptions/{id}/search", h.searchTGHistory)
				// 拿片名去外部网盘搜索引擎搜磁力。同样手动触发、只落库不推送 ——
				// 它是「搜历史」的补充：那条只在已订阅的频道里翻，这条不受频道数限制。
				r.Post("/subscriptions/{id}/search-web", h.searchTGWeb)
				r.Get("/subscriptions/{id}/episodes", h.listTGSubscriptionEpisodes)

				// 画质方案
				r.Get("/quality-profiles", h.listTGQualityProfiles)
				r.Post("/quality-profiles", h.createTGQualityProfile)
				r.Put("/quality-profiles/{id}", h.updateTGQualityProfile)
				r.Delete("/quality-profiles/{id}", h.deleteTGQualityProfile)
				r.Post("/quality-preview", h.previewTGQuality)

				// 匹配历史
				r.Get("/records", h.listTGRecords)
				r.Get("/records/{id}", h.getTGRecord)
				r.Post("/records/{id}/push", h.pushTGRecord)
				r.Post("/records/{id}/ignore", h.ignoreTGRecord)
				r.Delete("/records", h.clearTGRecords)

				// 状态
				r.Get("/stats", h.getTGSubscribeStats)
				r.Get("/provider-summary", h.getTGProviderSummary)
			})

			// 搜索转存：关键词搜盘搜 + 把链接存进指定网盘。
			// 磁力/ed2k/http 等的提交走既有的 /files/offline-download/urls，
			// 这里只多两件离线下载没有的事：站点探活与 115 分享链的手工转存。
			r.Route("/search-transfer", func(r chi.Router) {
				r.Get("/site", h.searchTransferSite)
				r.Post("/search", h.searchTransferSearch)
				r.Get("/save-capabilities", h.searchTransferCapabilities)
				r.Post("/save-share", h.saveShareToAccount)
				// 「转存」tab 的批量提交：服务端按行判类型分派并逐条落记录。
				r.Post("/save-links", h.searchTransferSaveLinks)
				// 转存记录（搜索页与转存页共用一张表）。
				r.Get("/records", h.transferRecords)
				r.Post("/records/delete", h.deleteTransferRecords)
			})

			r.Post("/oauth/start", h.startOAuth)
			r.Get("/oauth/status/{session_id}", h.oauthStatus)
			r.Post("/oauth/confirm-received/{session_id}", h.oauthConfirmReceived)
			r.Post("/qr/start", h.startQRLogin)
			r.Post("/qr/poll", h.pollQRLogin)
		})
		r.Route("/files", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Use(h.requirePublicOrAdmin)
				r.Get("/list", h.listFiles)
				r.Get("/info", h.fileInfo)
				r.Get("/download", h.downloadFile)
				r.Head("/download", h.downloadFile)
			})
			r.Group(func(r chi.Router) {
				r.Use(h.requireAdmin)
				r.Delete("/delete", h.deleteFiles)
				r.Post("/move", h.moveFiles)
				r.Post("/copy", h.copyFiles)
				r.Put("/rename", h.renameFile)
				r.Get("/favorites", h.getFavorites)
				r.Put("/favorites", h.saveFavorites)
				r.Post("/name-align/preview", h.previewNameAlign)
				r.Post("/name-align/apply", h.applyNameAlign)
				r.Post("/create-folder", h.createFolder)
				r.Post("/upload-task", h.createUploadTask)
				r.Get("/upload/runtime", h.getUploadRuntime)
				r.Put("/upload/runtime", h.updateUploadRuntime)
				r.Get("/upload/tasks", h.listUploadTasks)
				r.Get("/upload/tasks/stream", h.streamUploadTasks)
				r.Get("/upload/tasks/{taskID}", h.getUploadTask)
				r.Post("/upload/tasks/{taskID}/pause", h.pauseUploadTask)
				r.Post("/upload/tasks/{taskID}/resume", h.resumeUploadTask)
				r.Delete("/upload/tasks/{taskID}", h.deleteUploadTask)
				r.Post("/upload/tasks/batch-pause", h.batchPauseUploadTasks)
				r.Post("/upload/tasks/batch-delete", h.batchDeleteUploadTasks)
				r.Route("/offline-download", func(r chi.Router) {
					r.Get("/capabilities", h.offlineDownloadCapabilities)
					r.Post("/urls", h.addOfflineURLs)
					r.Post("/torrent/prepare", h.prepareOfflineTorrent)
					r.Post("/torrent", h.addOfflineTorrent)
					r.Get("/tasks", h.listOfflineDownloadTasks)
					r.Post("/tasks/refresh", h.refreshOfflineDownloadTasks)
					r.Post("/tasks/batch-delete", h.batchDeleteOfflineDownloadTasks)
					r.Delete("/tasks/{taskID}", h.deleteOfflineDownloadTask)
				})
			})
		})
	})

	davLog := apiLog
	if d.Logs != nil {
		davLog = d.Logs.For(logx.ModuleWebDAV)
	}
	davSrv := dav.New(dav.Deps{
		Logs:         davLog,
		Files:        d.Files,
		Playback:     d.Playback,
		Accounts:     d.Accounts,
		Configs:      d.Configs,
		Cache:        d.Cache,
		Settings:     d.Settings,
		DataDir:      d.DataDir,
		TempRegistry: d.Uploads.TempRegistry(),
	})

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err) // 编译期内嵌，理论上不会失败
	}
	r.Handle("/*", spaHandler(sub))

	return davBypass(davSrv, r)
}

// chi 不认 WebDAV 方法，/dav 须在外层旁路
func davBypass(dav http.Handler, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dav" || strings.HasPrefix(r.URL.Path, "/dav/") {
			dav.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func spaHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))
	index, _ := fs.ReadFile(fsys, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if upath == "" {
			upath = "index.html"
		}
		if _, statErr := fs.Stat(fsys, upath); statErr == nil {
			setStaticCacheHeader(w, upath)
			fileServer.ServeHTTP(w, r)
			return
		}
		if _, statErr := fs.Stat(fsys, upath+".gz"); statErr == nil {
			serveCompressedAsset(w, r, fsys, upath)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method != http.MethodHead {
			_, _ = w.Write(index)
		}
	})
}

func serveCompressedAsset(w http.ResponseWriter, r *http.Request, fsys fs.FS, upath string) {
	compressed, err := fsys.Open(upath + ".gz")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer compressed.Close()
	info, err := compressed.Stat()
	if err != nil {
		http.Error(w, "静态资源读取失败", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Content-Type", staticContentType(upath))
	w.Header().Set("Vary", "Accept-Encoding")
	if acceptsGzip(r.Header.Get("Accept-Encoding")) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, compressed)
		}
		return
	}

	if r.Method == http.MethodHead {
		return
	}
	reader, err := gzip.NewReader(compressed)
	if err != nil {
		http.Error(w, "静态资源解压失败", http.StatusInternalServerError)
		return
	}
	defer reader.Close()
	_, _ = io.Copy(w, reader)
}

func setStaticCacheHeader(w http.ResponseWriter, upath string) {
	if strings.HasPrefix(upath, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
}

func staticContentType(name string) string {
	if contentType := mime.TypeByExtension(path.Ext(name)); contentType != "" {
		return contentType
	}
	switch path.Ext(name) {
	case ".mjs", ".js":
		return "text/javascript; charset=utf-8"
	case ".wasm":
		return "application/wasm"
	default:
		return "application/octet-stream"
	}
}

func acceptsGzip(header string) bool {
	wildcard := false
	for _, value := range strings.Split(header, ",") {
		parts := strings.Split(strings.TrimSpace(value), ";")
		coding := strings.ToLower(strings.TrimSpace(parts[0]))
		quality := 1.0
		for _, parameter := range parts[1:] {
			key, raw, found := strings.Cut(strings.TrimSpace(parameter), "=")
			if !found || !strings.EqualFold(key, "q") {
				continue
			}
			parsed, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				quality = 0
			} else {
				quality = parsed
			}
		}
		if coding == "gzip" {
			return quality > 0
		}
		if coding == "*" {
			wildcard = quality > 0
		}
	}
	return wildcard
}
