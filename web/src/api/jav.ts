import { http } from "./client";
import type {
  JavCheckTriggerResult,
  JavCommentShare,
  JavConfig,
  JavConfigInput,
  JavConnectionResult,
  JavEntity,
  JavEntityKind,
  JavListResult,
  JavMovieCard,
  JavMovieDetail,
  JavPushRecord,
  JavPushRecordFilter,
  JavPushResult,
  JavRankingKind,
  JavRankingResult,
  JavFollowedUser,
  JavRelatedList,
  JavReview,
  JavUserSharesResult,
  JavRun,
  JavSearchResult,
  JavServer,
  JavSubscription,
  JavSubscriptionInput,
  JavSubMovie,
  JavSyncStatus,
  JavTestConnectionResult,
  JavBlacklistEntry,
  JavCandidate,
  JavCompletedMovie,
} from "@/types/jav";

const BASE = "/jav";

/** 把可选参数拼成查询串，空值一律不拼 —— 拼一个 `&type=` 出去会让后端多做一次判断。 */
function q(params: Record<string, string | number | undefined | null>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const text = search.toString();
  return text ? `?${text}` : "";
}

// ————————————————————— 配置 —————————————————————

export function fetchJavConfig() {
  return http.get<JavConfig>(`${BASE}/config`);
}

export function saveJavConfig(input: JavConfigInput) {
  return http.put<JavConfig>(`${BASE}/config`, input);
}

/** JAVDB 账号密码登录第一步：取一张图形验证码（image 是可直接给 <img> 用的 data URL）。 */
export interface JavLoginCaptcha {
  challenge_id: string;
  image: string;
  expires_in: number;
}

/**
 * 取登录图形验证码。
 *
 * 2026-12 起 JAVDB 登录强制图片验证码：先取图，用户看清后把答案连同
 * challenge_id 一起提交给 loginJav。上游的 captcha_key 留在服务端，这里拿不到也不需要。
 */
export function fetchJavLoginCaptcha() {
  return http.post<JavLoginCaptcha>(`${BASE}/config/login/captcha`, {});
}

/** JAVDB 账号密码登录第二步：提交账号、密码与图形验证码。验证码一次性，失败要重新取图。 */
export function loginJav(username: string, password: string, challengeId: string, captcha: string) {
  return http.post<{ ok: boolean; masked: string }>(`${BASE}/config/login`, {
    username,
    password,
    challenge_id: challengeId,
    captcha,
  });
}

/** 「用 Token 登录」的结果。`verified=false` 说明存下来了但这次没验成。 */
export interface JavTokenLoginResult {
  ok: boolean;
  verified: boolean;
  masked: string;
  username?: string;
  user_id?: number;
  message?: string;
  status: string;
  latency_ms: number;
}

/**
 * 第二种登录方式：粘贴 token（`authorization: Bearer …` 里的那一串）。
 *
 * 后端会拿它真打一次 Top250（唯一必须登录的接口）才回成功 —— 不是「格式对就算」。
 * 账号密码登录被封掉之后，这条路仍然可用：token 是独立签发的。
 */
export function loginJavWithToken(token: string) {
  return http.post<JavTokenLoginResult>(`${BASE}/config/login-token`, { token });
}

/**
 * 退出登录：清掉 token 与密码。
 *
 * 「不想登了」是真实需求：只要库里留着 token，后台的订阅检查 / 磁链补扫 /
 * 详情补缺就会一直带着登录身份打上游，而用户在界面上看不见、也关不掉。
 * 清完之后每个请求都不再带 authorization，榜单/搜索/磁链/刮削自动改走官网页面。
 */
export function logoutJav() {
  return http.post<JavConfig>(`${BASE}/config/logout`, {});
}

export function testJavConnection() {
  return http.post<JavTestConnectionResult>(`${BASE}/config/test-connection`, {});
}

export function testJavNodes() {
  return http.post<{ results: JavConnectionResult[] }>(`${BASE}/config/nodes/test`, {});
}

/**
 * 探活 LTX 资源库。
 *
 * 与 testJavConnection 分开：它走 trawl + 自建加密协议，
 * 失败原因是另一套（没配 trawl / 人机验证过期 / 协议变了）。
 *
 * `trawlUrl` 传表单里的**草稿值**，服务端用它建临时客户端测试，不写库 ——
 * 这样「填完地址直接点测试」测的就是刚填的那个，而不是库里那份空的。
 */
