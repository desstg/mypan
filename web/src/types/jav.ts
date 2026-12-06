/**
 * 番号（JAV）模块的前端类型。
 *
 * 字段名与 Go 侧 DTO 一一对应（snake_case），不做驼峰转换 ——
 * 转换层是另一处会漂移的地方，而接口返回的就是这个形状。
 */

/** 影片卡片。列表、榜单、搜索结果共用。 */
export interface JavMovieCard {
  id: string;
  number: string;
  title: string;
  origin_title: string;
  /**
   * 别站补来的**中文标题**（missav / airav 那类站给的），空 = 没补到。
   *
   * 与 `title` 并存、**不覆盖它**：`title` 是 JAVDB 的口径（实测大面积是日文）。
   * 展示时的回落由前端做：`title_zh || title || origin_title`。
   */
  title_zh: string;
  cover_url: string;
  thumb_url: string;
  javbus_cover: string;
  /** 服务端算好的封面回落值（cover_url → javbus_cover → thumb_url）。 */
  cover: string;
  duration: number;
  release_date: string;
  score: number;
  tags: string[];
  magnets_count: number;
  type: string;
  in_library: boolean;
}

/** 影片详情。比卡片多出简介、演员、磁链等。 */
export interface JavMovieDetail extends JavMovieCard {
  summary: string;
  review: string;
  director_name: string;
  maker_name: string;
  publisher_name: string;
  series_name: string;
  series_id: string;
  preview_video_url: string;
  preview_images: string[];
  actors: JavActor[];
  magnets: JavMagnet[];
  /** 「LTX 链接」那一档：LTX 资源库的链接 + 评论区里标了 LTX 的分享。 */
  comment_shares: JavCommentShare[];
  /**
   * 这部片的 LTX 链接**还在后台查询**，当前列表为空但会自己长出来。
   *
   * 详情页打开时只读缓存、不现查（那样要等 trawl 一秒多，叠在首屏上很慢），
   * 所以「空」有两种含义：真的没有、以及还没查。前端据此显示「正在获取…」。
   */
  ltx_pending: boolean;
  /** 含这部影片的清单。 */
  related_lists: JavRelatedList[];
  /**
   * **本地存着的**评论条数 —— 「评论」那一档表头上的数字用它。
   *
   * 不用 reviews_count：那是上游报的总数，可能几百条，而这一档实际翻得出来的
   * 只有本地这批，表头写个翻不到的数就是骗人。
   */
  comments_count: number;
  has_cn_sub: boolean;
  /** 上游有没有在线播放源（详情页那个「在线」角标）。 */
  can_play: boolean;
  relative_movies: JavRelativeMovie[];
  reviews_count: number;
  /**
   * 「重新获取」后台任务的状态：running / ok / failed，空串 = 没点过 / 已过期 / 重启过。
   *
   * 服务端**只在 `?local=1` 那条路上**填它（详情页首屏与轮询都走那条），
   * 所以它搭着本来就要发的轮询回来，零额外请求。
   */
  refresh_state?: string;
  /** 上一次「重新获取」失败的原因（成功后为空）。 */
  refresh_error?: string;
}

/**
 * 「评论区分享」里的一条：用户评论正文里贴出来的链接。
 *
 * 由服务端从评论正文现算（不落库），所以没有 id —— 用 uri 当 key。
 */
