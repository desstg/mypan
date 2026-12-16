<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";
import AppButton from "@/components/base/AppButton.vue";
import AppInput from "@/components/base/AppInput.vue";
import AppModal from "@/components/base/AppModal.vue";
import AppSelect from "@/components/base/AppSelect.vue";
import AccountFolderField from "@/components/admin/AccountFolderField.vue";
import FolderPickerModal from "@/components/file/FolderPickerModal.vue";
import SectionTabBar from "@/components/admin/SectionTabBar.vue";
import SettingsBoolSegment from "@/components/admin/SettingsBoolSegment.vue";
import SettingsCard from "@/components/admin/SettingsCard.vue";
import SettingsRow from "@/components/admin/SettingsRow.vue";
import SettingsRowLabel from "@/components/admin/SettingsRowLabel.vue";
import { getApiErrorMessage } from "@/api/client";
import {
  addJavServer,
  deleteJavServer,
  fetchJavConfig,
  fetchJavLoginCaptcha,
  fetchJavLibraryStats,
  fetchJavServers,
  fetchJavSyncSchedule,
  loginJav,
  loginJavWithToken,
  logoutJav,
  saveJavConfig,
  syncJavAll,
  testJavConnection,
  testJavNodes,
  testJavLTX,
  testJavServer,
  type JavLoginCaptcha,
} from "@/api/jav";
import { useAccountsStore } from "@/stores/accounts";
import { useConfirm } from "@/composables/useConfirm";
import { useSettingsPageDirty } from "@/composables/useSettingsPageDirty";
import { bindSettingsPanelExpose } from "@/composables/useSettingsForm";
import { toast } from "@/composables/useToast";
import type { JavConfig, JavServer, JavLibraryStats } from "@/types/jav";

/**
 * 「番号相关设置」面板。
 *
 * 对照 emby.png 与源码的设置页，分四个子 tab：
 *   番号开关 / 数据源 / 媒体服务器 / 下载记录（记录在另一个组件里，由抽屉挂载）。
 *
 * 保存走抽屉底部的统一按钮（bindSettingsPanelExpose），子 tab 里不各放一个。
 */
const emit = defineEmits<{ changed: [] }>();

const accountsStore = useAccountsStore();
const { showConfirm } = useConfirm();
const pickerOpen = ref(false);

/** 默认推送目标的展示串：账号名 + 目录。 */
const defaultTargetText = computed(() => {
  if (!draft.default_account_id) return "";
  const account = accountsStore.accounts.find((a) => a.id === draft.default_account_id);
  return `${account?.name ?? `账号 ${draft.default_account_id}`} · ${draft.default_display_path || "/"}`;
});

function onTargetPicked(payload: { accountId: number; parentId: string; path: string }) {
  draft.default_account_id = payload.accountId;
  draft.default_parent_id = payload.parentId;
  draft.default_display_path = payload.path || "/";
  pickerOpen.value = false;
}

const TAB_SWITCH = "switch";
const TAB_SOURCE = "source";
const TAB_MEDIA = "media";

const TABS = [
  { key: TAB_SWITCH, label: "番号开关" },
  { key: TAB_SOURCE, label: "数据源" },
  { key: TAB_MEDIA, label: "媒体服务器" },
];

const tab = ref(TAB_SWITCH);
const visited = ref<Record<string, boolean>>({ [TAB_SWITCH]: true, [TAB_SOURCE]: true, [TAB_MEDIA]: true });

const loading = ref(false);
const saving = ref(false);
const testing = ref(false);
const loggingIn = ref(false);
/** 图形验证码登录弹层：第一步取图（captchaInfo），第二步带用户输入提交。 */
const captchaOpen = ref(false);
const captchaInfo = ref<JavLoginCaptcha | null>(null);
const captchaCode = ref("");
const captchaLoading = ref(false);
const captchaSubmitting = ref(false);
const captchaError = ref("");
/** tokenLoggingIn 是「用 Token 登录」的进行中状态（会真打一次 Top250，慢一点）。 */
const tokenLoggingIn = ref(false);
/** loggingOut 是「退出登录」的进行中状态。 */
const loggingOut = ref(false);
/** testingLtx 是 LTX 那一档「测试连接」的进行中状态（握手 + 取一次目录）。 */
const testingLtx = ref(false);
const loaded = ref(false);
const baseline = ref("");

const config = ref<JavConfig | null>(null);

/**
 * 草稿的本地类型：所有字段必填。
 *
 * 不直接用 JavConfigInput —— 它的字段全是可选的（那是 PATCH 语义：没传就是不改），
 * 直接拿来当表单绑定的类型会让每个 v-model 都变成 `T | undefined`，
 * 而输入框要的是「有值」。
 */
type JavDraft = {
  enabled: boolean;
  ltx_base: string;
  ltx_sync_code: string;
  ltx_trawl_url: string;
  username: string;
  password: string;
  token: string;
  api_base: string;
  javbus_base: string;
  site_base: string;
  use_proxy: boolean;
  min_interval_ms: number;
  request_gap_ms: number;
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
  sidecar_enabled: boolean;
  sidecar_sync_enabled: boolean;
  detail_backfill_enabled: boolean;
  detail_backfill_budget_min: number;
  default_account_id: number;
  default_parent_id: string;
  default_display_path: string;
  default_push_provider: string;
  library_sync_enabled: boolean;
  /**
   * 每天这些时刻刷新（HH:MM）。**优先于 library_cron** —— 有值就按它触发。
   * 与订阅那两组「时间胶囊」同源，保存时由后端补零、去重、排序。
   */
  library_times: string[];
  library_cron: string;
};

const draft = reactive<JavDraft>({
  enabled: true,
  username: "",
  password: "",
  token: "",
  api_base: "",
  javbus_base: "",
  site_base: "",
  ltx_base: "",
  ltx_sync_code: "",
  ltx_trawl_url: "",
  use_proxy: true,
  min_interval_ms: 500,
  request_gap_ms: 1000,
  image_gap_ms: 200,
  timeout_sec: 20,
  retry: 3,
  sub_check_enabled: false,
  sub_daily_times: [],
  sub_check_interval_min: 120,
  sub_sync_enabled: false,
  sub_sync_times: [],
  sub_push_batch: 5,
  sub_concurrency: 2,
  sub_retry_enabled: true,
  sub_interval_min_sec: 3,
  sub_interval_max_sec: 10,
  sub_timeout_sec: 30,
  sidecar_enabled: true,
  sidecar_sync_enabled: true,
  detail_backfill_enabled: true,
  detail_backfill_budget_min: 30,
  default_account_id: 0,
  default_parent_id: "",
  default_display_path: "",
  default_push_provider: "auto",
  library_sync_enabled: false,
  library_times: [],
  library_cron: "0 */6 * * *",
});