export function testJavLTX(trawlUrl?: string) {
  return http.post<{ ok: boolean; message: string; total: number }>(
    `${BASE}/config/test-ltx`,
    trawlUrl ? { trawl_url: trawlUrl } : {},
  );
}

// ————————————————————— 榜单 / 搜索 / 影库 —————————————————————

export function fetchJavRanking(
  kind: JavRankingKind,
  options: { type?: string; typeValue?: string; page?: number } = {},
) {
  const path =
    kind === "actor"
      ? "actors"
      : kind === "top250"
        ? "top"
        : "hot";
  const params: Record<string, string | number | undefined> = { page: options.page };
  // 三个榜单都要带 type，但语义不同：
  //   日/周/月 + 演员榜 → 内容分类 '0'..'3'
  //   Top250            → 上游的 type 参数：all / video_type / year（配 type_value）
  params.type = options.type;
  if (kind === "top250") params.type_value = options.typeValue;
  if (kind === "daily" || kind === "weekly" || kind === "monthly") {
    params.period = kind;
  }
  return http.get<JavRankingResult>(
    `${BASE}/rankings/${path}${q(params)}`,
  );
}

export function searchJav(params: {
  keyword: string;
  type: string;
  filter?: string;
  year?: string;
  sort?: string;
  dir?: string;
  page?: number;
  /**
   * 只在这批「有 LTX 链接的影片」里搜（LTX tab 那个搜索框）。
   *
   * 与 fetchJavLocalMovies 的 `ltx` 是同一个参数名、同一个语义（后端落在
   * has_ltx 那一列上）—— 所以 LTX 页里搜出来的永远是 LTX 页的那批片，
   * 不会因为搜索突然扩大到全库。
   */
  ltx?: string;
}, signal?: AbortSignal) {
  return http.get<JavSearchResult>(
    `${BASE}/search${q({
      q: params.keyword,
      type: params.type,
      filter: params.filter,
      year: params.year,
      sort: params.sort,
      dir: params.dir,
      page: params.page,
      ltx: params.ltx,
    })}`,
    undefined,
    signal,
  );
}

export function fetchJavLocalMovies(params: {
  keyword?: string;
  type?: string;
  year?: string;
  tag?: string;
  sort?: string;
  dir?: string;
  page?: number;
  page_size?: number;
  /** 传 true 只列「有 LTX 链接的影片」（影库旁边那个 LTX tab 用）。 */
  ltx?: string;
}) {
  return http.get<JavListResult>(`${BASE}/movies${q(params)}`);
}

/**
 * 取影片详情。
 *
 * `local` 传 true 时走**只读本地**的模式：毫秒级返回，缺的字段就是空
 * （简介 / 中文标题 / 磁链 / 评论）。详情页首屏用它 —— 先显示本地已有的，
 * 缺的由后台补（服务端在 local 模式下会把这部排进补缺队列），隔几秒再拉一次。
 *
 * 不传 local 是老的同步语义：该抓就抓，可能要等好几秒。留给「重新获取」那种
 * 用户明确要等的场景。
 */
export function fetchJavMovie(id: string, refresh = false, local = false) {
  return http.get<JavMovieDetail>(
    `${BASE}/movies/${encodeURIComponent(id)}${q({
      refresh: refresh ? 1 : undefined,
      local: local ? 1 : undefined,
    })}`,
  );
}

/**
 * 让后台把这部**完整重新获取**一遍（**立刻返回**）。
 *
 * 为什么要后台：这条链要打好几个上游（JAVDB 详情 + 磁链两个站 + 评论），
 * 实测最坏两分钟 —— 挂在按钮上会被中间层的读超时切掉（「请求失败 (502)」）。
 *
 * 返回的 `state` 是**当前**状态（running / ok / failed，空 = 没跑过）：
 * `queued: false` 表示已经在跑了（去重），**不是错误**。
 * 结果靠轮询 `GET /movies/{id}?local=1` 里的 `refresh_state` 看。
 */
export function refreshJavMovie(id: string) {
  return http.post<{ queued: boolean; state: string; error?: string }>(
    `${BASE}/movies/${encodeURIComponent(id)}/refresh`, {});
}