export interface JavCommentShare {
  /** 链接原文（磁链或 ed2k），推送时原样提交，一个字符都不改写。 */
  uri: string;
  kind: "magnet" | "ed2k";
  name: string;
  size_text: string;
  size_bytes: number;
  /** 是不是认出了体积。「没认出」和「体积是 0」是两回事。 */
  has_size: boolean;
  /** 评论日期，YYYY-MM-DD。 */
  date: string;
  /** 分享者用户名，空串时显示「匿名」。 */
  sharer: string;
  sharer_id: number;
  /** 去掉链接之后的评论正文。 */
  comment: string;
  resolution: string;
  resolution_badge: string;
  uncensored: boolean;
  subtitle: boolean;
  /**
   * 这一条是 **LTX 修复版**。
   *
   * 判据是服务端 `quality.LTXMarked`：链接自带的文件名（磁链 `dn=` / ed2k 第 3 段）、
   * 展示名、以及**评论正文**任一出现独立的 `ltx` 都算。与自动挑选那颗候选
   * 用的是同一个函数，所以「界面上标着 LTX」与「订阅会挑它」永远一致。
   */
  ltx: boolean;
  /**
   * 这一条来自 **LTX 资源库**（而不是评论区 / 磁链表）。
   *
   * 界面上据此挂一颗「LTX 库」来源角标 —— 用户要能分辨「站方收录的」
   * 与「某个用户贴的」，这两者的可信度和新鲜度不是一回事。
   *
   * 它也是 LTX 判定走哪一档的依据：库来源**一律算 LTX**
   * （整站都是修复版，文件名未必带 `_LTX_`），评论 / 磁链表才靠文件名判。
   */
  from_ltx_lib?: boolean;
}

/**
 * 「某位分享者分享过的影片」里的一部。
 *
 * 是「他的评论里贴过链接的那些评论所属的影片」，**本地聚合** ——
 * 上游没有「按用户查他发过的评论」的接口，所以覆盖范围 = 评论已入库的影片。
 */
export interface JavUserShare extends JavMovieCard {
  /** 他在这一部下贴出来的链接，原样给 —— 弹窗里每一条都要能直接复制/推送。 */
  links: JavCommentShare[];
}

/** 分享者弹窗的一页。 */
export interface JavUserSharesResult {
  username: string;
  items: JavUserShare[];
  /** 他分享过的影片**总部数**（不只这一页）。 */
  total: number;
  has_more: boolean;
}

/** 「用户」那一档里关注的分享者。 */
export interface JavFollowedUser {
  user_id: number;
  username: string;
  /** 他贴过链接的评论条数（与点进去看到的影片数同源）。 */
  share_count: number;
  created_at: string;
}

/** 「关联清单」里的一条。 */
export interface JavRelatedList {
  id: string;
  name: string;
  movies_count: number;
}

export interface JavActor {
  id: string;
  name: string;
  avatar_url: string;
  /**
   * 上游的性别码：`1` 是男优，其余（含缺省 `0`）是女优。
   *
   * 只用来在演员列表里给男优加一枚「男」标记 —— 列表是按上游顺序排的
   * （女演员在前、男优在后），满屏人名没有标记看不出谁是谁。
   * 榜单接口（JavRankingResult）也会带上它。
   */
  gender: number;
}

/** 磁链。角标由服务端算好，前端只负责画。 */
export interface JavMagnet {
  btih: string;
  name: string;
  magnet: string;
  size_text: string;
  size_bytes: number;
  date: string;
  /** 档位名「高清 / 超清」，没有信号时为空串。分档，与订阅排序共用一套判定。 */
  resolution: string;
  /** 磁链卡片上那颗清晰度胶囊的文案：4K / UHD / HD，没有信号时为空串。 */
  resolution_badge: string;
  uncensored: boolean;
  subtitle: boolean;
  edited: boolean;
  /**
   * 这颗是 LTX 版。判据与订阅挑选同源（quality.LTXMarked，看文件名/展示名）。
   *
   * 详情页据此把**带 LTX 标记的**从「磁力链接」挪去「LTX 链接」那一档 ——
   * 是不是 LTX 不该取决于它从哪个站抓来（2026-12-01 用户要求）。
   */
  ltx: boolean;
  source_label: string;
  codec_label: string;
  tracker_count: number;
  /** **这一颗**已经推送到网盘并下载完成。逐颗算，不是「这部片推成功过」。 */
  pushed: boolean;
  /** **这一颗**已提交、还在网盘下载。提交到下载完成之间可能有好几分钟。 */
  pushing: boolean;
}

export interface JavReview {
  id: number;
  username: string;
  score: number;
  content: string;
  status_title: string;
  watched_count: number;
  likes_count: number;
  liked: boolean;
  created_at: string;
}