/** 脏判断只看用户能编辑的字段。密码/token 从不回传，也就不参与比较。 */
function snapshot() {
  return JSON.stringify({
    enabled: draft.enabled,
    username: draft.username,
    api_base: draft.api_base,
    javbus_base: draft.javbus_base,
    site_base: draft.site_base,
    // LTX 三项。**漏在这里的后果是「保存按钮永远不亮」**：snapshot 是用来
    // 和基线比出「改没改」的，字段不参与比较 = 改了也不算脏 = isDirty 恒 false
    // → 抽屉底部那颗保存按钮一直是灰的（2026-12-03 踩过：填了 trawl 地址
    // 却点不了保存，用户看到的就是「填了也没用」）。
    //
    // 同步码与 password/token 同一套：只在用户**填了**的时候才算改动。
    ltx_base: draft.ltx_base,
    ltx_trawl_url: draft.ltx_trawl_url,
    ltx_sync_code: draft.ltx_sync_code ? "changed" : "",
    use_proxy: draft.use_proxy,
    min_interval_ms: draft.min_interval_ms,
    request_gap_ms: draft.request_gap_ms,
    image_gap_ms: draft.image_gap_ms,
    timeout_sec: draft.timeout_sec,
    retry: draft.retry,
    sub_check_enabled: draft.sub_check_enabled,
    sub_daily_times: draft.sub_daily_times,
    sub_check_interval_min: draft.sub_check_interval_min,
    sub_sync_enabled: draft.sub_sync_enabled,
    sub_sync_times: draft.sub_sync_times,
    sub_push_batch: draft.sub_push_batch,
    sub_concurrency: draft.sub_concurrency,
    sub_retry_enabled: draft.sub_retry_enabled,
    sub_interval_min_sec: draft.sub_interval_min_sec,
    sub_interval_max_sec: draft.sub_interval_max_sec,
    sub_timeout_sec: draft.sub_timeout_sec,
    sidecar_enabled: draft.sidecar_enabled,
    sidecar_sync_enabled: draft.sidecar_sync_enabled,
    detail_backfill_enabled: draft.detail_backfill_enabled,
    detail_backfill_budget_min: draft.detail_backfill_budget_min,
    default_account_id: draft.default_account_id,
    default_parent_id: draft.default_parent_id,
    default_display_path: draft.default_display_path,
    default_push_provider: draft.default_push_provider,
    library_sync_enabled: draft.library_sync_enabled,
    library_times: [...draft.library_times],
    library_cron: draft.library_cron,
    // 凭据只在用户**填了**的时候才算改动 —— 空串是「不修改」的意思。
    password: draft.password ? "changed" : "",
    token: draft.token ? "changed" : "",
  });
}

const isDirty = computed(() => loaded.value && snapshot() !== baseline.value);

function applyConfig(cfg: JavConfig) {
  config.value = cfg;
  draft.enabled = cfg.enabled;
  draft.username = cfg.username;
  draft.password = "";
  draft.token = "";
  draft.api_base = cfg.api_base;
  draft.javbus_base = cfg.javbus_base;
  draft.site_base = cfg.site_base ?? "";
  // LTX 三项：同步码从不回传，所以回填**永远是空**（留空 = 不修改）；
  // 地址与会话名正常回填。
  draft.ltx_base = cfg.ltx_base ?? "";
  draft.ltx_sync_code = "";
  draft.ltx_trawl_url = cfg.ltx_trawl_url ?? "";
  draft.use_proxy = cfg.use_proxy;
  draft.min_interval_ms = cfg.min_interval_ms;
  draft.request_gap_ms = cfg.request_gap_ms;
  draft.image_gap_ms = cfg.image_gap_ms ?? 200;
  draft.timeout_sec = cfg.timeout_sec;
  draft.retry = cfg.retry;
  draft.sub_check_enabled = cfg.sub_check_enabled;
  draft.sub_daily_times = [...cfg.sub_daily_times];
  draft.sub_check_interval_min = cfg.sub_check_interval_min;
  draft.sub_sync_enabled = cfg.sub_sync_enabled;
  draft.sub_sync_times = [...cfg.sub_sync_times];
  draft.sub_push_batch = cfg.sub_push_batch;
  draft.sub_concurrency = cfg.sub_concurrency;
  draft.sub_retry_enabled = cfg.sub_retry_enabled;
  draft.sub_interval_min_sec = cfg.sub_interval_min_sec;
  draft.sub_interval_max_sec = cfg.sub_interval_max_sec;
  draft.sub_timeout_sec = cfg.sub_timeout_sec;
  draft.sidecar_enabled = cfg.sidecar_enabled;
  draft.sidecar_sync_enabled = cfg.sidecar_sync_enabled;
  draft.detail_backfill_enabled = cfg.detail_backfill_enabled;
  draft.detail_backfill_budget_min = cfg.detail_backfill_budget_min;
  draft.default_account_id = cfg.default_account_id;
  draft.default_parent_id = cfg.default_parent_id;
  draft.default_display_path = cfg.default_display_path;
  draft.default_push_provider = cfg.default_push_provider;
  draft.library_sync_enabled = cfg.library_sync_enabled;
  draft.library_times = [...cfg.library_times];
  draft.library_cron = cfg.library_cron;
  baseline.value = snapshot();
}

async function load() {
  loading.value = true;
  try {
    applyConfig(await fetchJavConfig());
    loaded.value = true;
  } catch (err) {
    toast.error(getApiErrorMessage(err, "番号配置加载失败"));
  } finally {
    loading.value = false;
  }
}

async function save() {
  saving.value = true;
  try {
    // 凭据留空 = 不修改：把空串原样发过去会被后端当成「没传」，
    // 但显式不带这两个字段语义更清楚，也免得将来后端改成「空串即清空」时踩坑。
    const { password, token, ...rest } = draft;
    applyConfig(
      await saveJavConfig({
        ...rest,
        ...(password ? { password } : {}),
        ...(token ? { token } : {}),
      }),
    );
    toast.success("番号配置已保存");
    // 定时刷新计划改的就是这次保存的两个键，保存后重取一次让「下次触发」跟上。
    await loadServers();
    emit("changed");
  } catch (err) {
    toast.error(getApiErrorMessage(err, "保存失败"));
  } finally {
    saving.value = false;
  }
}

function revert() {
  if (config.value) applyConfig(config.value);
}

// —— 登录与探活 ——

/**
 * 登录状态的展示。
 *
 * 判据是 `login_status`（后端跟着**真实请求**更新），**不是 has_token** ——
 * 老版本用「有没有 token」冒充「登录正不正常」，于是 token 被上游作废之后
 * 界面照旧写着「正常」，用户点开 Top250 却是一片空白，也看不出原因。
 */
const loginStatusText = computed(() => {
  const cfg = config.value;
  if (!cfg) return "未知";
  if (cfg.login_status_text) return cfg.login_status_text;
  return cfg.has_token ? "已配置" : "未配置";
});

const loginStatusClass = computed(() => {
  switch (config.value?.login_status) {
    case "ok":
      return "jav-pill--active";
    case "invalid":
    case "banned":
    case "error":
      return "jav-pill--danger";
    case "unverified":
      return "jav-pill--warn";
    default:
      return "jav-pill--completed";
  }
});

/** 状态行的说明文字：告诉用户**下一步该做什么**，而不是重复一遍状态。 */
const loginStatusHelp = computed(() => {
  const cfg = config.value;
  if (!cfg) return "";
  const checked = cfg.login_checked_at?.slice(0, 16).replace("T", " ");
  const last = cfg.last_login_at?.slice(0, 16).replace("T", " ");
  switch (cfg.login_status) {
    case "ok":
      return checked
        ? `最近一次校验：${checked}。Top250 可读。`
        : `上次登录：${last || "未知"}。`;
    case "unverified":
      return "token 存下来了，但还没被真正验证过（可能是网络/节点问题）。点「测试连接」再验一次。";
    case "invalid":
      return "token 已经失效（上游拒绝）。重新登录，或在上面的「Token 登录」换一串新的。";
    case "banned":
      return "账号被上游封禁了，重新登录也没用。请换一个账号，或用别的账号的 token 登录。";
    case "error":
      return "上次登录失败（账号密码或验证码错误等）。改好后重新点「登录」，会弹出新的图片验证码。";
    default:
      return "还没有登录。填账号密码后点「登录」，按弹出的图片输入验证码；或在上面的「Token 登录」粘贴一串 token。";
  }
});