/** 让后台**重抓**这部片的磁链（立刻返回）。与上面同形。 */
export function refreshJavMovieMagnets(id: string) {
  return http.post<{ queued: boolean; state: string; error?: string }>(
    `${BASE}/movies/${encodeURIComponent(id)}/magnets/refresh`, {});
}

/**
 * 现取一个**新鲜**的预览片播放地址。
 *
 * 不能拿详情里那份 `preview_video_url` 直接播：它是上游签发的**限时**地址
 * （带 sign / t 签名），实测十几个小时之后上游就回 `ExpiredSignature`，
 * 而库里那份可能是几天前抓的 —— 拿它去播就是一帧不出的黑屏。
 */
export async function fetchJavPreviewURL(id: string) {
  const res = await http.get<{ url: string }>(`${BASE}/movies/${encodeURIComponent(id)}/preview-url`);
  return res?.url ?? "";
}

export function fetchJavMagnets(id: string, refresh = false, local = false) {
  return http.get<{ items: JavMovieDetail["magnets"]; pending?: boolean }>(
    `${BASE}/movies/${encodeURIComponent(id)}/magnets${q({
      refresh: refresh ? 1 : undefined,
      local: local ? 1 : undefined,
    })}`,
  );
}

/**
 * 取评论。
 *
 * 响应里还带着 **`shares`**（评论区分享）—— 那一档与评论共用同一份数据
 * （分享就是从评论正文里提链接出来的），所以补评论时顺手把分享算好。
 * 详情首屏瘦身之后，那一档就靠这里拿分享。
 */
export function fetchJavReviews(id: string, page = 1) {
  return http.get<{ items: JavReview[]; total: number; shares: JavCommentShare[] }>(
    `${BASE}/movies/${encodeURIComponent(id)}/reviews${q({ page })}`,
  );
}


export function fetchJavActorMovies(actorId: string) {
  return http.get<{ items: JavMovieCard[] }>(
    `${BASE}/actors/${encodeURIComponent(actorId)}/movies`,
  );
}

/**
 * 按实体搜：演员 / 系列 / 片商 / 导演 / 清单。
 *
 * 返回的是**实体候选**，不是影片 —— 点一个进去才看它的作品
 * （见 fetchJavEntityMovies）。与 searchJav 是两条路：
 *
 *   searchJav        上游 `type=movie`，返回影片，本地过滤/排序/分页；
 *   searchJavEntities 上游 `type=<实体>`，返回人 / 系列 / 片单。
 *
 * 没有分页参数：上游对这个接口的 limit / page 都不生效（固定 20 条、
 * 翻第 2 页还是第 1 页那 20 条，实测 2026-10-26）。界面上按
 * 「一屏候选、点一个进去」设计。
 */
export function searchJavEntities(keyword: string, type: JavEntityKind | string) {
  return http.get<{ items: JavEntity[] }>(
    `${BASE}/search/entities${q({ q: keyword, type })}`,
  );
}

/**
 * 取某个实体的作品（一页 40 部）。
 *
 * 走的是**官网作品页的 HTML 抓取**（上游 API 没有「按实体 id 取影片」的能力，
 * `/v1/actors/{id}/movies` 那类路径全是 404）。所以它比别的接口慢：一次实打实的
 * 网页请求。与清单页是同一条路，kind 只决定 URL 那一段。
 *
 * `total` 只有清单给（页眉写着「共 N 部影片」），其余四档恒为 0 ——
 * 那一档要一直翻到空页才知道到底了。
 */
export function fetchJavEntityMovies(kind: JavEntityKind | string, id: string, page: number) {
  return http.get<{ items: JavMovieCard[]; total: number }>(
    `${BASE}/entities/${encodeURIComponent(kind)}/${encodeURIComponent(id)}/movies${q({ page })}`,
  );
}

// ————————————————————— 订阅 —————————————————————

export function fetchJavSubscriptions(params: {
  status?: string;
  target_type?: string;
  keyword?: string;
  page?: number;
  page_size?: number;
} = {}) {
  return http.get<{ items: JavSubscription[]; total: number }>(
    `${BASE}/subscriptions${q(params)}`,
  );
}

/** 「已完成」那一档：推送成功过的影片。 */
/**
 * 「已完成」那一档：推送成功过的影片。
 *
 * sort 取 code / created / resource / done（番号 / 创建时间 / 资源时间 / 完成时间），
 * dir 传 "asc" 为正序，其余（含不传）为倒序。服务端按白名单认，认不出来就用默认排序。
 */