/** 一次搜索的结论。 */
export interface JavSearchResult {
  items: JavMovieCard[];
  total: number;
  page: number;
  /** upstream = 打的是 JAVDB 全站；local = 上游不可用、回落到了本地库。 */
  source: "upstream" | "local";
  /** 回落时给用户的一句解释，正常时为空。 */
  notice: string;
  /**
   * 按演员搜时反查出来的演员 id / 名字，供「订阅该演员」按钮建订阅。
   *
   * 反查不出来时是空串 —— 那时不显示按钮，好过订错人。
   */
  actor_id: string;
  actor_name: string;
}

export interface JavListResult {
  items: JavMovieCard[];
  total: number;
  page: number;
  page_size: number;
  total_page: number;
}

/**
 * 按实体搜出来的一个候选（演员 / 系列 / 片商 / 导演 / 清单）。
 *
 * 这**不是**影片 —— 点进去才看这个实体的作品。与 JavMovieCard 是两回事，
 * 别为了省一个类型把它们塞进同一个数组。
 */
export interface JavEntity {
  id: string;
  name: string;
  /**
   * 它是什么：`actor` / `series` / `maker` / `director` / `lists`。
   *
   * 清单这里是**复数** `lists`（界面口径，全模块统一），上游用的单数是服务层
   * 翻译的细节，前端不必知道。
   */
  kind: JavEntityKind;
  /** 头像。只有演员有，而且必须过 javImageURL（上游是 XOR 混淆的）。 */
  avatar_url: string;
  /** 这个实体有多少部作品。清单读 movies_count、其余读 videos_count，后端已归一。 */
  count: number;
  /** 清单的可见性（open / private），其余档为空串。 */
  privacy: string;
  /** 上游性别码：1 = 男优。只有演员有值。 */
  gender: number;
}

/** 能被「按实体搜」的几档。清单是 `lists`（界面口径）。 */
export type JavEntityKind = "actor" | "series" | "maker" | "director" | "lists";

/** 榜单种类。 */
export type JavRankingKind = "top250" | "daily" | "weekly" | "monthly" | "actor";

export interface JavRankingResult {
  movies: JavMovieCard[];
  actors: JavActor[];
  /**
   * 这一档的总条数。
   *
   * 日/周/月榜是**整榜条数**（官网一次给全，实测固定 60），服务端按 20 一页切片 ——
   * 分页器靠它算总页数。以前没有这个字段，前端只能拿「这页拿满了没」去猜，
   * 60 条 20 一页时会算出 4 页、多出一个空页。
   */
  total?: number;
  /**
   * 这批数据从哪来：`upstream`（移动端 API）/ `site`（官网页面，未登录时的降级）。
   *
   * 未登录时榜单其实来自官网页面 —— 每档只有一页（实测 60 条），
   * 界面要把这件事说出来，否则看着像「今天榜单就这么点片子」。
   */
  source?: string;
  /** 降级时给用户看的一句话说明。 */
  notice?: string;
}

/** 订阅的目标类型。 */
export type JavTargetType = "movie" | "online" | "actor" | "list";

/** 界面上的三档下载模式。 */
export type JavMode = "strict" | "upgrade" | "predownload";