/**
 * 账号密码登录第一步：先取一张图形验证码并弹出输入框。
 *
 * 2026-12 起 JAVDB 登录强制图片验证码：用户点了「登录」不代表马上提交，
 * 而是先看到图片、输入验证码后再提交（submitCaptcha）。
 */
async function doLogin() {
  if (!draft.username.trim() || !draft.password) {
    toast.error("请先填写 JAVDB 账号与密码");
    return;
  }
  loggingIn.value = true;
  try {
    captchaCode.value = "";
    captchaError.value = "";
    captchaInfo.value = await fetchJavLoginCaptcha();
    captchaOpen.value = true;
  } catch (err) {
    toast.error(getApiErrorMessage(err, "获取验证码失败"));
  } finally {
    loggingIn.value = false;
  }
}

/**
 * 换一张验证码。clearError=false 用于「提交失败后自动换图」——
 * 这时要保留刚失败的原因（验证码错误 / 密码错误），不能被刷新动作清掉。
 */
async function refreshCaptcha(clearError = true) {
  captchaLoading.value = true;
  if (clearError) captchaError.value = "";
  try {
    captchaInfo.value = await fetchJavLoginCaptcha();
    captchaCode.value = "";
  } catch (err) {
    captchaInfo.value = null;
    const msg = getApiErrorMessage(err, "获取验证码失败");
    captchaError.value = captchaError.value || msg;
    toast.error(msg);
  } finally {
    captchaLoading.value = false;
  }
}

/** 账号密码登录第二步：把账号、密码和图上的验证码交给后端换 token。 */
async function submitCaptcha() {
  const code = captchaCode.value.trim();
  if (!code) {
    captchaError.value = "请输入图片中的验证码";
    return;
  }
  if (!captchaInfo.value || captchaSubmitting.value) return;
  captchaSubmitting.value = true;
  captchaError.value = "";
  try {
    const res = await loginJav(draft.username, draft.password, captchaInfo.value.challenge_id, code);
    toast.success(`登录成功（token ${res.masked}）`);
    draft.password = "";
    captchaOpen.value = false;
    captchaInfo.value = null;
    captchaCode.value = "";
    await load();
    emit("changed");
  } catch (err) {
    const msg = getApiErrorMessage(err, "登录失败");
    captchaError.value = msg;
    toast.error(msg);
    // 验证码一次性：无论答错还是密码错，这次挑战都已作废，必须换一张新图。
    captchaInfo.value = null;
    await refreshCaptcha(false);
  } finally {
    captchaSubmitting.value = false;
  }
}

function closeCaptcha() {
  if (captchaSubmitting.value) return;
  captchaOpen.value = false;
  captchaInfo.value = null;
  captchaCode.value = "";
  captchaError.value = "";
}

/**
 * 第二种登录方式：粘贴 token。
 *
 * 与上面的账号密码登录**并存**，不是替代。账号被上游风控封掉之后账号密码
 * 这条路直接死掉，而 token 是独立签发的 —— 换个账号换串 token 就能继续用。
 *
 * 后端会拿它真打一次 Top250 才回成功，所以这里的提示只有三种：
 * 验过了 / 存了但没验成（网络）/ 被拒绝了（token 废了或封号）。
 */
async function doTokenLogin() {
  const token = draft.token.trim();
  if (!token) {
    toast.error("请先粘贴 token");
    return;
  }
  tokenLoggingIn.value = true;
  try {
    const res = await loginJavWithToken(token);
    if (res.verified) {
      toast.success(
        `Token 登录成功${res.username ? `（${res.username}）` : ""}（${res.masked}）`,
      );
    } else {
      // 存下来了但没验成：必须说清楚，否则又是「界面说成功、功能用不了」。
      toast.error(res.message || "Token 已保存，但这次没能验证");
    }
    draft.token = "";
    await load();
    emit("changed");
  } catch (err) {
    toast.error(getApiErrorMessage(err, "Token 登录失败"));
  } finally {
    tokenLoggingIn.value = false;
  }
}

/**
 * 退出登录：清掉 token 与密码。
 *
 * 用户的原话是「有时用户不想登入了，防止封号」—— 所以这一下要真的把凭据删掉，
 * 而不只是把界面上的状态改一改：只要库里留着 token，后台那些自动请求
 * （订阅检查、磁链补扫、详情补缺）就还在带着登录身份打上游。
 */
async function doLogout() {
  try {
    await showConfirm({
      title: "退出登录",
      message:
        "将清掉已保存的 JAVDB token 与密码。之后榜单、搜索、磁链、刮削仍可用（改走官网页面），但 TOP250 与「按演员/片商搜索」需要重新登录。",
      icon: "warning",
      confirmText: "退出登录",
      danger: true,
    });
  } catch {
    return;
  }
  loggingOut.value = true;
  try {
    await logoutJav();
    toast.success("已退出登录，凭据已清除");
    draft.password = "";
    draft.token = "";
    await load();
    emit("changed");
  } catch (err) {
    toast.error(getApiErrorMessage(err, "退出登录失败"));
  } finally {
    loggingOut.value = false;
  }
}

async function doTest() {
  testing.value = true;
  try {
    const res = await testJavConnection();
    const parts: string[] = [];
    parts.push(`JAVDB：${res.javdb.ok ? res.javdb.message : "失败 · " + res.javdb.message}`);
    parts.push(`JAVBUS：${res.javbus.ok ? res.javbus.message : "失败 · " + res.javbus.message}`);
    const ok = res.javdb.ok || res.javbus.ok;
    // 两边分开报：一个通一个不通很常见（比如 JAVDB 节点被墙、JAVBUS 还活着），
    // 合并成一句「连接失败」会让人不知道该修哪一边。
    toast[ok ? "success" : "error"](parts.join(" ｜ "));
    // 无论成败都重取一次：这次探活可能刚把「登录状态」写成失效/正常，
    // 界面得跟上 —— 不然用户点完测试，状态胶囊还停在旧值上。
    await load();
    emit("changed");
  } catch (err) {
    toast.error(getApiErrorMessage(err, "测试失败"));
  } finally {
    testing.value = false;
  }
}

/**
 * 探活 LTX 资源库。
 *
 * 它与主「测试连接」分开：失败原因是另一套（没配 FlareSolverr / 人机验证过期 /
 * 加密协议变了），混在一起报会让人不知道该改哪一项。
 * 成功时顺带报一句目录总量 —— 那是「真的取到数据了」的硬证据，
 * 比一个「连通成功」可信得多。
 */