export function fetchJavCompletedMovies(
  params: { page?: number; page_size?: number; sort?: string; dir?: "asc" | "desc" } = {},
) {
  return http.get<{ items: JavCompletedMovie[]; total: number }>(
    `${BASE}/subscriptions/completed-movies${q(params)}`,
  );
}

export function createJavSubscription(input: JavSubscriptionInput) {
  return http.post<JavSubscription>(`${BASE}/subscriptions`, input);
}

export function updateJavSubscription(id: number, input: JavSubscriptionInput) {
  return http.put<JavSubscription>(`${BASE}/subscriptions/${id}`, input);
}

export function deleteJavSubscription(id: number) {
  return http.del<{ ok: boolean }>(`${BASE}/subscriptions/${id}`);
}

export function setJavSubscriptionStatus(id: number, status: string) {
  return http.post<{ ok: boolean }>(`${BASE}/subscriptions/${id}/status`, { status });
}

/**
 * 排一轮订阅检查（**立刻返回**）。
 *
 * 为什么不是同步的：这一轮实测 7 秒 ~ 707 秒（演员订阅要翻作品表 + 逐部抓详情 +
 * 逐部判磁链），远超本项目的 90 秒请求超时（client.ts 的 defaultRequestTimeoutMs）。
 * 挂在按钮上的后果不只是「界面报超时」—— 前端 abort 会把后端那一轮一起掐死
 * （写库用的是同一个 ctx），候选落不下去，下一轮还得从头跑。
 *
 * 所以与「重新获取」同形：返回**当前状态快照**（queued 表示这次有没有真的排上，
 * false = 已经在跑了，**不是错误**），之后轮询 fetchJavCheckStatus。
 */
export function checkJavSubscription(id: number) {
  return http.post<JavCheckTriggerResult>(`${BASE}/subscriptions/${id}/check`, {});
}

/** 读这一轮检查的状态。state 为空 = 没点过 / 已过期 / 后端重启过，前端据此停止轮询。 */
export function fetchJavCheckStatus(id: number) {
  return http.get<JavCheckTriggerResult>(`${BASE}/subscriptions/${id}/check-status`);
}

export function fetchJavCandidates(
  id: number,
  params: {
    run_id?: number;
    movie_id?: string;
    matched?: number;
    push_ok?: number;
    untried?: number;
    limit?: number;
    offset?: number;
  } = {},
) {
  return http.get<{ items: JavCandidate[]; total: number }>(
    `${BASE}/subscriptions/${id}/candidates${q(params)}`,
  );
}

export function fetchJavRuns(id: number, limit = 20) {
  return http.get<{ items: JavRun[] }>(
    `${BASE}/subscriptions/${id}/runs${q({ limit })}`,
  );
}

/**
 * 手动推送：推详情页上的**某一颗磁链**，不依赖订阅。
 *
 * 目标是「番号相关设置」里的默认推送目标；记录落在推送记录表的 subscription_id=0
 * （那张表本来就把 0 定义成「手动推送」），所以下载记录页看得到，网盘下完之后
 * 状态也会照常回写 —— 如果这部片在某条订阅里，那条订阅里它的状态会变成已完成。
 */
/**
 * 手动推一颗链接到网盘。
 *
 * 字段叫 `uri` 而不是 `magnet`：详情页的磁链 tab 与「评论区分享」档都用它，
 * 后者还会出现 ed2k 链接（服务端按链接自己的 scheme 判通道能力）。
 */
export function pushJavMagnet(
  movieId: string,
  input: { uri: string; name?: string; size_text?: string; source?: string },
) {
  return http.post<JavPushResult>(
    `${BASE}/movies/${encodeURIComponent(movieId)}/push-magnet`,
    input,
  );
}

/**
 * 取含这部影片的清单。
 *
 * 独立于详情：那一档是点开表头才加载的，打开详情不该顺带打一次上游。
 */
export function fetchJavRelatedLists(id: string) {
  return http.get<{ items: JavRelatedList[] }>(
    `${BASE}/movies/${encodeURIComponent(id)}/related-lists`,
  );
}