export interface JavSubscription {
  id: number;
  target_type: JavTargetType;
  target_id: string;
  target_url: string;
  target_name: string;
  status: "active" | "paused" | "completed";
  /** 卡片封面：影片订阅给影片封面，演员订阅给头像。 */
  cover: string;
  thumb: string;
  number: string;
  release_date: string;
  /** 由 download_mode + pre_download 合成的展示值。 */
  mode: JavMode;
  download_mode: "strict" | "upgrade";
  pre_download: boolean;
  /** 把影片评论区里分享的链接也纳入自动推送的候选。默认关。 */
  include_comment_links: boolean;
  /**
   * 评论区里的 **LTX 资源**怎么挑：`""` 不启用 / `"prefer"` 优先 / `"only"` 仅 LTX。
   *
   * 与 `include_comment_links` 正交，但**有前提**：必须同时勾了「破解」质量
   * 且开着评论区链接，后端才认（quality.normalizeLTXMode 会把不满足前提的归成 `""`）。
   *
   * 什么是 LTX、怎么判，见 `JavCommentShare.ltx` 的注释（判据只有一份，没有开关）。
   *
   * 三态字符串而不是两个 bool：「二选一 + 都不选」本身就是三态。
   */
  ltx_mode: string;
  qualities: string[];
  min_size_mb: number | null;
  max_size_mb: number | null;
  max_file_count: number | null;
  release_date_from: string;
  release_date_to: string;
  expiry_days: number | null;
  categories: string[];
  exclude_categories: string[];
  enabled: boolean;
  target_account_id: number;
  target_parent_id: string;
  target_display_path: string;
  push_provider: string;
  subfolder_mode: "none" | "code" | "title";
  last_checked_at: string;
  last_push_at: string;
  completed_at: string;
  last_error: string;
  /** 这一轮检查匹配到多少条。 */
  matched_count: number;
  /** **成功到网盘**的影片数（去重）。只数离线任务已完成的，刚提交还在下的不算。 */
  pushed_count: number;
  /** 已提交、**还在网盘下载**的影片数。跟 pushed_count 一起看才说明白「推了、还在下」。 */
  pending_count: number;
  created_at: string;
}

export interface JavSubscriptionInput {
  id?: number;
  target_type: string;
  target_id: string;
  target_url?: string;
  target_name: string;
  download_mode: string;
  pre_download: boolean;
  /** 把影片评论区里分享的链接也纳入自动推送的候选。默认关。 */
  include_comment_links: boolean;
  /** LTX 策略，见 JavSubscription.ltx_mode。不传 = 不改 / 新增时为空。 */
  ltx_mode?: string;
  qualities: string[];
  min_size_mb?: number | null;
  max_size_mb?: number | null;
  max_file_count?: number | null;
  release_date_from?: string;
  release_date_to?: string;
  expiry_days?: number | null;
  categories?: string[];
  exclude_categories?: string[];
  enabled: boolean;
  target_account_id?: number;
  target_parent_id?: string;
  target_display_path?: string;
  push_provider?: string;
  subfolder_mode?: string;
}

/** 候选资源。拒收原因同时给原始码与人话版本。 */
export interface JavCandidate {
  id: number;
  movie_id: string;
  movie_number: string;
  movie_title: string;
  magnet_name: string;
  magnet_uri: string;
  size_text: string;
  size_bytes: number;
  release_date: string;
  quality_tags: string[];
  /** [清晰度, 破解, 体积]，按字典序比较。 */
  resource_score: number[];
  matched: boolean;
  push_ok: boolean;
  predownload: boolean;
  attempted: boolean;
  rejection_reasons: string[];
  rejection_reasons_text: string[];
  /** 档位名「高清 / 超清」。 */
  resolution: string;
  /** 角标文案：4K / UHD / HD。与磁链卡片同一套判定。 */
  resolution_badge: string;
  uncensored: boolean;
  subtitle: boolean;
  source_label: string;
  codec_label: string;
  /** 这颗资源来自**影片评论区的用户分享**，而不是 JAVBUS 磁链表。 */
  from_comment: boolean;
  /**
   * 这颗资源是 **LTX 修复版**。
   *
   * 判据是服务端 `quality.LTXMarked`：链接自带的文件名（磁链 `dn=` / ed2k 第 3 段）、
   * 展示名、以及**评论正文**（仅评论来源）任一出现独立的 `ltx` 都算。正文也算是因为
   * 大量分享者只在正文写「最新 LTX 模型」、链接名保持原样（用户 2026-10-27 改口，
   * 且明确不加开关）。不参与打分，只决定「LTX 优先 / 仅 LTX」这两条策略挑不挑它。
   */
  ltx: boolean;
}

export interface JavCheckResult {
  run_id: number;
  matched_count: number;
  rejected_count: number;
  movies: number;
  candidates: JavCandidate[];
  message: string;
}