async function doTestLtx() {
  testingLtx.value = true;
  try {
    // 带上**草稿值**：用户填完地址常常先点「测试」再点「保存」，
    // 只读库里那份的话测到的是还没填的空地址，看起来就像「填了也连不上」。
    const res = await testJavLTX(draft.ltx_trawl_url.trim());
    if (res.ok) toast.success(`${res.message}，目录 ${res.total} 部`);
    else toast.error(res.message);
  } catch (err) {
    toast.error(getApiErrorMessage(err, "LTX 测试失败"));
  } finally {
    testingLtx.value = false;
  }
}

async function doTestNodes() {  testing.value = true;
  try {
    const res = await testJavNodes();
    const parts = res.results.map((r, i) => {
      const node = config.value?.api_nodes[i];
      const name = node?.name ?? `节点 ${i + 1}`;
      return `${name}：${r.ok ? r.latency_ms + "ms" : "失败"}`;
    });
    toast.info(parts.join(" ｜ "));
  } catch (err) {
    toast.error(getApiErrorMessage(err, "节点测速失败"));
  } finally {
    testing.value = false;
  }
}

// —— 时间胶囊 ——
//
// 三处共用一套：订阅那两组的「每日检查时间」「同步时间表」，以及媒体服务器
// 的「刷新时间点」。形态一致是刻意的 —— 用户已经在前面两处学会了「点＋加一个
// 时间、点 ✕ 减一个」，第三处不该再换一套说法（比如让他在输入框里手写 cron）。

type TimeListKey = "daily" | "sync" | "library";

const timeDraft = reactive({ daily: "", sync: "", library: "" });

function timeListOf(kind: TimeListKey): string[] {
  if (kind === "daily") return draft.sub_daily_times;
  if (kind === "sync") return draft.sub_sync_times;
  return draft.library_times;
}

function addTime(kind: TimeListKey) {
  const raw = timeDraft[kind].trim();
  // 允许 8:05 这种不补零的写法，存进去统一补成 08:05。
  const m = /^(\d{1,2}):(\d{2})$/.exec(raw);
  if (!m) {
    toast.error("时间格式应为 HH:MM");
    return;
  }
  const hour = Number(m[1]);
  const minute = Number(m[2]);
  if (hour > 23 || minute > 59) {
    toast.error("时间超出范围（00:00 ~ 23:59）");
    return;
  }
  const value = `${String(hour).padStart(2, "0")}:${m[2]}`;
  const list = timeListOf(kind);
  if (!list.includes(value)) {
    list.push(value);
    list.sort();
  }
  timeDraft[kind] = "";
}

function removeTime(kind: TimeListKey, value: string) {
  const list = timeListOf(kind);
  const idx = list.indexOf(value);
  if (idx >= 0) list.splice(idx, 1);
}

// —— 媒体服务器 ——

const servers = ref<JavServer[]>([]);
const stats = ref<JavLibraryStats | null>(null);
const syncing = ref(false);
/**
 * 定时刷新计划只读的那一半：下次/上次触发由服务端算好。
 *
 * 可写的那一半（开关与 cron）在 `draft.library_*` 里 —— 那里才是抽屉底部
 * 「保存设置」提交的东西。写成两份状态就是之前那个 bug。
 */
const schedule = reactive({ nextRunAt: "", lastRunAt: "" });
const serverForm = reactive({ name: "", url: "", api_key: "", type: "emby" });

// 快捷添加用的时间点。**只加不缺**：点一下往列表里塞一个，已有的不重复。
//
// 换成「一排时间点」而不是原来的「一排 cron 预设」，是因为预设那种按钮只能
// 整体替换（选了「每 6 小时」就丢掉了前面设的所有时刻），而用户要的恰恰是
// 「一天里我要这几个点」。
const QUICK_TIMES = ["04:00", "09:00", "12:00", "14:00", "17:00", "20:00", "00:00"];

function addQuickTime(value: string) {
  const list = draft.library_times;
  if (list.includes(value)) return;
  list.push(value);
  list.sort();
}

async function loadServers() {
  try {
    const [srvRes, statRes, schedRes] = await Promise.all([
      fetchJavServers(),
      fetchJavLibraryStats(),
      fetchJavSyncSchedule(),
    ]);
    servers.value = srvRes.items ?? [];
    stats.value = statRes;
    schedule.nextRunAt = schedRes.next_run_at;
    schedule.lastRunAt = schedRes.last_run_at;
  } catch (err) {
    toast.error(getApiErrorMessage(err, "媒体服务器加载失败"));
  }
}

async function addServer() {
  if (!serverForm.name || !serverForm.url || !serverForm.api_key) {
    toast.error("名称、地址、API Key 都要填");
    return;
  }
  try {
    await addJavServer({ ...serverForm });
    toast.success("已添加服务器");
    serverForm.name = "";
    serverForm.url = "";
    serverForm.api_key = "";
    await loadServers();
  } catch (err) {
    toast.error(getApiErrorMessage(err, "添加失败"));
  }
}

async function removeServer(srv: JavServer) {
  if (!window.confirm(`确认删除服务器「${srv.name}」？`)) return;
  try {
    await deleteJavServer(srv.id);
    await loadServers();
  } catch (err) {
    toast.error(getApiErrorMessage(err, "删除失败"));
  }
}

async function pingServer(srv: JavServer) {
  try {
    const res = await testJavServer(srv.id);
    toast[res.ok ? "success" : "error"](res.ok ? `连通成功${res.detail ? " · " + res.detail : ""}` : res.message);
  } catch (err) {
    toast.error(getApiErrorMessage(err, "测试失败"));
  }
}

async function doSyncAll() {
  syncing.value = true;
  try {
    const res = await syncJavAll();
    toast[res.ok ? "success" : "info"](res.message);
    await loadServers();
  } catch (err) {
    toast.error(getApiErrorMessage(err, "同步失败"));
  } finally {
    syncing.value = false;
  }
}

const providerOptions = [
  { value: "auto", label: "自动" },
  { value: "native", label: "网盘离线" },
  { value: "builtin", label: "内置下载器" },
];

const nodeOptions = computed(() =>
  (config.value?.api_nodes ?? []).map((n) => ({ value: n.base, label: n.name })),
);

/**
 * 下次触发时间的展示值。算不出来时明确说「不会触发」，而不是留空。
 *
 * 时间点这一档**在本地现算**，不用服务端那份：服务端返回的是「按已保存的设置」
 * 算出来的，用户刚加了 12:00 还没点保存时，那一份会显示成旧值 ——
 * 而这行字正是他用来确认「我设的对不对」的地方，滞后一次保存就是误导。
 * cron 那一档仍用服务端的结果（前端没有 cron 解析器，也不该为一个兜底路径再造一个）。
 */
const nextRunText = computed(() => {
  const times = draft.library_times;
  if (times.length > 0) {
    const next = localNextRun(times);
    return next ? formatDateTime(next) : "没有可触发的时间";
  }
  if (!schedule.nextRunAt) return "没有可触发的时间";
  return formatDateTime(new Date(schedule.nextRunAt));
});