/**
 * 取某个清单里的影片（一页 40 部）。
 *
 * 走的是**官网清单页的 HTML 抓取** —— 上游 API 没有「按清单 id 取影片」的能力，
 * 按清单名去搜又是模糊匹配影片标题（搜「驾驶双马尾」会返回标题里含「双马尾」的
 * 无关片子）。所以这一档比别的接口慢：一次实打实的网页请求。
 */
export function fetchJavListMovies(id: string, page: number) {
  return http.get<{ items: JavMovieCard[]; total: number }>(
    `${BASE}/lists/${encodeURIComponent(id)}/movies?page=${page}`,
  );
}

/**
 * 取某位分享者分享过的影片（按影片聚合）。
 *
 * 是**本地聚合** —— 上游没有「按用户查他发过的评论」的接口（实测四个候选路径全是
 * 404）。所以它只覆盖评论已入库的影片，弹窗里会写明这一点。
 */
export function fetchJavUserShares(userId: number, page = 1) {
  return http.get<JavUserSharesResult>(`${BASE}/users/${userId}/shares${q({ page })}`);
}

/** 取关注过的分享者（订阅页「用户」那一档）。 */
export function fetchJavFollowedUsers() {
  return http.get<{ items: JavFollowedUser[] }>(`${BASE}/users/followed`);
}

/** 关注一个分享者。幂等。 */
export function followJavUser(userId: number, username: string) {
  return http.post<{ ok: boolean }>(`${BASE}/users/${userId}/follow`, { username });
}

/** 取关。幂等。 */
export function unfollowJavUser(userId: number) {
  return http.post<{ ok: boolean }>(`${BASE}/users/${userId}/unfollow`, {});
}

export function fetchJavSubscriptionMovies(id: number) {
  return http.get<{ items: JavSubMovie[] }>(`${BASE}/subscriptions/${id}/movies`);
}

export function setJavMovieSkip(id: number, movieId: string, skip: boolean) {
  const action = skip ? "skip" : "unskip";
  return http.post<{ ok: boolean }>(
    `${BASE}/subscriptions/${id}/movies/${encodeURIComponent(movieId)}/${action}`,
    {},
  );
}

export function autoPushJavSubscription(id: number, force = false) {
  return http.post<JavPushResult>(`${BASE}/subscriptions/${id}/auto-push`, { force });
}

export function subscribeJavMovie(id: number, movieId: string) {
  return http.post<JavPushResult>(
    `${BASE}/subscriptions/${id}/movies/${encodeURIComponent(movieId)}/subscribe`,
    {},
  );
}

export function pushJavCandidate(id: number, candidateId: number) {
  return http.post<JavPushResult>(
    `${BASE}/subscriptions/${id}/candidates/${candidateId}/push`,
    {},
  );
}

// ————————————————————— 黑名单 —————————————————————

export function fetchJavBlacklist(targetType = "") {
  return http.get<{ items: JavBlacklistEntry[] }>(
    `${BASE}/blacklist${q({ target_type: targetType })}`,
  );
}

export function addJavBlacklist(input: {
  target_type: string;
  target_id?: string;
  target_url?: string;
  target_name: string;
  reason?: string;
  /** 从哪条订阅点进来的。后端靠它算「加入这一刻符合条件的影片」快照。 */
  subscription_id?: number;
}) {
  return http.post<{ id: number }>(`${BASE}/blacklist`, input);
}

export function deleteJavBlacklist(id: number) {
  return http.del<{ ok: boolean }>(`${BASE}/blacklist/${id}`);
}

/**
 * 一条黑名单**加入时**记下来的影片快照。
 *
 * 读的是条目里存的那份历史记录，不是现算 —— 拉黑之后这些片全部变成不合格，
 * 现算只会是空集。
 */
export function fetchJavBlacklistMovies(id: number) {
  return http.get<{ items: JavMovieCard[] }>(`${BASE}/blacklist/${id}/movies`);
}

// ————————————————————— 推送记录 —————————————————————

export function fetchJavPushRecords(filter: JavPushRecordFilter = {}) {
  return http.get<{ items: JavPushRecord[]; total: number }>(
    `${BASE}/push-records${q({ ...filter })}`,
  );
}

export function fetchJavPushRecordDownloaders() {
  return http.get<{ items: string[] }>(`${BASE}/push-records/downloaders`);
}

export function repushJavRecord(id: number) {
  return http.post<JavPushResult>(`${BASE}/push-records/${id}/repush`, {});
}