/**
 * 触发一轮检查（POST /subscriptions/{id}/check）与查它状态
 * （GET /subscriptions/{id}/check-status）**同一个形状**。
 *
 * 检查是后台任务（实测一轮 7 秒 ~ 707 秒，见 api/jav.ts 的注释），所以触发端点
 * 不再回 CheckResult，而是回这份状态快照；跑完的结论靠轮询拿。
 *
 * `state` 为空串 = 没点过 / 已过期 / 后端重启过 —— 前端据此把「匹配中」收掉
 * 并停止轮询（与影片详情的 refresh_state 同一套读法）。
 */
export interface JavCheckTriggerResult {
  /** 这次有没有真的排上。false = 已经在跑了（去重），**不是错误**。 */
  queued?: boolean;
  state: string;
  error?: string;
  /** 本轮匹配到的**影片**数（「检：N」那个数）。还在跑 / 失败时为 0。 */
  matched_count: number;
  run_id: number;
}

export interface JavRun {
  id: number;
  subscription_id: number;
  trigger_type: string;
  status: string;
  matched_count: number;
  rejected_count: number;
  error: string;
  started_at: string;
  finished_at: string;
}

/** 「已完成」那一档的一条：一部推送成功过的影片。 */
export interface JavCompletedMovie extends JavMovieCard {
  subscription_id: number;
  subscription_name: string;
  target_type: string;
  pushed_at: string;
  sub_status: string;
}

/** 「关联影片」里的一条。 */
export interface JavRelativeMovie {
  id: string;
  number: string;
  /** 竖版小图。上游给的就是竖图，用 3:2 的框会裁掉大半。 */
  thumb: string;
  in_library: boolean;
}

/** 演员/清单订阅弹窗里的一部影片。 */
export interface JavSubMovie extends JavMovieCard {
  sub_status: "active" | "completed" | "skipped";
  /** 过不过本订阅自己的条件（日期窗/清晰度/类别/黑名单…）。判据与检查同一个调用。 */
  eligible: boolean;
  /** 不合条件的原因，人话版本。同一部片可能同时踩几条。 */
  reject_text: string[];
}

export interface JavBlacklistEntry {
  id: number;
  target_type: string;
  target_id: string;
  target_name: string;
  reason: string;
  created_at: string;
  /**
   * 加入这条黑名单时记下来的影片数（快照）。0 = 当时没取到
   * （迁移之前的老条目，或拉黑时上游不通）。
   */
  movies_count: number;
}

export interface JavPushResult {
  ok: boolean;
  message: string;
  record_id: number;
  task_id: string;
  movie_id: string;
  magnet: string;
  size_text: string;
}

/** 下载记录页的一行。 */
export interface JavPushRecord {
  id: number;
  magnet: string;
  name: string;
  size_text: string;
  movie_id: string;
  code: string;
  title: string;
  cover: string;
  status: "pending" | "pushed" | "failed";
  downloader: string;
  target_path: string;
  error: string;
  subscription_id: number;
  pushed_at: string;
  created_at: string;
  hd: boolean;
  uncensored: boolean;
  /** 这条资源来自**影片评论区的用户分享**。存下来的历史事实，不是现算的。 */
  from_comment: boolean;
}

export interface JavPushRecordFilter {
  status?: string;
  downloader?: string;
  keyword?: string;
  from?: string;
  to?: string;
  page?: number;
  limit?: number;
}

/** 媒体服务器。api_key 是只写的，这里只有 has_api_key。 */
export interface JavServer {
  id: number;
  name: string;
  url: string;
  type: "emby" | "jellyfin";
  enabled: boolean;
  has_api_key: boolean;
  last_sync_at: string;
  last_status: string;
  last_error: string;
  item_count: number;
  code_count: number;
}

export interface JavLibraryStats {
  servers: Array<{
    server_id: number;
    name: string;
    type: string;
    url: string;
    item_count: number;
    code_count: number;
    distinct_codes: number;
    last_sync_at: string;
    last_status: string;
    last_error: string;
  }>;
  total_distinct_codes: number;
  total_items: number;
  movies_with_code: number;
  movies_without_code: number;
  /**
   * 角标真的会标成「已入库」的影片数。
   *
   * 与 total_distinct_codes 不是一回事：那个数的是媒体库里的番号（可能有番号
   * 本地压根没有影片记录），这个数的是本地的影片。
   */
  in_library_movies: number;
}