function formatDateTime(d: Date): string {
  if (Number.isNaN(d.getTime())) return "没有可触发的时间";
  const pad = (v: number) => String(v).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** 与后端 nextDailyTime 同一套算法：今天还没过的最近一个，都过了就明天的第一个。 */
function localNextRun(times: string[]): Date | null {
  const now = new Date();
  let best: Date | null = null;
  for (const raw of times) {
    const [hh, mm] = raw.split(":");
    const h = Number(hh);
    const m = Number(mm);
    if (!Number.isFinite(h) || !Number.isFinite(m)) continue;
    const t = new Date(now.getFullYear(), now.getMonth(), now.getDate(), h, m, 0, 0);
    if (t.getTime() <= now.getTime()) t.setDate(t.getDate() + 1);
    if (!best || t.getTime() < best.getTime()) best = t;
  }
  return best;
}

/**
 * 草稿里「已经设了哪些时间点」的一句话摘要。
 *
 * 用户问的就是这个：设完得看得见设了哪些，而不是只靠一排胶囊自己数。
 * 时间点已经由后端（保存后）或本地的 addTime（保存前）排好序，这里直接拼。
 */
const libraryTimesText = computed(() => {
  const list = draft.library_times;
  if (list.length === 0) return "";
  return `每天 ${list.join("、")} 刷新`;
});

/** 时间点为空时是否回落到 cron —— 决定界面上要不要露出 cron 输入框。 */
const usesCronFallback = computed(() => draft.library_times.length === 0);

// 脏状态登记到全局的「未保存改动」集合里，抽屉关闭时统一拦截。
// 子 tab 之间用 v-show 切换，草稿不会丢，所以不需要额外的拦截。
useSettingsPageDirty(isDirty, revert);

defineExpose(
  bindSettingsPanelExpose({
    isDirty,
    saving,
    save,
    reload: load,
    revert,
  }),
);

onMounted(async () => {
  await Promise.all([load(), loadServers(), accountsStore.loadAccounts()]);
});
</script>

<template>
  <div>
    <SectionTabBar :model-value="tab" :tabs="TABS" @update:model-value="(k: string) => ((tab = k), (visited[k] = true))" />

    <div v-if="loading" class="jav-empty">加载中…</div>

    <template v-else>
      <!-- 番号开关 -->
      <div v-show="tab === TAB_SWITCH">
        <SettingsCard title="番号菜单">
          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="显示番号菜单"
                help-title="显示番号菜单"
                help-text="关掉之后，「番号」这个分组以及它下面的榜单、影库、订阅会一起隐藏。默认开启。"
              />
            </template>
            <template #control>
              <SettingsBoolSegment v-model="draft.enabled" label="显示番号菜单" />
            </template>
          </SettingsRow>
        </SettingsCard>
      </div>

      <!-- 数据源 -->
      <div v-show="tab === TAB_SOURCE">
        <SettingsCard title="JAVDB 账号">
          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="账号 / 密码"
                help-title="账号 / 密码"
                help-text="Top250 需要登录。填好后点「登录」，会弹出一张图片验证码，输入图中字符后提交即可换 token，之后不用再填密码。账号框填用户名或邮箱都行。"
              />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; flex-wrap: wrap">
              <AppInput v-model="draft.username" placeholder="账号或邮箱" style="width: 150px" />
              <AppInput v-model="draft.password" type="password" placeholder="密码" style="width: 150px" />
              <AppButton size="sm" :disabled="loggingIn" @click="doLogin">
                {{ loggingIn ? "获取验证码…" : "登录" }}
              </AppButton>
            </div>
            </template>
          </SettingsRow>

          <!-- 第二种登录方式：粘贴 token。
               账号密码这条路被封掉之后的退路 —— token 是独立签发的，
               换个账号换串 token 就能继续用，不必把密码交出来。
               与上面那条**并存**，不是替代。 -->
          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="Token 登录"
                help-title="用 Token 登录"
                help-text="直接粘贴 JAVDB 的 token（形如 xxx.yyy.zzz，即请求头 authorization: Bearer 后面那一串）。会先真打一次 Top250 验证再保存，验不过不会覆盖现有的 token。"
              />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; flex-wrap: wrap">
                <AppInput
                  v-model="draft.token"
                  type="password"
                  :placeholder="config?.has_token ? '已配置（留空不修改）' : '粘贴 token'"
                  style="width: 260px"
                />
                <AppButton
                  size="sm"
                  :disabled="tokenLoggingIn || !draft.token.trim()"
                  @click="doTokenLogin"
                >
                  {{ tokenLoggingIn ? "验证中…" : "用 Token 登录" }}
                </AppButton>
              </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="登录状态"
                :help-text="loginStatusHelp"
              />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; align-items: center; flex-wrap: wrap">
                <span class="jav-pill" :class="loginStatusClass">
                  {{ loginStatusText }}
                </span>
                <span
                  v-if="config?.login_message"
                  class="jav-login__message"
                  :title="config.login_message"
                >{{ config.login_message }}</span>
                <!-- 退出登录：清掉 token 与密码。放在状态旁边，因为用户想看的是
                     「我现在是登着的吗、怎么退出来」，而不是去账号密码那一行找。 -->
                <AppButton
                  v-if="config?.has_token || config?.has_password"
                  size="sm"
                  variant="ghost"
                  :disabled="loggingOut"
                  @click="doLogout"
                >
                  {{ loggingOut ? "退出中…" : "退出登录" }}
                </AppButton>
              </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="测试连接" />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px">
              <AppButton size="sm" variant="ghost" :disabled="testing" @click="doTest">
                {{ testing ? "测试中…" : "测试连接" }}
              </AppButton>
            </div>
            </template>
          </SettingsRow>
        </SettingsCard>

        <!-- LTX 资源库：详情页「LTX 链接」那一档的数据源。
             它没有账号密码，用的是同步码；而取数据要过 Cloudflare + Turnstile，
             所以必须借 FlareSolverr。三条信息对应这三件事。 -->
        <SettingsCard title="LTX 资源库">
          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="站点地址"
                help-title="LTX 资源库"
                help-text="LTX 影片的磁链 / ED2K 来自这一站。留空用默认地址。"
              />
            </template>
            <template #control>
              <AppInput v-model="draft.ltx_base" placeholder="https://ltxlib.dpdns.org" style="width: 260px" />
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="同步码"
                help-title="同步码"
                help-text="这一站没有账号密码，认身份用的是「同步码」（sync code）。需要收藏 / 订阅等个人功能时填。留空 = 保持原样，不会清掉已存的。"
              />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; align-items: center">
                <AppInput
                  v-model="draft.ltx_sync_code"
                  type="password"
                  :placeholder="config?.ltx_has_sync_code ? '已配置（留空不修改）' : '未配置'"
                  style="width: 260px"
                />
                <span class="jav-pill" :class="config?.ltx_has_sync_code ? 'jav-pill--active' : 'jav-pill--completed'">
                  {{ config?.ltx_has_sync_code ? "已配置" : "未配置" }}
                </span>
              </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="trawl 地址"
                help-title="trawl"
                help-text="这一站有 Cloudflare 盾 + Turnstile 人机验证，靠自托管的 trawl 自动通过（FlareSolverr 过不了 Turnstile）。格式如 http://192.168.31.4:8191，留空 = 这一档不可用。"
              />
            </template>
            <template #control>
              <AppInput v-model="draft.ltx_trawl_url" placeholder="http://192.168.31.4:8191" style="width: 260px" />
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="连通状态"
                :help-text="
                  config?.ltx_ready
                    ? '已配置 trawl，可以过盾并取数据。'
                    : '还没有填 trawl 地址，这一档取不到任何链接。'
                "
              />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; align-items: center">
                <span class="jav-pill" :class="config?.ltx_ready ? 'jav-pill--active' : 'jav-pill--completed'">
                  {{ config?.ltx_ready ? "已就绪" : "缺 trawl" }}
                </span>
                <AppButton size="sm" variant="ghost" :disabled="testingLtx" @click="doTestLtx">
                  {{ testingLtx ? "测试中…" : "测试连接" }}
                </AppButton>
              </div>
            </template>
          </SettingsRow>
        </SettingsCard>

        <SettingsCard title="网络">
          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="API 节点" />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; align-items: center">
              <AppSelect v-model="draft.api_base" :options="nodeOptions" style="width: 220px" />
              <AppButton size="sm" variant="ghost" :disabled="testing" @click="doTestNodes">测速</AppButton>
            </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="JAVBUS 域名"
                help-text="磁链的备用来源。JAVDB 的磁链接口已经覆盖有码/无码/欧美/FC2 四档，JAVBUS 是日式有码站的库、只对那一档有补充；两个来源的结果会合并去重。"
              />
            </template>
            <template #control>
              <AppInput v-model="draft.javbus_base" placeholder="https://www.javbus.com" style="width: 260px" />
            </template>
            </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="官网域名"
                help-text="抓官网页面用的地址（与上面的 API 节点是两个域名）。「清单里的影片」和「演员/系列/片商/导演的作品」这两档没有对应的 API 接口，只能抓官网 HTML。默认的 javdb580.com 是镜像：javdb.com 本身在境内直连不通、走代理又会被官网按地区封掉。空着就用默认。"
              />
            </template>
            <template #control>
              <AppInput v-model="draft.site_base" placeholder="https://javdb580.com" style="width: 260px" />
            </template>
            </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="走全局代理"
                :help-text="
                  draft.use_proxy && !config?.proxy_ready
                    ? '已开启，但「系统设置 → 网络代理」里的代理是关着的，实际不会生效。'
                    : '抓取策略是「能直连就直连，连不上才走这里的代理」——不用你判断哪家需要代理。关掉就等于完全直连。代理地址在系统设置里配。'
                "
              />
            </template>
            <template #control>
              <div style="display: flex; align-items: center; gap: 10px">
                <SettingsBoolSegment v-model="draft.use_proxy" label="走全局代理" />
                <span style="font-size: 11.5px; color: var(--text-muted)">
                  兜底代理：{{ config?.effective_proxy || "—" }}
                </span>
              </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="抓取间隔（毫秒）" />
            </template>
            <template #control>
              <AppInput v-model.number="draft.min_interval_ms" type="number" style="width: 100px" />
            </template>
            </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="请求间隔（毫秒）"
                help-title="请求间隔"
                help-text="**文字类**请求之间歇多久：简介补缺链（要打 missav / jav321 / caribbeancom / javbus **四个不同外站**）、榜单、影库同步。这四个站封了就没简介，所以这一档要客气 —— 默认 1000ms。想改图片那个节奏用下面那一项，别动这里。"
              />
            </template>
            <template #control>
              <AppInput v-model.number="draft.request_gap_ms" type="number" style="width: 100px" />
            </template>
            </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="图片间隔（毫秒）"
                help-title="图片间隔"
                help-text="**图片**请求之间歇多久：生成番号元数据时的封面下载与剧照下载（全部打同一个图床）。它比文字类那档能承受更密 —— 默认 200ms。填 0 = 不限速（**不推荐**：一个 107 部的任务会连发上千次图床请求）。改大则更保守。"
              />
            </template>
            <template #control>
              <AppInput v-model.number="draft.image_gap_ms" type="number" style="width: 100px" />
            </template>
            </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="超时 / 重试" />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; align-items: center">
              <AppInput v-model.number="draft.timeout_sec" type="number" style="width: 80px" />
              <span style="font-size: 12px; color: var(--text-muted)">秒</span>
              <AppInput v-model.number="draft.retry" type="number" style="width: 80px" />
              <span style="font-size: 12px; color: var(--text-muted)">次</span>
            </div>
            </template>
          </SettingsRow>
        </SettingsCard>

        <SettingsCard title="订阅调度">
          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="订阅配置"
                help-title="订阅配置"
                help-text="到点检查全部订阅，只刷新命中数据、不推送。设了「每日检查时间」后，检查间隔会被忽略。"
              />
            </template>
            <template #control>
              <SettingsBoolSegment v-model="draft.sub_check_enabled" label="订阅配置" />
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="每日检查时间" />
            </template>
            <template #control>
              <div class="jav-time-chips">
              <span v-for="t in draft.sub_daily_times" :key="t" class="jav-time-chip">
                {{ t }}
                <i class="jav-time-chip__x" @click="removeTime('daily', t)">✕</i>
              </span>
              <AppInput v-model="timeDraft.daily" placeholder="输入时间" style="width: 100px" @keyup.enter="addTime('daily')" />
              <AppButton size="sm" variant="ghost" @click="addTime('daily')">＋</AppButton>
            </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="检查间隔（分钟）" />
            </template>
            <template #control>
              <AppInput v-model.number="draft.sub_check_interval_min" type="number" style="width: 100px" />
            </template>
            </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="自动同步在线订阅"
                help-title="自动同步在线订阅"
                help-text="到点推送（等价于订阅页的「执行订阅」）。与上面的检查分开：检查便宜，推送会真的占网盘配额。"
              />
            </template>
            <template #control>
              <SettingsBoolSegment v-model="draft.sub_sync_enabled" label="自动同步在线订阅" />
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="同步时间表" />
            </template>
            <template #control>
              <div class="jav-time-chips">
              <span v-for="t in draft.sub_sync_times" :key="t" class="jav-time-chip">
                {{ t }}
                <i class="jav-time-chip__x" @click="removeTime('sync', t)">✕</i>
              </span>
              <AppInput v-model="timeDraft.sync" placeholder="输入时间" style="width: 100px" @keyup.enter="addTime('sync')" />
              <AppButton size="sm" variant="ghost" @click="addTime('sync')">＋</AppButton>
            </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="每轮推送部数"
                help-title="每轮推送部数"
                help-text="每个订阅到点一次推几部。默认 5 —— 一部的话，一个 43 部的演员订阅按一天两次要 21 天才推得完。部与部之间仍按下面的「间隔范围」随机停顿，提交速率还是被摊开的；设成 1 就是原来一轮一部的行为。"
              />
            </template>
            <template #control>
              <AppInput v-model.number="draft.sub_push_batch" type="number" style="width: 80px" />
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="并发数量"
                help-title="并发数量"
                help-text="同时往网盘提交的离线任务数。默认 2 —— 提交太多正是触发风控的典型姿势。"
              />
            </template>
            <template #control>
              <div style="display: flex; gap: 12px; align-items: center">
              <AppInput v-model.number="draft.sub_concurrency" type="number" style="width: 80px" />
              <label style="display: inline-flex; gap: 5px; align-items: center; font-size: 12.5px">
                <input v-model="draft.sub_retry_enabled" type="checkbox" />
                启用重试
              </label>
            </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="间隔范围（秒）" />
            </template>
            <template #control>
              <div style="display: flex; gap: 8px; align-items: center">
              <AppInput v-model.number="draft.sub_interval_min_sec" type="number" style="width: 80px" />
              <span>—</span>
              <AppInput v-model.number="draft.sub_interval_max_sec" type="number" style="width: 80px" />
            </div>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="请求超时（秒）" />
            </template>
            <template #control>
              <AppInput v-model.number="draft.sub_timeout_sec" type="number" style="width: 100px" />
            </template>
            </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="推送时写入 JSON 文件"
                help-title="推送时写入 JSON 文件"
                help-text="下载完成后，在资源所在的那一层目录里写一个 `<番号>.json`，含番号/演员/片商/标签/画质标记，以及封面、剧照、预告片的原始地址和落盘时的真实文件名。以后想建 nfo、改名、给 Emby 补封面图与剧照，读这个文件就有全部起点，不必再去抓一遍 JAVDB。它不额外请求上游，也不改推送行为；写失败只记日志，不会影响「已推送」这个结论。"
              />
            </template>
            <template #control>
              <label style="display: inline-flex; gap: 5px; align-items: center; font-size: 12.5px">
                <input v-model="draft.sidecar_enabled" type="checkbox" />
                启用
              </label>
            </template>
          </SettingsRow>


          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="后台把库里的元数据补回 JSON"
                help-title="后台把库里的元数据补回 JSON"
                help-text="JSON 是推送那一刻的快照，写它的时候库里可能还没有演员（实测用户库 76 份里有 22 份演员为空），而库里后来补齐的那些**不会自己回写** —— 于是 nfo 里的演员、导演、时长、评分永远空着。打开这一项后，后台每小时扫一遍媒体库目录，把库里**已经有的**元数据补进对应的 JSON（只补空的，已有值一律不动，用户手工改过的内容不会被覆盖），并顺手补上同目录 nfo 里缺的元素（同样只补缺，nfo 里已有的元素一个都不动）。整条链**不请求上游**，所以既不占用抓取限流、也不会触发封号。"
              />
            </template>
            <template #control>
              <label style="display: inline-flex; gap: 5px; align-items: center; font-size: 12.5px">
                <input v-model="draft.sidecar_sync_enabled" type="checkbox" />
                启用
              </label>
            </template>
          </SettingsRow>


          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="后台回填影片详情"
                help-title="后台回填影片详情"
                help-text="影库里有很多影片是从榜单/影库同步进来的，那时只拿到番号、标题和封面（列表接口不给详情），所以演员、简介、导演、片商、系列、评分、时长、标签、剧照全都是空的。打开这一项后，后台会在空闲时逐部去 JAVDB 抓一次详情补齐（用户一回来就立刻收手，下一轮接着来；**攒够 200 部才开工**，免得为几部新片就占用上游通道）。这一项默认**开启**：它只影响详情页能显示什么，不影响匹配与推送；而且闸门很保守 —— 攒够 200 部才开工、每轮有时间预算、你一回来就立刻收手，不会跟你的浏览抢通道。实测全量跑完约 6.4 小时（每部之间有限流等待，这是防封号必需的）。想省上游配额可以随时关掉，下一轮就停；已补好的不会重跑。"
              />
            </template>
            <template #control>
              <label style="display: inline-flex; gap: 5px; align-items: center; font-size: 12.5px">
                <input v-model="draft.detail_backfill_enabled" type="checkbox" />
                启用
              </label>
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="详情回填每轮时长"
                help-title="详情回填每轮时长"
                help-text="每一轮最多跑多少分钟，到点就收手，剩下的留给下一轮（默认 30 分钟 ≈ 1000 部）。它是「别让一轮占满整段时间」的闸门 —— 调大跑得快些、占用上游更久，调小则相反。"
              />
            </template>
            <template #control>
              <input
                v-model.number="draft.detail_backfill_budget_min"
                type="number"
                min="1"
                max="1440"
                style="width: 90px"
              />
              分钟
            </template>
          </SettingsRow>


          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="默认推送目标"
                help-title="默认推送目标"
                help-text="订阅自身没指定网盘与目录时推到这里。必须选一个 —— 不选的话推送会直接报「没有可用的推送目标」。推送时会在该目录下按番号自动建子目录。"
              />
            </template>
            <template #control>
              <AccountFolderField
                :display="defaultTargetText"
                title="选择默认推送到的网盘目录"
                placeholder="点击选择网盘与目录"
                @browse="pickerOpen = true"
              />
            </template>
          </SettingsRow>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="默认推送通道"
                help-title="默认推送通道"
                help-text="订阅自身没指定时用它。自动 = 网盘支持离线下载就走网盘，否则用内置下载器。"
              />
            </template>
            <template #control>
              <AppSelect v-model="draft.default_push_provider" :options="providerOptions" style="width: 160px" />
            </template>
          </SettingsRow>
        </SettingsCard>
      </div>

      <!-- 媒体服务器 -->
      <div v-show="tab === TAB_MEDIA">
        <SettingsCard title="媒体服务器（Emby / Jellyfin）">
          <template #actions>
            <AppButton size="sm" :disabled="syncing" @click="doSyncAll">
              {{ syncing ? "同步中…" : "立即同步全库" }}
            </AppButton>
          </template>

          <div v-if="servers.length === 0" class="jav-empty">还没有配置媒体服务器。</div>
          <div v-for="srv in servers" :key="srv.id" class="jav-server-card">
            <div style="min-width: 0">
              <div class="jav-server-card__name">
                {{ srv.name }}
                <span class="jav-chip jav-chip--dark">{{ srv.type }}</span>
                <span
                  class="jav-pill"
                  :class="srv.last_status === 'ok' ? 'jav-pill--active' : 'jav-pill--completed'"
                >
                  {{ srv.last_status === "ok" ? "正常" : srv.last_status === "error" ? "异常" : "未同步" }}
                </span>
              </div>
              <div class="jav-server-card__url">{{ srv.url }}</div>
              <div v-if="srv.last_error" class="jav-candidate__reasons">{{ srv.last_error }}</div>
            </div>
            <div class="jav-server-card__actions">
              <AppButton size="sm" variant="ghost" @click="pingServer(srv)">测试</AppButton>
              <AppButton size="sm" variant="ghost" @click="removeServer(srv)">删除</AppButton>
            </div>
          </div>

          <div style="display: grid; grid-template-columns: 1fr 1.4fr 1fr 0.8fr auto; gap: 8px; margin-top: 12px">
            <AppInput v-model="serverForm.name" placeholder="名称，如 客厅Emby" />
            <AppInput v-model="serverForm.url" placeholder="http://192.168.1.10:8096" />
            <AppInput v-model="serverForm.api_key" placeholder="API Key" />
            <AppSelect
              v-model="serverForm.type"
              :options="[
                { value: 'emby', label: 'Emby' },
                { value: 'jellyfin', label: 'Jellyfin' },
              ]"
            />
            <AppButton size="sm" @click="addServer">添加</AppButton>
          </div>
          <div class="jav-hint" style="margin-top: 6px">
            API Key 在 Emby/Jellyfin 的「设置 → API 密钥」里生成。
          </div>
        </SettingsCard>

        <SettingsCard title="入库缓存设置">
          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="定时刷新计划"
                help-title="定时刷新计划"
                help-text="到点全量同步一次媒体库，刷新海报墙上的「已入库」状态与影片数量。可以设多个时间点，系统每天在这些时刻各跑一次。"
              />
            </template>
            <template #control>
              <SettingsBoolSegment v-model="draft.library_sync_enabled" label="定时刷新计划" />
            </template>
          </SettingsRow>

          <!-- 这里原先自带一个「保存计划」按钮，写的是 PUT /jav/sync/schedule；
               而抽屉底部的「保存设置」写的是同一组设置键
               （jav_library_sync_enabled / jav_library_cron）。
               两套按钮 = 两份互不相干的状态：改这里的开关，draft 没动，
               底部保存按钮永远不亮（看起来就是「保存不了」）；反过来一旦它亮了，
               又会拿开面板时加载的旧值把这边的改动覆盖回去。
               现在统一走 draft，只留底部那一个保存入口。 -->

          <!-- 刷新时间点：与「订阅调度」那两处同一套胶囊控件。
               以前这里是个 cron 输入框，要用户自己会写 `0 */6 * * *`；
               而实际用到的只有「每天几点」，cron 既读不出含义，也表达不了
               「04:00 / 09:00 / 12:00 / 14:00 / 17:00」这种一天多次且不均匀的排期。 -->
          <SettingsRow>
            <template #info>
              <SettingsRowLabel
                label="刷新时间点"
                help-title="刷新时间点"
                help-text="每天在这些时刻各刷新一次。设了时间点就以它为准；一个都不设时才回到下面的 cron。"
              />
            </template>
            <template #control>
              <div class="jav-time-chips">
                <span v-for="t in draft.library_times" :key="t" class="jav-time-chip">
                  {{ t }}
                  <i class="jav-time-chip__x" @click="removeTime('library', t)">✕</i>
                </span>
                <AppInput
                  v-model="timeDraft.library"
                  type="time"
                  style="width: 108px"
                  @keyup.enter="addTime('library')"
                />
                <AppButton size="sm" variant="ghost" @click="addTime('library')">＋ 添加</AppButton>
              </div>
            </template>
          </SettingsRow>

          <div class="jav-preset-row">
            <span class="jav-hint">快捷添加：</span>
            <button
              v-for="preset in QUICK_TIMES"
              :key="preset"
              type="button"
              class="jav-sort-chip"
              @click="addQuickTime(preset)"
            >
              {{ preset }}
            </button>
          </div>

          <!-- cron 只在「一个时间点都没设」时露出来。
               它是给老配置兜底的：升级前用户库里只有 jav_library_cron，
               直接抹掉会让那部分人突然不刷了 —— 保留输入框，让他看得见、改得动。 -->
          <SettingsRow v-if="usesCronFallback">
            <template #info>
              <SettingsRowLabel
                label="cron（备用）"
                help-title="cron（备用）"
                help-text="没有设置时间点时才按这个表达式触发。格式：分 时 日 月 星期，例如 0 */6 * * * 表示每 6 小时。"
              />
            </template>
            <template #control>
              <AppInput v-model="draft.library_cron" placeholder="0 */6 * * *" style="width: 180px" />
            </template>
          </SettingsRow>

          <div class="jav-hint">
            <template v-if="libraryTimesText">
              {{ libraryTimesText }}<template v-if="!draft.library_sync_enabled">（开关关着，暂不生效）</template>
              <span v-if="schedule.lastRunAt"> · 上次：{{ schedule.lastRunAt.slice(0, 16).replace("T", " ") }}</span>
            </template>
            <template v-else>
              还没设时间点，现在按上面的 cron 触发。
            </template>
            <span> · 下次触发：{{ nextRunText }}</span>
          </div>

          <SettingsRow>
            <template #info>
              <SettingsRowLabel label="手动刷新缓存" />
            </template>
            <template #control>
              <AppButton size="sm" variant="ghost" :disabled="syncing" @click="doSyncAll">
              {{ syncing ? "同步中…" : "立即刷新" }}
            </AppButton>
            </template>
          </SettingsRow>

          <div style="margin-top: 14px">
            <div style="font-size: 12.5px; color: var(--text-regular); margin-bottom: 8px">媒体库影片数量</div>
            <div class="jav-stat-tiles">
              <!-- 第一格是「已入库」：数的是本地影片里番号能命中媒体库的那些，
                   也就是卡片上角标真的会标成「已入库」的部数。 -->
              <div class="jav-stat-tile">
                <div class="jav-stat-tile__num">{{ stats?.in_library_movies ?? 0 }}</div>
                <div class="jav-stat-tile__label">已入库</div>
              </div>
              <div v-for="srv in stats?.servers ?? []" :key="srv.server_id" class="jav-stat-tile">
                <div class="jav-stat-tile__num">{{ srv.item_count }}</div>
                <div class="jav-stat-tile__label">{{ srv.name }}</div>
              </div>
              <div class="jav-stat-tile">
                <div class="jav-stat-tile__num">{{ stats?.total_distinct_codes ?? 0 }}</div>
                <div class="jav-stat-tile__label">去重番号</div>
              </div>
              <div class="jav-stat-tile">
                <div class="jav-stat-tile__num">{{ stats?.total_items ?? 0 }}</div>
                <div class="jav-stat-tile__label">总条目</div>
              </div>
            </div>
            <div v-if="(stats?.movies_without_code ?? 0) > 0" class="jav-hint">
              其中 {{ stats?.movies_without_code }} 条提不出番号 —— 这些文件不会参与「已入库」判定。
            </div>
          </div>
        </SettingsCard>
      </div>
    </template>
    <FolderPickerModal
      :open="pickerOpen"
      title="选择默认推送目录"
      confirm-text="用这个目录"
      selectable-account
      :accounts="accountsStore.accounts"
      :account-id="draft.default_account_id || null"
      allow-create-folder
      @close="pickerOpen = false"
      @resolve="onTargetPicked"
    />

    <!-- JAVDB 账号密码登录第二步：输入图形验证码。
         上游 2026-12 起登录强制图片验证码（5 位扭曲字母，约 5 分钟有效，一次性）。
         点图片可换一张；提交失败后会自动换图并保留失败原因。 -->
    <AppModal
      :open="captchaOpen"
      title="JAVDB 登录验证"
      size="sm"
      @close="closeCaptcha"
    >
      <div class="jav-captcha">
        <p class="jav-captcha__hint">
          请输入下方图片中的验证码（通常为 5 位字母）。看不清可点击图片换一张。
        </p>
        <button
          type="button"
          class="jav-captcha__img-btn"
          :disabled="captchaLoading || captchaSubmitting"
          title="点击刷新验证码"
          @click="refreshCaptcha()"
        >
          <img
            v-if="captchaInfo?.image"
            :src="captchaInfo.image"
            alt="JAVDB 图形验证码"
            class="jav-captcha__img"
          />
          <span v-else class="jav-captcha__placeholder">
            {{ captchaLoading ? "加载中…" : "点击重试" }}
          </span>
        </button>
        <div class="jav-captcha__row">
          <AppInput
            v-model="captchaCode"
            placeholder="输入图片中的验证码"
            maxlength="8"
            autocomplete="off"
            style="flex: 1"
            @keyup.enter="submitCaptcha"
          />
          <AppButton size="sm" :disabled="captchaSubmitting || captchaLoading || !captchaCode.trim()" @click="submitCaptcha">
            {{ captchaSubmitting ? "登录中…" : "提交登录" }}
          </AppButton>
        </div>
        <p v-if="captchaError" class="jav-captcha__error">{{ captchaError }}</p>
      </div>
      <template #footer>
        <AppButton size="sm" variant="ghost" :disabled="captchaSubmitting" @click="closeCaptcha">取消</AppButton>
      </template>
    </AppModal>
  </div>
</template>