export function setJavRecordStatus(id: number, status: string) {
  return http.post<{ ok: boolean }>(`${BASE}/push-records/${id}/status`, { status });
}

export function deleteJavRecord(id: number) {
  return http.del<{ ok: boolean }>(`${BASE}/push-records/${id}`);
}

export function deleteJavRecords(ids: number[]) {
  return http.post<{ deleted: number }>(`${BASE}/push-records/batch-delete`, { ids });
}

// ————————————————————— 媒体服务器与库同步 —————————————————————

export function fetchJavServers() {
  return http.get<{ items: JavServer[] }>(`${BASE}/servers`);
}

export function addJavServer(input: {
  name: string;
  url: string;
  api_key: string;
  type: string;
}) {
  return http.post<{ id: number }>(`${BASE}/servers`, input);
}

export function updateJavServer(id: number, input: Record<string, unknown>) {
  return http.put<{ ok: boolean }>(`${BASE}/servers/${id}`, input);
}

export function deleteJavServer(id: number) {
  return http.del<{ ok: boolean }>(`${BASE}/servers/${id}`);
}

export function testJavServer(id: number) {
  return http.post<JavConnectionResult>(`${BASE}/servers/${id}/test`, {});
}

export function syncJavServer(id: number) {
  return http.post<{
    server_id: number;
    name: string;
    ok: boolean;
    items: number;
    codes: number;
    message: string;
  }>(`${BASE}/servers/${id}/sync`, {});
}

export function syncJavAll() {
  return http.post<{ ok: boolean; message: string }>(`${BASE}/sync`, {});
}

export function fetchJavSyncStatus() {
  return http.get<JavSyncStatus>(`${BASE}/sync/status`);
}

export function fetchJavSyncSchedule() {
  return http.get<{
    enabled: boolean;
    /** 每天这些时刻刷新；非空时优先于 cron。 */
    times: string[];
    cron: string;
    next_run_at: string;
    last_run_at: string;
    status: string;
    message: string;
  }>(`${BASE}/sync/schedule`);
}

/**
 * 保存定时刷新计划。
 *
 * `times` 传 `undefined` = 不改时间点；传空数组 = 清空时间点、回到 cron。
 * 这两种意图在后端是分开的（nil vs 空片），所以这里也不能把空数组顺手吞成 undefined。
 */
export function saveJavSyncSchedule(enabled: boolean, times: string[] | undefined, cron: string) {
  return http.put<{ ok: boolean }>(`${BASE}/sync/schedule`, { enabled, times, cron });
}

export function fetchJavLibraryStats() {
  return http.get<import("@/types/jav").JavLibraryStats>(`${BASE}/library/stats`);
}

export function lookupJavLibrary(code: string) {
  return http.get<{
    items: Array<{
      server_id: number;
      server_name: string;
      item_id: string;
      code: string;
      title: string;
      path: string;
      resolution: number;
      has_quality: boolean;
      size_bytes: number;
      synced_at: string;
    }>;
  }>(`${BASE}/library/lookup${q({ code })}`);
}

export type { JavPushRecord, JavPushResult };

/**
 * 取「类别过滤」两个下拉的选项：本地影库里出现过的全部标签。
 *
 * 取自本地库而不是上游的标签接口 —— 订阅的类别判定读的是库里的 tags_json，
 * 选项也得来自同一处，否则会出现「下拉里选得到、却没有任何影片能匹配」的空选项。
 * 列表随影库同步增长，所以面板里给了「刷新」。
 */
export function fetchJavCategories() {
  return http.get<{ items: string[] }>(`${BASE}/categories`);
}

/**
 * 把上游封面地址转成本地图片代理地址。
 *
 * 必须走代理，不能让浏览器直接 src 上游 —— 两个原因（见 internal/jav/image.go）：
 *   1. JAVDB 的封面是 XOR 混淆的，直连显示出来是花屏；
 *   2. CDN 给的 Content-Type 是 binary/octet-stream，浏览器不当图片渲染。
 *
 * 空串原样返回，让 <img v-if> 能正常跳过。
 */
export function javImageURL(raw: string | undefined | null): string {
  const url = (raw ?? "").trim();
  if (!url) return "";
  // 已经是本地代理地址或 data: 的不重复包一层。
  if (url.startsWith("/api/") || url.startsWith("data:")) return url;
  return `/api/jav/image?url=${encodeURIComponent(url)}`;
}