export interface JavConnectionResult {
  ok: boolean;
  message: string;
  latency_ms: number;
  detail?: string;
}

export interface JavTestConnectionResult {
  javdb: JavConnectionResult;
  javbus: JavConnectionResult;
  logged_in: boolean;
}

export interface JavAPINode {
  name: string;
  base: string;
}

/** 番号相关设置。密码与 token 从不回传，只有 has_* 标记。 */
export interface JavConfig {
  enabled: boolean;

  username: string;
  has_password: boolean;
  has_token: boolean;
  /**
   * 真实的登录状态：ok / unverified / invalid / banned / error / unknown。
   *
   * **不要用 has_token 当状态判据** —— 「有 token」和「token 还能用」是两件事，
   * 老版本把它们混为一谈，于是 token 被上游作废之后界面照旧写着「正常」。
   */
  login_status: string;
  /** 上面那个状态的中文说法（后端给，直接显示即可）。 */
  login_status_text: string;
  /** 上游原话（如「帳號已被禁用：…」），不是空话术。 */
  login_message: string;
  last_login_at: string;
  /** 最近一次**真实校验** token 的时刻（成功或失败都会刷新）。 */
  login_checked_at: string;

  api_base: string;
  api_nodes: JavAPINode[];
  javbus_base: string;
  /**
   * JAVDB **官网**地址（与 api_base 是两个域名）。
   *
   * 只有「清单里的影片」与「演员/系列/片商/导演的作品」两档用得上 ——
   * 它们都得抓官网 HTML（上游 API 没有「按 id 取作品」的接口）。
   * 空串表示用内置默认（镜像域名 javdb580.com）。
   */
  site_base: string;
  /**
   * LTX 资源库（详情页「LTX 链接」那一档的数据源）。
   *
   * 它没有账号密码，认身份用的是「同步码」；取数据要过 Cloudflare +
   * Turnstile 人机验证，所以必须有 trawl。
   */
  ltx_base: string;
  /** 同步码配没配过。**同步码本身从不回传**，所以只有这个布尔。 */
  ltx_has_sync_code: boolean;
  /** trawl 服务地址（过 Cloudflare + Turnstile 用）。空 = 这一档不可用。 */
  ltx_trawl_url: string;
  /** trawl 配没配 —— 没配时这一档整体不可用。 */
  ltx_ready: boolean;
  use_proxy: boolean;
  /** 用户自己配了代理并且开着（仅供开关回显）。 */
  proxy_ready: boolean;
  /** 实际会走的那条路：具体地址 / 系统代理（…） / 直连。 */
  effective_proxy: string;
  min_interval_ms: number;
  request_gap_ms: number;
  /** 图片间隔（毫秒）：封面 / 剧照那条通道。与 request_gap_ms 分开，见设置页说明。 */
  image_gap_ms: number;
  timeout_sec: number;
  retry: number;

  sub_check_enabled: boolean;
  sub_daily_times: string[];
  sub_check_interval_min: number;
  sub_sync_enabled: boolean;
  sub_sync_times: string[];
  sub_push_batch: number;
  sub_concurrency: number;
  sub_retry_enabled: boolean;
  sub_interval_min_sec: number;
  sub_interval_max_sec: number;
  sub_timeout_sec: number;
  /** 推送成功后要不要在资源所在目录写 `<番号>.json`（元数据侧车）。 */
  sidecar_enabled: boolean;
  /** 后台把库里已有的元数据回写进本地侧车 json（默认开，不请求上游）。 */
  sidecar_sync_enabled: boolean;
  /** 后台给「从没抓过详情」的影片补详情（默认关：会持续几小时占用上游通道）。 */
  detail_backfill_enabled: boolean;
  /** 详情回填每轮的时间预算（分钟）。到点收手，剩下的留给下一轮。 */
  detail_backfill_budget_min: number;


  default_account_id: number;
  default_parent_id: string;
  default_display_path: string;
  default_push_provider: string;

  library_sync_enabled: boolean;
  /**
   * 每天这些时刻刷新（HH:MM，已排序）。
   *
   * **优先于 library_cron**：非空就按它触发，空才退回 cron。
   * 老用户的库里只有 cron，所以升级后不会突然改变行为。
   */
  library_times: string[];
  library_cron: string;
  /** 由服务端按时间点（没有则按 cron）算出来的下次触发时间，算不出时为空串。 */
  library_next_run_at: string;
  library_last_run_at: string;
  library_sync_status: string;
  library_sync_message: string;
}

export interface JavConfigInput {
  enabled?: boolean;
  username?: string;
  /** 留空 = 不修改。凭据从不回传，所以「清空」这个意图表达不出来。 */
  password?: string;
  token?: string;
  api_base?: string;
  javbus_base?: string;
  site_base?: string;
  use_proxy?: boolean;
  min_interval_ms?: number;
  request_gap_ms?: number;
  image_gap_ms?: number;
  timeout_sec?: number;
  retry?: number;
  sub_check_enabled?: boolean;
  sub_daily_times?: string[];
  sub_check_interval_min?: number;
  sub_sync_enabled?: boolean;
  sub_sync_times?: string[];
  sub_push_batch?: number;
  sub_concurrency?: number;
  sub_retry_enabled?: boolean;
  sub_interval_min_sec?: number;
  sub_interval_max_sec?: number;
  sub_timeout_sec?: number;
  sidecar_enabled?: boolean;
  sidecar_sync_enabled?: boolean;
  detail_backfill_enabled?: boolean;
  detail_backfill_budget_min?: number;
  default_account_id?: number;
  default_parent_id?: string;
  default_display_path?: string;
  default_push_provider?: string;
  library_sync_enabled?: boolean;
  library_times?: string[];
  library_cron?: string;
}

export interface JavSyncStatus {
  running: boolean;
  trigger: string;
  started_at: string;
  finished_at: string;
  message: string;
  servers: Array<{
    server_id: number;
    name: string;
    ok: boolean;
    items: number;
    codes: number;
    message: string;
  }>;
}

/** 搜索框的类型下拉，与源码 base.html 的类型选择一致。 */
export const JAV_SEARCH_TYPES = [
  { value: "all", label: "全部" },
  { value: "number", label: "番号" },
  { value: "actor", label: "演员" },
  { value: "series", label: "系列" },
  { value: "maker", label: "片商" },
  { value: "director", label: "导演" },
  { value: "lists", label: "清单" },
] as const;

/** 影库页的筛选档位。 */
export const JAV_TYPE_FILTERS = [
  { value: "", label: "筛选 全部" },
  { value: "0", label: "有码" },
  { value: "1", label: "无码" },
  { value: "2", label: "欧美" },
  { value: "3", label: "FC2" },
] as const;

/**
 * 榜单的内容分类胶囊。
 *
 * 日/周/月榜与演员榜都是这四档，但**演员榜不给 FC2**：上游 `type=3` 是静默
 * 回落成 `type=0` 的（实测返回有码那份名单，连 md5 都一样），给了会显示
 * 「有码的名单挂在 FC2 标签下」。
 *
 * 没有「全部」这一档 —— 官网的 `t=` 是必填的，缺省就是有码。
 */
export const JAV_RANK_TYPE_TABS = [
  { value: "0", label: "有码" },
  { value: "1", label: "无码" },
  { value: "2", label: "欧美" },
  { value: "3", label: "FC2" },
] as const;

/**
 * Top250 的分类/年份下拉。
 *
 * 上游把「分类」和「年份」做成同一个 `type` 参数的两种取值，所以界面是一个下拉：
 * 空 → `type=all`；0..3 → `type=video_type&type_value=<值>`；
 * 四位年份 → `type=year&type_value=<年份>`。翻译见 `javTopTypeParams`。
 */
export function javTopTypeOptions(now = new Date().getFullYear()) {
  const years: { value: string; label: string }[] = [];
  // 2008 是源站 Top250 的起点，与内网那套一致。
  for (let y = now; y >= 2008; y--) years.push({ value: String(y), label: String(y) });
  return [
    { value: "", label: "全部" },
    { value: "0", label: "有码" },
    { value: "1", label: "无码" },
    { value: "2", label: "欧美" },
    { value: "3", label: "FC2" },
    ...years,
  ];
}

/** 把 Top250 下拉选中的值翻成上游的 (type, type_value) 那一对。 */
export function javTopTypeParams(value: string): { type: string; typeValue: string } {
  const v = String(value ?? "").trim();
  if (v === "") return { type: "all", typeValue: "" };
  if (["0", "1", "2", "3"].includes(v)) return { type: "video_type", typeValue: v };
  return { type: "year", typeValue: v };
}

/**
 * 订阅弹窗里可勾选的质量。
 *
 * `exclusive: true` 的那几项之间是**互斥**的（选了高清就选不了超清，反之亦然），
 * 与「字幕 / 破解」这种可叠加的正交条件不同。这一条是**上游源码就有的**规则 ——
 * 源码弹窗里写的是「无 / 高清 / 超清 只能选一个；字幕、破解可叠加」，
 * 我们的后端判定与它一致（`Tags.Has` 是蕴含关系：超清蕴含高清），
 * 所以这里必须跟着互斥，否则会出现「同时勾了高清和超清」这种既多余、
 * 又让人以为能筛出「刚好 1080p」的错觉。
 */
export const JAV_QUALITY_OPTIONS = [
  { value: "hd", label: "高清", exclusive: true },
  { value: "uhd", label: "超清", exclusive: true },
  { value: "subtitle", label: "字幕", exclusive: false },
  { value: "uncensored", label: "破解", exclusive: false },
] as const;

/** 互斥的那几档（分辨率）。判定与渲染都读它，别各写一份。 */
export const JAV_EXCLUSIVE_QUALITIES: readonly string[] = JAV_QUALITY_OPTIONS.filter(
  (q) => q.exclusive,
).map((q) => q.value);

export const JAV_DOWNLOAD_MODES = [
  { value: "strict", label: "严格模式" },
  { value: "upgrade", label: "洗版模式" },
  { value: "predownload", label: "预下载" },
] as const;

export const JAV_SUBFOLDER_MODES = [
  { value: "code", label: "按番号（SSIS-001/）" },
  { value: "title", label: "按片名" },
  { value: "none", label: "不建子目录" },
] as const;

/**
 * LTX 策略的两颗胶囊。**二选一**，且都可以不选（= 不启用）。
 *
 * 唯一前提是「勾了破解质量」—— 那两条判据在 `JavSubscribePanel.vue` 的
 * `ltxAvailable` 里，后端同一个判据在 `quality.normalizeLTXMode`。
 *
 * ⚠️ 2026-12-01 起**不再要求「评论区链接」开关**：LTX 已独立成「LTX 链接」
 * 那一档，候选来自 LTX 资源库，与评论那条路无关。
 */
export const JAV_LTX_MODES = [
  { value: "prefer", label: "LTX 优先" },
  { value: "only", label: "仅 LTX" },
] as const;

/** 把 download_mode + pre_download 合成三档，与后端 SubscriptionMode 同一套规则。 */
export function javModeOf(downloadMode: string, preDownload: boolean): JavMode {
  if (downloadMode === "upgrade") return "upgrade";
  if (preDownload) return "predownload";
  return "strict";
}

/** 把三档拆回正交的两个字段。 */
export function javModeToFields(mode: string): {
  download_mode: string;
  pre_download: boolean;
} {
  if (mode === "upgrade") return { download_mode: "upgrade", pre_download: false };
  if (mode === "predownload") return { download_mode: "strict", pre_download: true };
  return { download_mode: "strict", pre_download: false };
}

export function javTargetLabel(targetType: string): string {
  switch (targetType) {
    case "movie":
      return "影片订阅";
    case "online":
      return "在线订阅";
    case "actor":
      return "演员订阅";
    case "list":
      return "清单订阅";
    default:
      return targetType;
  }
}

export function javStatusLabel(status: string): string {
  switch (status) {
    case "active":
      return "订阅中";
    case "paused":
      return "已暂停";
    case "completed":
      return "已完成";
    case "skipped":
      return "已跳过";
    default:
      return status;
  }
}

