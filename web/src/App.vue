<script setup lang="ts">
import {
  defineAsyncComponent,
  computed,
  onMounted,
  reactive,
  ref,
  watch,
} from "vue";
import {
  DataBoard,
  ChatDotRound,
  User,
  Tickets,
  Service,
  Warning,
  Bell,
  List,
  Lock,
  TrendCharts,
  Histogram,
  Link,
  PieChart,
  Timer,
  Operation,
  Promotion,
  AlarmClock,
  Clock,
  FolderChecked,
  Document,
  Setting,
  Refresh,
  SwitchButton,
  Menu,
  Search,
  CircleCheck,
  View,
  Close,
  ArrowRight,
  Connection,
} from "@element-plus/icons-vue";
import { ElMessage, ElMessageBox } from "element-plus";
type Row = Record<string, any>;
const pages: Record<string, string> = {
  overview: "数据概览",
  activity: "成员增长与活跃",
  ranking: "发言排行",
  invites: "邀请统计",
  violations: "违规统计",
  history: "规则历史",
  alerts: "运行告警",
  groups: "群组管理",
  applications: "入群申请",
  tickets: "举报申诉",
  members: "成员管理",
  hits: "违规记录",
  warnings: "违规警告",
  lists: "黑白名单",
  raids: "入群防护",
  jobs: "任务队列",
  actions: "群管操作",
  deliveries: "消息投递",
  legacy: "历史群管",
  audit: "后台审计",
  admins: "系统设置",
};
const titles: Record<string, string> = {
  chat: "群 ID",
  access_role: "角色",
  scope_ids: "授权群组",
  messages: "消息数",
  active_users: "活跃人数",
  joins: "入群",
  departures: "离群",
  passes: "验证通过",
  source: "邀请来源",
  amount: "次数",
  detail: "详情",
  deadline: "答题截止",
  archived_at: "归档时间",
  failures: "巡检连续失败",
  last_attempt: "最近巡检",
  next_check: "下次重试",
  requested_action: "请求操作",
  job_id: "关联任务",
  failure_reason: "处理说明",
  completed_at: "处理时间",
  uid: "成员 ID",
  live: "实时权限",
  reason: "原因",
  checked: "核对时间",
  joined_at: "入群时间",
  verified_at: "通过时间",
  remaining: "手动禁言剩余秒数",
  restriction: "限制记录",
  warn_count: "有效警告",
  last_warning: "最近警告",
  decision: "策略",
  policy: "名单类型",
  expires: "到期时间",
  revoked: "已撤销",
  level_no: "防护等级",
  name: "成员",
  title: "群名称",
  kind: "类型",
  state: "状态",
  phase: "成员状态",
  review_from: "复核前状态",
  pending: "待验证人数",
  manual_until: "手动禁言至",
  stamp: "成员变动",
  job: "任务",
  msg: "消息",
  status: "处理状态",
  attempts: "失败次数",
  intended_until: "预期限制截止时间",
  note: "备注",
  due: "计划时间",
  actor: "操作人",
  action: "事件",
  result: "结果",
  delivery: "消息投递",
  created: "记录时间",
  username: "管理员",
  otp: "二次验证",
  managed: "已管理群组",
  review: "待复核成员",
  waiting: "等待验证",
  muted: "手动禁言中",
  failed: "需核对任务",
  queued: "到期待处理",
  queue_lag: "最长等待（秒）",
  passed: "已通过验证",
  today_join: "今日入群",
  today_pass: "今日通过",
  today_fail: "今日未通过",
  api_errors: "今日 API 异常",
  id: "编号",
  source_id: "历史编号",
};
const labels: Row = {
  unlocking: "等待解禁",
  kicking: "等待移出",
  pending: "待验证",
  held: "待补验",
  review: "需人工复核",
  passed: "验证通过",
  left: "已离群",
  none: "普通成员",
  kicked: "已移出",
  wait: "等待执行",
  running: "执行中",
  sending: "发送中",
  done: "已完成",
  sent: "已送达",
  denied: "已拒绝",
  unknown: "结果未知",
  uncertain: "结果待核实",
  disable_offline: "离线停用",
  seen: "已发现",
  member: "普通成员",
  administrator: "管理员",
  supergroup: "超级群",
  group: "普通群",
  notice: "入群提示",
  prompt: "发送题目",
  timeout: "验证超时",
  join: "新成员",
  answer: "答题",
  cleanup: "消息清理",
  welcome: "欢迎消息",
  processing: "执行中",
  check: "结果待核对",
  skipped: "未执行",
  queued: "等待执行",
  failed: "执行失败",
  ban: "封禁",
  warn: "警告",
  delete: "删帖",
  ignore: "忽略",
  close: "结案",
  black_pending: "等待黑名单核查",
  open: "待处理",
  manual: "人工审核",
  approved: "已批准",
  declined: "已拒绝",
  approve: "审批中",
  decline: "拒绝中",
  report: "举报",
  appeal: "申诉",
  ticket: "工单通知",
  decision: "申请处理",
  application: "入群申请",
  bulletin: "定时消息",
  case_action: "工单操作",
  keyword: "关键词回复",
  guard: "消息审核",
  mod: "群管命令",
  penalty: "自动处罚",
  black: "黑名单",
  white: "白名单",
  filter: "免审核",
  verify: "免验证",
  scan: "成员巡检",
  mute: "禁言",
  unmute: "解除禁言",
  self_unmute: "自助解禁",
  choose_unmute: "选择解禁群组",
  ask_unmute: "自助解禁出题",
  del: "删帖",
  menu: "命令菜单",
  clear_menu: "清理历史菜单",
  external: "外部权限变化",
};
const login = reactive({ user: "", pass: "", code: "" });
const session = ref<Row>({}),
  busy = ref(false),
  tab = ref("overview"),
  page = ref(1),
  modal = ref(false);
const target = ref<Row>({}),
  rule = ref<Row>({}),
  search = ref("");
const roleNames: Row = {
  owner: "超级管理员",
  manager: "群组管理员",
  reviewer: "审核员",
  viewer: "只读用户",
};
const manage = computed(
  () =>
    !session.value.observe && ["owner", "manager"].includes(session.value.role),
);
const reviewable = computed(
  () => !session.value.observe && session.value.role !== "viewer",
);
const sections = computed(() =>
  Object.entries({
    工作台: ["overview", "groups", "members", "applications", "tickets"],
    安全防护: ["hits", "warnings", "lists", "raids"],
    统计分析: ["activity", "ranking", "invites", "violations"],
    日志中心: [
      "jobs",
      "actions",
      "deliveries",
      "alerts",
      "history",
      "legacy",
      "audit",
    ],
    管理: ["admins"],
  })
    .map(([name, keys]) => ({
      name,
      keys: keys.filter(
        (key) =>
          session.value.role === "owner" ||
          !["legacy", "audit", "admins"].includes(key),
      ),
    }))
    .filter((x) => x.keys.length),
);
const selected = ref<Row[]>([]);
const grant = reactive({ user: "", role: "viewer", chats: "" });
function changeRole() {
  run(async () => {
    const ids = grant.chats
      .split(/[,，\s]+/)
      .filter(Boolean)
      .map(Number);
    if (ids.some((id) => id >= 0 || !Number.isSafeInteger(id)))
      throw Error("请填写完整的负数群 ID");
    await ElMessageBox.confirm(
      `将 ${grant.user} 设为${roleNames[grant.role]}，并立即注销其会话？`,
      "变更授权",
    );
    await api("grant", { user: grant.user, policy: grant.role, ids });
    await refreshAfterWrite();
  });
}
function batch(policy: string) {
  run(async () => {
    const list = selected.value,
      chat = list[0]?.chat;
    if (!chat || list.some((r) => r.chat !== chat))
      throw Error("请仅选择同一个群的成员");
    await ElMessageBox.confirm(
      `对群 ${chat} 的 ${list.length} 名成员执行 ${policy}？`,
      "批量操作",
    );
    await api("batch", {
      chat,
      policy,
      ids: list.map((r) => r.uid),
      versions: Object.fromEntries(list.map((r) => [r.uid, String(r.version)])),
    });
    ElMessage.success("已提交，请在任务队列核对结果");
    await refreshAfterWrite();
  });
}
function exportRows() {
  const data = JSON.stringify(
    selected.value.length ? selected.value : shown.value,
    null,
    2,
  );
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([data], { type: "application/json" }));
  a.download = tab.value + ".json";
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 2000);
}
function useRules(row: Row, copy = false) {
  run(async () => {
    const chat = copy
      ? Number((await ElMessageBox.prompt("输入目标群 ID", "复制规则")).value)
      : row.chat;
    if (!Number.isSafeInteger(chat) || chat >= 0) throw Error("群 ID 无效");
    const current = await api("inspect", { chat });
    edit({ chat, ...current, rules: row.rules });
    target.value = { ...current, chat };
    ElMessage.info("已载入规则草稿，请逐项核对并保存");
  });
}
const rows = computed<Row[]>(() => session.value.items || []);
const query = ref("");
const since = ref(""),
  until = ref("");
const rangePages = [
  "activity",
  "violations",
  "ranking",
  "invites",
  "members",
  "jobs",
  "hits",
  "actions",
  "audit",
  "deliveries",
  "warnings",
  "alerts",
  "history",
  "tickets",
  "applications",
];
function applyRange() {
  run(() => load(tab.value, 1));
}
function ruleChanges(current: Row | undefined, next: Row) {
  const changes: string[] = [];
  const describe = (key: string, a: unknown, b: unknown) => {
    if ((a ?? "") !== (b ?? ""))
      changes.push(
        key + " " + String(a ?? "未设置") + " → " + String(b ?? "未设置"),
      );
  };
  describe("自助解禁", !!current?.self_unmute, !!next.self_unmute);
  for (const [key, label] of Object.entries({
    GlobalBan: "全局黑名单",
    Emergency: "紧急防护",
    Action: "自动审核",
    FloodAction: "刷屏处罚",
    Steps: "处罚阶梯",
    StrictLift: "严格解禁",
    AI: "AI 审核",
    RaidAt: "紧急阈值",
  }))
    describe(label, current?.guard?.[key], next.guard?.[key]);
  for (const [key, label] of Object.entries({
    Admission: "审批",
    Reports: "举报",
    LogChat: "通知目标",
  }))
    describe(label, current?.community?.[key], next.community?.[key]);
  return changes.join("，");
}
function distribute(row: Row) {
  run(async () => {
    const { value } = await ElMessageBox.prompt(
      "输入目标群 ID，使用英文逗号分隔，最多 10 个。目标群将使用这套完整规则。",
      "批量复制",
    );
    const ids = [...new Set(value.split(",").map(Number))] as number[];
    if (
      !ids.length ||
      ids.length > 10 ||
      ids.some((id) => !Number.isSafeInteger(id) || id >= 0 || id === row.chat)
    )
      throw Error("目标群 ID 有误");
    const revisions = new Map<number, number>();
    const changes: string[] = [];
    for (const chat of ids) {
      const current = await api("inspect", { chat });
      revisions.set(chat, current.revision);
      changes.push(
        chat +
          "：" +
          (ruleChanges(current.rules, row.rules) || "其他规则将一并覆盖"),
      );
      if (!row.rules.verify && (current.pending > 0 || current.rules?.verify))
        throw Error(`群 ${chat} 会关闭验证，请单独配置`);
    }
    await ElMessageBox.confirm(
      changes.join("；") + "。完整覆盖以上群的规则，确认继续？",
      "批量复制",
    );
    if (
      changes.some((line) =>
        /自助解禁|全局黑名单|紧急防护|自动审核|刷屏处罚|审批|通知目标/.test(
          line,
        ),
      )
    )
      await ElMessageBox.confirm(
        "以上配置包含敏感策略，可能自动处罚、解除个人权限限制或向其他群发送通知。请核对全部目标群。",
        "再次确认敏感变更",
        { type: "warning" },
      );
    const ok: number[] = [],
      failed: number[] = [];
    for (const chat of ids) {
      try {
        const res = await api("save", {
          chat,
          rules: row.rules,
          revision: revisions.get(chat),
          bulk: true,
          confirmSensitive: true,
          confirmPending: 0,
        });
        (res.confirmOffline ? failed : ok).push(chat);
      } catch {
        failed.push(chat);
      }
    }
    await refreshAfterWrite();
    await ElMessageBox.alert(
      `已保存 ${ok.length} 个群。未保存：${failed.join("、") || "无"}`,
      "批量结果",
    );
  });
}
const serverSearch = computed(() =>
  [
    "members",
    "groups",
    "jobs",
    "actions",
    "audit",
    "deliveries",
    "hits",
  ].includes(tab.value),
);
const shown = computed(() =>
  serverSearch.value
    ? rows.value
    : rows.value.filter((r) =>
        JSON.stringify(r).toLowerCase().includes(search.value.toLowerCase()),
      ),
);
const fields = computed(() =>
  Object.keys(rows.value[0] || {}).filter(
    (k) => !["rules", "version", "revision"].includes(k),
  ),
);
const ElDrawer = defineAsyncComponent(
  () => import("element-plus/es/components/drawer/index.mjs"),
);
const compact = window.matchMedia("(max-width: 880px)");
const mobile = ref(compact.matches),
  drawer = ref(false);
compact.addEventListener("change", () => {
  drawer.value = false;
  mobile.value = compact.matches;
});
const symbols: Record<string, typeof DataBoard> = {
  overview: DataBoard,
  groups: ChatDotRound,
  members: User,
  applications: Tickets,
  tickets: Service,
  hits: Warning,
  warnings: Bell,
  lists: List,
  raids: Lock,
  activity: TrendCharts,
  ranking: Histogram,
  invites: Link,
  violations: PieChart,
  jobs: Timer,
  actions: Operation,
  deliveries: Promotion,
  alerts: AlarmClock,
  history: Clock,
  legacy: FolderChecked,
  audit: Document,
  admins: Setting,
};
const metrics = computed<Row>(() => rows.value[0] || {});
const summaries = [
  { key: "managed", icon: ChatDotRound, page: "groups", tone: "blue" },
  { key: "passed", icon: CircleCheck, page: "members", tone: "green" },
  { key: "waiting", icon: Clock, page: "members", tone: "purple" },
  { key: "review", icon: View, page: "members", tone: "orange" },
];
const results = computed(
  () => Number(metrics.value.today_pass) + Number(metrics.value.today_fail),
);
const passShare = computed(() =>
  results.value ? (100 * Number(metrics.value.today_pass)) / results.value : 0,
);
const formatCount = (value: unknown) =>
  value == null ? "—" : Number(value).toLocaleString("zh-CN");
function navigate(key: string) {
  run(async () => {
    await load(key, 1);
    drawer.value = false;
    window.scrollTo(0, 0);
  });
}
const fmt = (key: string, value: any) =>
  key === "intended_until"
    ? value == null
      ? "—"
      : Number(value) === -1
        ? "解除限制"
        : Number(value) === 0
          ? "长期限制"
          : new Date(Number(value) * 1000).toLocaleString()
    : key === "delivery" && value === "pending"
      ? "待投递"
      : [
            "expires",
            "completed_at",
            "archived_at",
            "last_attempt",
            "next_check",
            "checked",
            "joined_at",
            "verified_at",
            "last_warning",
            "due",
            "stamp",
            "manual_until",
            "created",
          ].includes(key)
        ? value
          ? new Date(Number(value) * 1000).toLocaleString()
          : "—"
        : [
              "kind",
              "action",
              "requested_action",
              "result",
              "delivery",
              "status",
              "phase",
              "review_from",
              "state",
            ].includes(key)
          ? (labels[value] ?? value)
          : value;
class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}
async function api(path: string, data?: Row) {
  const res = await fetch("/api/" + path, {
    method: data ? "POST" : "GET",
    headers: {
      "Content-Type": "application/json",
      "X-CSRF-Token": session.value.csrf || "",
    },
    body: data ? JSON.stringify(data) : undefined,
  });
  if (res.status === 401) {
    session.value = {};
    modal.value = false;
  }
  if (res.status === 412 && path === "save") return { confirmOffline: true };
  if (!res.ok) throw new ApiError(res.status, await res.text());
  return res.json();
}
async function run(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  try {
    await fn();
  } catch (err) {
    if (err instanceof Error) ElMessage.error(err.message);
  } finally {
    busy.value = false;
  }
}
const cursors: string[] = [];
async function load(name = tab.value, n = page.value) {
  let before = "";
  if (
    ["jobs", "members", "history", "tickets", "actions", "deliveries"].includes(
      name,
    ) &&
    n > 1
  ) {
    if (n > page.value) {
      const last = rows.value.at(-1)!;
      cursors[n] = JSON.stringify(
        name === "jobs"
          ? [Number(last.status === "review"), last.id]
          : name === "members"
            ? [Number(last.phase === "review"), last.stamp, last.chat, last.uid]
            : [last.job ?? last.id],
      );
    }
    before = "&before=" + encodeURIComponent(cursors[n]);
  }
  const q = name === tab.value ? query.value : "";
  if (name !== tab.value) {
    since.value = "";
    until.value = "";
  }
  const range =
    (since.value
      ? "&since=" + Math.floor(Date.parse(since.value) / 1000)
      : "") +
    (until.value ? "&until=" + Math.floor(Date.parse(until.value) / 1000) : "");
  const data = await api(
    name + "?page=" + n + before + range + "&q=" + encodeURIComponent(q),
  );
  query.value = q;
  if (n === 1) cursors.length = 0;
  selected.value = [];
  session.value = data;
  tab.value = name;
  page.value = n;
  search.value = q;
}
async function refreshAfterWrite() {
  try {
    await load();
  } catch {
    ElMessage.warning("操作已提交，但列表刷新失败，请重新登录或刷新查看。");
  }
}
function saveOptions() {
  run(async () => {
    await ElMessageBox.confirm(
      "缩短保留时间后，下一次清理将移除超过期限的记录。确认保存？",
      "日志与安全设置",
    );
    await api("settings", { settings: session.value.settings });
    ElMessage.success("设置已更新");
    await refreshAfterWrite();
  });
}
function signIn() {
  run(async () => {
    await api("login", login);
    login.pass = "";
    login.code = "";
    await load("overview", 1);
  });
}
function addGroup() {
  run(async () => {
    const { value } = await ElMessageBox.prompt(
      "请输入完整的负数群 ID",
      "按 ID 配置群组",
      {
        inputPattern: /^-[1-9]\d{0,15}$/,
        inputErrorMessage: "请输入有效的群 ID",
      },
    );
    const chat = Number(value);
    if (!Number.isSafeInteger(chat)) throw Error("群 ID 超出有效范围");
    const info = await api("inspect", { chat });
    edit({ ...info, chat });
  });
}
function searchAll() {
  if (serverSearch.value)
    run(async () => {
      query.value = search.value;
      await load(tab.value, 1);
    });
}
const access = reactive({
  chat: "",
  ids: "",
  policy: "black",
  reason: "",
  days: 0,
});
function updateList() {
  run(async () => {
    const chat = Number(access.chat),
      ids = [
        ...new Set(
          access.ids
            .split(/[，,\s]+/)
            .filter(Boolean)
            .map(Number),
        ),
      ];
    if (
      !access.chat.trim() ||
      !Number.isSafeInteger(chat) ||
      chat > 0 ||
      !ids.length ||
      ids.length > 500 ||
      ids.some((id) => !Number.isSafeInteger(id) || id < 1)
    )
      throw Error("请输入有效群 ID 和 1–500 个成员 ID");
    await ElMessageBox.confirm(
      `确定更新群 ${chat} 的 ${ids.length} 条名单？`,
      "更新名单",
    );
    await api("list", {
      chat,
      ids,
      policy: access.policy,
      reason: access.reason,
      expires: access.days
        ? Math.floor(Date.now() / 1000) + 86400 * access.days
        : 0,
    });
    access.ids = "";
    await load("lists", 1);
  });
}
function handleCase(row: Row, policy: string) {
  const action = tab.value === "applications" ? "decide" : "ticket";
  run(async () => {
    await ElMessageBox.confirm(
      policy === "reconcile"
        ? "请先在 Telegram 核对申请。确认后转为人工处理，不会重新发送审批请求。"
        : `确认对群 ${row.chat} 的成员 ${row.uid} 执行「${policy}」？提交后请查看任务结果。`,
      "确认处理",
    );
    await api(action, { chat: row.chat, uid: row.uid, id: row.id, policy });
    await refreshAfterWrite();
  });
}
function scan(chat: number) {
  run(async () => {
    await api("scan", { chat });
    ElMessage.success("已提交核对，按最早核对时间处理最多 100 人");
  });
}
function edit(row: Row) {
  sample.value = "";
  target.value = row;
  const source = row.rules || session.value.defaults;
  rule.value = {
    ...JSON.parse(JSON.stringify(source)),
    guard: { ...source.guard },
    community: { ...source.community },
    keyword_enabled: !!source.keyword_enabled,
    keywords: (source.keywords || []).map((k: Row) => ({ ...k })),
  };
  modal.value = true;
}
const sample = ref("");
const preview = ref<Row | null>(null);
const previewKey = computed(() =>
  JSON.stringify([target.value.chat, rule.value.keywords, sample.value]),
);
watch(previewKey, () => {
  preview.value = null;
});
function testKeywords() {
  run(async () => {
    const key = previewKey.value;
    preview.value = null;
    const result = await api("keyword-test", {
      sample: sample.value,
      rules: { keywords: rule.value.keywords },
    });
    if (key === previewKey.value) preview.value = result;
  });
}
function addKeyword() {
  rule.value.keywords.push({ mode: "exact", word: "", reply: "" });
}
function save() {
  run(async () => {
    if (rule.value.keyword_enabled && !rule.value.keywords.length)
      throw Error("请添加关键词规则，或关闭关键词回复");
    const seen = new Set<string>();
    const keywords = rule.value.keywords.filter(
      (k: Row) => rule.value.keyword_enabled || k.word.trim() || k.reply.trim(),
    );
    for (const [index, k] of keywords.entries()) {
      const word = k.word.trim();
      if (!word || word.startsWith("/") || !k.reply.trim())
        throw Error(
          `请填写第 ${index + 1} 条关键词和回复，关键词不能以 / 开头`,
        );
      const key =
        k.mode + ":" + (k.mode === "regex" ? word : word.toLowerCase());
      if (seen.has(key)) throw Error(`第 ${index + 1} 条关键词重复`);
      seen.add(key);
    }
    if (
      [rule.value.guard.Action, rule.value.guard.FloodAction].some((action) =>
        ["steps", "ban", "kick", "mute"].includes(action),
      ) &&
      JSON.stringify(rule.value.guard) !==
        JSON.stringify(target.value.rules?.guard)
    )
      await ElMessageBox.confirm(
        "该策略会自动处罚普通成员，请确认已测试匹配条件和处罚顺序。",
        "开启自动处罚",
      );
    if (rule.value.self_unmute && !target.value.rules?.self_unmute)
      await ElMessageBox.confirm(
        "开启后，被其他管理员禁言的成员答题通过即可恢复群组默认权限，其他个人限制也会解除。确认开启？",
        "允许成员自助解禁",
      );
    if (
      !rule.value.verify &&
      (target.value.rules?.verify || target.value.pending > 0)
    )
      await ElMessageBox.confirm(
        `将取消本群 ${target.value.pending} 个待验证会话，在线时会核对后解除验证限制。手动禁言仍然有效。`,
        "关闭验证",
      );
    const payload = {
      chat: target.value.chat,
      revision: target.value.revision,
      confirmSensitive: true,
      rules: { ...rule.value, keywords },
      confirmPending: Number(target.value.pending || 0),
    };
    let result = await api("save", payload);
    if (result?.confirmOffline) {
      await ElMessageBox.confirm(
        "机器人已离群或无法访问该群。离线停用会取消未执行的群管操作，并将待验证和待解禁成员转为人工复核，不会修改 Telegram 权限。确定继续？",
        "确认离线停用",
      );
      result = await api("save", { ...payload, confirmOffline: true });
    }
    modal.value = false;
    if (result?.offline) {
      ElMessage.warning(
        "已离线关闭群规则。未修改 Telegram 权限，请人工核对待复核成员。",
      );
    } else {
      ElMessage.success("群规则已保存");
    }
    await refreshAfterWrite();
  });
}
function inspect(row: Row) {
  run(async () => {
    const m = await api("inspect", { chat: row.chat });
    await ElMessageBox.alert(
      [
        m.title,
        labels[m.status] || m.status,
        "删帖 " + (m.delete ? "已授权" : "无权限"),
        "限制成员 " + (m.restrict ? "已授权" : "无权限"),
      ].join(" · "),
      "实时权限",
    );
  });
}
function review(row: Row) {
  run(async () => {
    const member = tab.value === "members";
    await ElMessageBox.confirm(
      member
        ? "仅当成员已恢复普通权限才结束复核。已通过的成员保留通过状态，仍需验证的成员转为待补验。"
        : "此操作仅关闭任务记录，不会重放操作、解除限制或结束成员复核。请先在 Telegram 核实结果，并在成员管理中检查对应成员。",
      "人工核对",
    );
    const result = await api(member ? "review" : "close", {
      chat: row.chat,
      uid: row.uid,
      id: row.id,
      version: row.version,
    });
    if (member) {
      const task = `核对任务 #${result.job}`;
      ElMessage.info(task + " 已提交");
      try {
        for (let i = 0; i < 6; i++) {
          await new Promise((resolve) => setTimeout(resolve, 600));
          const state = await api("review-status?id=" + result.job);
          if (state.status === "done") {
            if (state.note) ElMessage.warning(state.note);
            else ElMessage.success("成员核对完成");
            break;
          }
          if (state.status === "review") {
            ElMessage.warning(task + " 未完成，" + state.note);
            break;
          }
          if (i === 5) ElMessage.info(task + " 仍在处理，请在任务队列查看结果");
        }
      } catch {
        ElMessage.warning(task + " 已提交，暂时无法获取结果");
      }
    } else ElMessage.success("已关闭任务记录");
    await refreshAfterWrite();
  });
}
onMounted(async () => {
  try {
    await load();
  } catch (e) {
    if (!(e instanceof ApiError && e.status === 401))
      ElMessage.error("管理服务暂不可用，请稍后刷新。");
  }
});
</script>
<template>
  <div v-if="!session.user" class="signin">
    <el-card class="box" shadow="never"
      ><span class="mark" aria-hidden="true"
        ><svg viewBox="0 0 40 40">
          <path
            fill="currentColor"
            d="M6 19 32 8q2-1 1.5 2l-5 22q-.5 2-2.5.6L15 24l13-12-16 10-6-1q-2-.8 0-2Z"
          /></svg></span
      ><b>Telegram Groups</b>
      <h1>登录群管理后台</h1>
      <el-form label-position="top" @submit.prevent="signIn"
        ><el-form-item label="管理员账号"
          ><el-input v-model.trim="login.user" autocomplete="username"
        /></el-form-item>
        <el-form-item label="密码"
          ><el-input
            v-model="login.pass"
            type="password"
            autocomplete="current-password"
            show-password
        /></el-form-item>
        <el-form-item label="动态验证码（如已启用）"
          ><el-input
            v-model.trim="login.code"
            maxlength="6"
            inputmode="numeric"
            autocomplete="one-time-code"
        /></el-form-item>
        <el-button
          native-type="submit"
          :loading="busy"
          type="primary"
          style="width: 100%"
          >登录</el-button
        ></el-form
      ></el-card
    >
  </div>
  <div v-else class="layout">
    <component
      :is="mobile ? ElDrawer : 'aside'"
      v-bind="
        mobile
          ? {
              modelValue: drawer,
              direction: 'ltr',
              size: 'min(316px,90vw)',
              withHeader: false,
              title: '管理导航',
            }
          : {}
      "
      @update:model-value="drawer = $event"
      class="sidebar"
    >
      <div class="brand">
        <span class="mark" aria-hidden="true"
          ><svg viewBox="0 0 40 40">
            <path
              fill="currentColor"
              d="M6 19 32 8q2-1 1.5 2l-5 22q-.5 2-2.5.6L15 24l13-12-16 10-6-1q-2-.8 0-2Z"
            /></svg></span
        ><strong>Telegram Groups</strong
        ><button
          v-if="mobile"
          class="plain"
          aria-label="关闭导航"
          @click="drawer = false"
        >
          <Close />
        </button>
      </div>
      <small class="identity"
        >@{{ session.bot }}<br v-if="mobile" /><span v-if="mobile"
          >{{ session.user }} · {{ roleNames[session.role] }}</span
        ></small
      >
      <nav aria-label="管理导航">
        <template v-for="part in sections" :key="part.name">
          <span class="nav-group">{{ part.name }}</span>
          <button
            v-for="key in part.keys"
            :key="key"
            :class="{ active: tab === key }"
            :aria-current="tab === key ? 'page' : undefined"
            @click="navigate(key)"
          >
            <component :is="symbols[key]" aria-hidden="true" />{{ pages[key] }}
          </button></template
        >
      </nav>
    </component>
    <main>
      <header>
        <div class="heading">
          <button
            v-if="mobile"
            class="plain"
            aria-label="打开导航"
            @click="drawer = true"
          >
            <Menu />
          </button>
          <h1>{{ pages[tab] }}</h1>
        </div>
        <div class="tools">
          <small>{{ session.user }} · {{ roleNames[session.role] }}</small>
          <el-button
            aria-label="刷新"
            :icon="Refresh"
            :loading="busy"
            @click="run(() => load())"
            ><span>刷新</span></el-button
          >
          <el-button
            aria-label="退出"
            :icon="SwitchButton"
            @click="
              run(async () => {
                await api('logout', {});
                session = {};
              })
            "
            >退出</el-button
          >
        </div>
      </header>
      <el-alert
        v-if="session.observe"
        title="观察模式 · 只记录群目录、成员变化和接收进度，不执行管理操作。切换前需核对观察期间的成员变化。"
        type="warning"
        :closable="false"
      />
      <template v-if="tab === 'overview'">
        <div class="botline">
          <span
            class="status"
            :class="{ late: !(session.poll * 1000 > Date.now() - 90000) }"
            >{{
              session.poll * 1000 > Date.now() - 90000 ? "轮询正常" : "等待轮询"
            }}</span
          ><b>@{{ session.bot }}</b
          ><small>最近检查 {{ fmt("created", session.poll) }}</small>
        </div>
        <section class="summary" aria-label="群组与成员">
          <template v-for="item in summaries" :key="item.key">
            <article v-if="item.key in metrics">
              <button
                :title="`查看${pages[item.page]}`"
                :class="item.tone"
                @click="navigate(item.page)"
              >
                <span class="glyph"
                  ><component :is="item.icon" aria-hidden="true"
                /></span>
                {{ titles[item.key] }}<ArrowRight aria-hidden="true" />
                <strong>{{ formatCount(metrics[item.key]) }}</strong>
              </button>
            </article>
          </template>
        </section>
        <div class="panels">
          <section v-if="'today_pass' in metrics" class="panel">
            <h2>今日验证 <small>北京时间</small></h2>
            <div class="verification">
              <div
                title="今日通过次数 ÷（今日通过次数 + 今日未通过次数）"
                class="ring"
                :class="{ empty: !results }"
                :style="{ '--pass': passShare + '%' }"
              >
                <div>
                  <strong>{{
                    results ? Number(passShare.toFixed(1)) + "%" : "—"
                  }}</strong
                  ><small>通过占比</small>
                </div>
              </div>
              <dl>
                <div
                  v-for="key in ['today_join', 'today_pass', 'today_fail']"
                  :key="key"
                >
                  <dt>{{ titles[key] }}</dt>
                  <dd>{{ formatCount(metrics[key]) }}</dd>
                </div>
              </dl>
            </div>
          </section>
          <section class="panel">
            <h2>
              处理状态<button class="text-link" @click="navigate('jobs')">
                查看任务<ArrowRight aria-hidden="true" />
              </button>
            </h2>
            <dl>
              <template
                v-for="key in ['failed', 'queued', 'queue_lag', 'muted']"
                :key="key"
              >
                <div v-if="key in metrics">
                  <dt>{{ titles[key] }}</dt>
                  <dd
                    :class="{
                      attention: key === 'failed' && Number(metrics[key]) > 0,
                    }"
                  >
                    {{ formatCount(metrics[key]) }}
                  </dd>
                </div></template
              >
            </dl>
          </section>
        </div>
        <section class="panel system">
          <h2><Connection aria-hidden="true" />系统运行</h2>
          <div>
            MySQL 连接 <b>{{ session.connections }} / 10</b>
          </div>
          <div v-if="'api_errors' in metrics">
            {{ titles.api_errors }} <b>{{ formatCount(metrics.api_errors) }}</b>
          </div>
          <button class="text-link" @click="navigate('alerts')">
            查看告警<ArrowRight aria-hidden="true" />
          </button>
        </section>
      </template>
      <template v-else>
        <el-card v-if="tab === 'admins'" shadow="never"
          ><h3>机器人与访问控制</h3>
          <p>
            当前机器人 @{{ session.bot }} ·
            {{ session.observe ? "只读观察" : "执行群管" }} · 人工审批入群
          </p>
          <p>
            通过服务环境变量更换凭据或调整运行模式。使用本机 admin
            命令创建管理员及启用动态验证码。新会话按下方设置过期。
          </p>
          <el-form label-width="182px" label-position="left"
            ><el-form-item label="登录会话（小时）"
              ><el-input-number
                v-model="session.settings.sessionHours"
                :min="1"
                :max="24" /></el-form-item
            ><el-form-item label="操作与投递日志（天）"
              ><el-input-number
                v-model="session.settings.logDays"
                :min="7"
                :max="365" /></el-form-item
            ><el-form-item label="后台审计日志（天）"
              ><el-input-number
                v-model="session.settings.auditDays"
                :min="30"
                :max="730" /></el-form-item
            ><el-button
              type="primary"
              @click="saveOptions"
              :disabled="session.observe"
              >保存系统设置</el-button
            ></el-form
          ></el-card
        >
        <el-card v-if="tab === 'admins' && manage">
          <h3>管理员授权</h3>
          <el-select v-model="grant.user" placeholder="选择账号"
            ><el-option
              v-for="a in rows"
              :key="a.username"
              :label="a.username"
              :value="a.username"
              :disabled="a.username === session.user"
          /></el-select>
          <el-select v-model="grant.role"
            ><el-option
              v-for="(name, key) in roleNames"
              :key="key"
              :value="key"
              :label="name"
          /></el-select>
          <el-input
            v-if="grant.role !== 'owner'"
            v-model="grant.chats"
            placeholder="授权群 ID，逗号分隔，留空无权限"
          />
          <el-button :disabled="!grant.user || busy" @click="changeRole"
            >更新授权</el-button
          ></el-card
        >
        <el-card v-if="tab === 'lists' && manage">
          <el-form inline
            ><el-input
              v-model="access.chat"
              placeholder="群 ID，0 为全局黑名单"
            />
            <el-input
              v-model="access.ids"
              type="textarea"
              placeholder="成员 ID，空格、逗号或换行分隔"
            />
            <el-input
              v-model="access.reason"
              placeholder="原因"
              maxlength="180"
            />
            <el-select v-model="access.policy"
              ><el-option
                v-for="p in ['black', 'white', 'filter', 'verify', 'remove']"
                :key="p"
                :value="p"
                :label="labels[p] || '移出名单'"
            /></el-select>
            有效天数（0 永久）<el-input-number
              v-model="access.days"
              :min="0"
              :max="3650"
            />
            <el-button @click="updateList">更新名单</el-button></el-form
          ></el-card
        >
        <div class="bar">
          <el-button
            v-if="tab === 'groups'"
            type="primary"
            :disabled="!manage"
            @click="addGroup"
            >按 ID 配置</el-button
          >
          <el-input
            v-model="search"
            :prefix-icon="Search"
            :placeholder="
              serverSearch
                ? '搜索全部记录，回车查询'
                : '筛选本页 ID、名称或状态'
            "
            @keyup.enter="searchAll"
            @clear="searchAll"
            clearable
            style="max-width: 280px"
          /><small>第 {{ page }} 页</small>
        </div>
        <div v-if="rangePages.includes(tab)" class="range">
          <input aria-label="起始时间" type="datetime-local" v-model="since" />
          至
          <input aria-label="截止时间" type="datetime-local" v-model="until" />
          <el-button size="small" @click="applyRange">筛选时间</el-button>
        </div>
        <div class="commands">
          <el-button v-if="tab !== 'admins'" size="small" @click="exportRows"
            >导出选中或本页</el-button
          >
          <template v-if="tab === 'members' && manage">
            <el-button
              v-for="(label, key) in {
                scan: '批量核对',
                mute: '批量禁言',
                unmute: '解除本机禁言',
                remind: '提醒补验',
              }"
              size="small"
              :key="key"
              :disabled="!selected.length || busy"
              @click="batch(key)"
              >{{ label }}</el-button
            >
          </template>
        </div>
        <el-table
          :data="shown"
          empty-text="暂无记录"
          stripe
          @selection-change="selected = $event"
        >
          <el-table-column
            v-if="tab === 'members'"
            type="selection"
            width="44"
          />
          <el-table-column
            v-for="field in fields"
            :key="field"
            :label="titles[field] || field"
            :min-width="
              [
                'uid',
                'chat',
                'stamp',
                'created',
                'due',
                'manual_until',
                'note',
              ].includes(field)
                ? 166
                : 106
            "
          >
            <template #default="{ row }">{{
              fmt(field, row[field])
            }}</template></el-table-column
          >
          <el-table-column v-if="tab === 'groups'" label="规则" min-width="170"
            ><template #default="{ row }">{{
              row.rules
                ? ["verify", "mute", "self_unmute", "delete", "keyword_enabled"]
                    .filter((k) => row.rules[k])
                    .map(
                      (k) =>
                        (
                          ({
                            verify: "验证",
                            mute: "禁言",
                            self_unmute: "自助解禁",
                            delete: "删帖",
                            keyword_enabled: "关键词回复",
                          }) as Row
                        )[k],
                    )
                    .join(" · ") || "均已关闭"
                : "未配置"
            }}</template></el-table-column
          >
          <el-table-column
            v-if="
              [
                'groups',
                'members',
                'jobs',
                'applications',
                'tickets',
                'history',
              ].includes(tab)
            "
            label="操作"
            fixed="right"
            min-width="146"
          >
            <template #default="{ row }"
              ><el-button
                v-if="tab === 'history'"
                link
                :disabled="!manage"
                @click="useRules(row)"
                >载入旧版</el-button
              ><template
                v-else-if="
                  tab === 'applications' &&
                  ['open', 'manual'].includes(row.status)
                "
              >
                <el-button
                  v-for="(label, key) in { approve: '批准', decline: '拒绝' }"
                  :key="key"
                  link
                  type="primary"
                  :disabled="busy || !reviewable"
                  @click="handleCase(row, key)"
                  >{{ label }}</el-button
                > </template
              ><el-button
                v-else-if="tab === 'applications' && row.status === 'check'"
                link
                type="primary"
                :disabled="busy || !reviewable"
                @click="handleCase(row, 'reconcile')"
                >已核对，转人工</el-button
              ><template v-else-if="tab === 'tickets' && row.status === 'open'">
                <el-button
                  v-for="(label, key) in row.kind === 'report'
                    ? {
                        delete: '删帖',
                        warn: '警告',
                        mute: '禁言',
                        ban: '封禁',
                        ignore: '忽略',
                      }
                    : { close: '结案' }"
                  :key="key"
                  link
                  type="primary"
                  :disabled="busy || !reviewable"
                  @click="handleCase(row, String(key))"
                  >{{ label }}</el-button
                > </template
              ><template v-else-if="tab === 'groups'"
                ><el-button link type="primary" @click="inspect(row)"
                  >权限检查</el-button
                ><el-button
                  v-if="row.rules"
                  link
                  :disabled="!reviewable"
                  @click="scan(row.chat)"
                  >批量核对</el-button
                ><el-button
                  link
                  type="primary"
                  :disabled="!manage"
                  @click="edit(row)"
                  >配置</el-button
                ><el-button
                  v-if="row.rules && manage"
                  link
                  @click="useRules(row, true)"
                  >复制</el-button
                ><el-button
                  v-if="row.rules && manage"
                  link
                  @click="distribute(row)"
                  >批量复制</el-button
                ></template
              >
              <el-button
                v-else-if="
                  ['review', 'unlocking', 'kicking'].includes(row.phase) ||
                  row.status === 'review'
                "
                type="primary"
                link
                :disabled="!reviewable || busy"
                @click="review(row)"
                >{{
                  tab === "members" ? "重新核对" : "仅关闭任务记录"
                }}</el-button
              ></template
            >
          </el-table-column></el-table
        >
        <footer>
          <el-button
            :disabled="page === 1"
            @click="run(() => load(tab, page - 1))"
            >上一页</el-button
          ><el-button
            :disabled="rows.length < 50"
            @click="run(() => load(tab, page + 1))"
            >下一页</el-button
          >
        </footer>
      </template>
    </main>
    <el-dialog
      v-model="modal"
      :title="target.title + ' · 群规则'"
      width="min(94vw,640px)"
      class="rules"
    >
      <el-form label-width="150px" label-position="left">
        <details v-if="rule.community" class="policy">
          <summary>入群申请、举报与公告</summary>
          <el-input
            type="textarea"
            v-model="rule.community.Commands"
            placeholder="自定义命令，每行 /price=请查看置顶消息"
          />
          <el-form-item label="入群申请"
            ><el-select v-model="rule.community.Admission" placeholder="关闭">
              <el-option label="关闭" value="" /><el-option
                label="人工审批"
                value="manual" /><el-option
                label="答题通过自动批准"
                value="quiz" /></el-select
          ></el-form-item>
          <el-checkbox v-model="rule.community.Reports"
            >启用 /report 和私聊 /appeal</el-checkbox
          >
          <el-form-item label="通知群 ID"
            ><el-input-number
              v-model="rule.community.LogChat"
              :max="0"
              :controls="false"
          /></el-form-item>
          <el-input
            type="textarea"
            v-model="rule.community.Welcome"
            maxlength="900"
            placeholder="自定义欢迎消息"
          />
          <small
            >支持 {name} {username} {id} {mention} {group} {count} {time}
            {rules}</small
          >
          <el-input
            v-model="rule.community.Photo"
            placeholder="欢迎图片 HTTPS 地址"
          />
          <el-input v-model="rule.community.Button" placeholder="按钮文字" />
          <el-input
            v-model="rule.community.Link"
            placeholder="按钮 HTTPS 链接"
          />
          <el-form-item label="欢迎保留秒数"
            ><el-input-number
              v-model="rule.community.WelcomeTTL"
              :min="-1"
              :max="86400"
          /></el-form-item>
          <small>0 默认 300 秒，-1 永久保留。</small>
          <el-input
            v-model="rule.community.Farewell"
            placeholder="离群通知，可用 {name} 和 {id}"
          />
          <el-input
            type="textarea"
            v-model="rule.community.Announcement"
            maxlength="3000"
            placeholder="定时公告，留空关闭"
          />
          <template v-if="rule.community.Announcement">
            <el-input
              v-model="rule.community.Clock"
              placeholder="北京时间 HH:mm"
            />
            <el-form-item label="每周几，0 每天"
              ><el-input-number
                v-model="rule.community.Weekday"
                :min="0"
                :max="7"
            /></el-form-item>
            <el-input
              v-model="rule.community.Once"
              placeholder="可选单次日期 YYYY-MM-DD，优先于周期"
            />
          </template>
        </details>
        <details v-if="rule.guard" class="policy">
          <summary>安全防护和自动核对</summary>
          <el-checkbox v-model="rule.guard.CleanService"
            >清理进退群和置顶通知</el-checkbox
          >
          <el-checkbox v-model="rule.guard.StrictLift"
            >自助解禁遇到混合权限时交管理员处理</el-checkbox
          >
          <el-checkbox v-model="rule.guard.Stats"
            >统计活跃、增长与邀请来源</el-checkbox
          >
          <el-checkbox v-model="rule.guard.Tools">管理员扩展命令</el-checkbox>
          <el-checkbox v-model="rule.guard.GlobalBan"
            >启用全局黑名单</el-checkbox
          >
          <el-checkbox v-model="rule.guard.Emergency">紧急入群防护</el-checkbox>
          <el-input
            type="textarea"
            v-model="rule.guard.RulesText"
            placeholder="群规 /rules"
          />
          <el-input
            v-model="rule.guard.Steps"
            placeholder="处罚顺序 warn,10m,1h,1d,kick"
          />
          <el-form-item
            v-for="(label, key) in {
              WarnDays: '警告天数（默认30）',
              AlertAt: '每分钟警戒人数',
              RaidAt: '每分钟紧急人数',
              RaidMinutes: '防护分钟',
            }"
            :key="key"
            :label="label"
          >
            <el-input-number
              :min="0"
              :max="key === 'WarnDays' ? 365 : 1440"
              v-model="rule.guard[key]"
          /></el-form-item>
          <small
            >入群阈值 0
            关闭。紧急模式下暂停欢迎和群内提示，未启用验证时临时禁言新成员。自动禁言需开启手动禁言。</small
          >
          <el-checkbox v-model="rule.guard.AutoCheck"
            >每小时核对待复核成员</el-checkbox
          >
          <el-form-item label="关键词冷却（秒）"
            ><el-input-number
              v-model="rule.guard.Cooldown"
              :min="0"
              :max="86400"
          /></el-form-item>
          <el-form-item label="消息审核"
            ><el-select v-model="rule.guard.Action" placeholder="关闭">
              <el-option
                v-for="(name, k) in {
                  '': '关闭',
                  log: '仅记录',
                  review: '人工审核',
                  delete: '删除',
                  warn: '警告',
                  steps: '阶梯处罚',
                  mute: '定时禁言',
                  kick: '移出',
                  ban: '永久封禁',
                }"
                :key="k"
                :value="k"
                :label="name" /></el-select
          ></el-form-item>
          <template v-if="rule.guard.Action">
            <el-form-item label="刷屏独立策略"
              ><el-select
                v-model="rule.guard.FloodAction"
                placeholder="沿用审核策略"
                ><el-option
                  v-for="(label, key) in {
                    '': '沿用审核策略',
                    log: '仅记录',
                    review: '复核',
                    warn: '警告',
                    delete: '删除',
                    steps: '阶梯处罚',
                    mute: '禁言',
                    kick: '移出',
                    ban: '封禁',
                  }"
                  :key="key"
                  :value="key"
                  :label="label" /></el-select
            ></el-form-item>
            <el-checkbox v-model="rule.guard.AI"
              >本机 AI 辅助复核（发送正文至本机分类服务）</el-checkbox
            >
            <el-form-item label="新人保护小时"
              ><el-input-number
                v-model="rule.guard.NewHours"
                :min="0"
                :max="168"
            /></el-form-item>
            <small
              >保护期内禁止链接和媒体。夜间时段使用北京时间，起止相同表示关闭。命中后执行上方审核策略。</small
            >
            <el-form-item
              v-for="(label, key) in {
                NightStart: '夜间开始时',
                NightEnd: '夜间结束时',
              }"
              :key="key"
              :label="label"
              ><el-input-number v-model="rule.guard[key]" :min="0" :max="23"
            /></el-form-item>
            <el-select
              multiple
              placeholder="限制媒体类型"
              :model-value="
                (rule.guard.BlockMedia || '').split(',').filter(Boolean)
              "
              @update:model-value="
                (values: string[]) => (rule.guard.BlockMedia = values.join(','))
              "
              ><el-option
                v-for="(label, key) in {
                  photo: '图片',
                  video: '视频',
                  animation: '动图',
                  document: '文件',
                  audio: '语音和音频',
                  sticker: '贴纸',
                }"
                :key="key"
                :label="label"
                :value="key"
            /></el-select>
            <el-checkbox
              v-for="(name, k) in {
                Links: '网址',
                Telegram: 'TG 链接',
                Forward: '转发',
                Mentions: '提及成员',
                Emoji: '自定义表情',
                ByTopic: '话题独立计数',
              }"
              :key="k"
              v-model="rule.guard[k]"
              >{{ name }}</el-checkbox
            >
            <el-input
              type="textarea"
              v-model="rule.guard.Words"
              placeholder="敏感词，每行一个"
            />
            <el-input
              v-model="rule.guard.Pattern"
              placeholder="审核正则（可选）"
            />
            <small>以下为允许的最大条数或人数，0 表示关闭。</small>
            <el-form-item
              v-for="(name, k) in {
                Flood: '10 秒发言',
                Repeat: '30 秒重复',
                Cross: '30 秒同文人数',
                Media: '10 秒媒体',
                Stickers: '10 秒贴纸',
                LinkLimit: '60 秒链接',
                Tags: '单条提及人数',
              }"
              :key="k"
              :label="name"
              ><el-input-number v-model="rule.guard[k]" :min="0" :max="500"
            /></el-form-item>
          </template>
        </details>
        <el-form-item label="关键词回复">
          <el-switch
            v-model="rule.keyword_enabled"
            aria-label="关键词回复"
            @change="
              rule.keyword_enabled && !rule.keywords.length && addKeyword()
            "
          />
          <small v-if="!rule.keyword_enabled && rule.keywords?.length"
            >已暂停，保留 {{ rule.keywords.length }} 条规则</small
          >
        </el-form-item>
        <div
          v-if="rule.keyword_enabled || rule.keywords?.length"
          class="keywords"
        >
          <small
            >精确匹配优先，其余按列表顺序取第一条。忽略首尾空格，只有正则默认区分大小写。</small
          >
          <div v-for="(item, i) in rule.keywords" :key="i" class="keyword-row">
            <el-select v-model="item.mode" aria-label="匹配方式">
              <el-option label="精确匹配" value="exact" />
              <el-option label="包含匹配" value="contains" />
              <el-option label="正则匹配" value="regex" />
            </el-select>
            <el-input
              v-model="item.word"
              :placeholder="
                item.mode === 'regex' ? '如 ^查询(.+)$' : '关键词，如 群规'
              "
              :maxlength="item.mode === 'regex' ? 256 : 64"
            />
            <el-button link type="danger" @click="rule.keywords.splice(i, 1)"
              >删除</el-button
            >
            <el-input
              v-model="item.reply"
              type="textarea"
              placeholder="回复内容（纯文本）"
              :autosize="{ minRows: 2, maxRows: 5 }"
              maxlength="500"
              show-word-limit
            />
            <small v-if="item.mode === 'regex'"
              >Go RE2 语法，最多 256 字。用 (?i) 忽略大小写。回复中 $0
              表示命中内容，$1、$2 表示捕获组，$$ 表示美元符号。展开后最多 500
              字。</small
            >
          </div>
          <el-button
            link
            type="primary"
            :disabled="rule.keywords.length >= 10"
            @click="addKeyword"
          >
            ＋ 添加规则（{{ rule.keywords.length }}/10）
          </el-button>
          <div v-if="rule.keywords.length" class="keyword-test">
            <el-input
              v-model="sample"
              type="textarea"
              maxlength="4096"
              placeholder="输入测试消息，不会发送到群里"
            />
            <el-button :disabled="busy || !sample.trim()" @click="testKeywords"
              >测试匹配</el-button
            >
            <div v-if="preview" role="status">
              {{
                preview.matched
                  ? `命中第 ${preview.number} 条规则`
                  : "未匹配到规则"
              }}
              <div v-if="preview.matched" class="keyword-preview">
                {{ preview.reply }}
              </div>
            </div>
          </div>
        </div>
        <el-form-item label="允许管理员删帖"
          ><el-switch v-model="rule.delete"
        /></el-form-item>
        <el-form-item label="手动禁言"
          ><el-switch
            v-model="rule.mute"
            @change="!rule.mute && (rule.self_unmute = false)"
        /></el-form-item>
        <el-form-item label="允许自助解禁">
          <el-switch v-model="rule.self_unmute" :disabled="!rule.mute" />
          <small
            >被其他管理员禁言的成员可私聊 /unmute
            答题解禁。通过后恢复群组默认权限，答错不会移出群组。</small
          >
        </el-form-item>
        <el-form-item label="默认禁言（分钟）"
          ><el-input-number
            v-model="rule.default_minutes"
            :min="1"
            :max="rule.max_minutes"
        /></el-form-item>
        <el-form-item label="禁言上限（分钟）"
          ><el-input-number v-model="rule.max_minutes" :min="1" :max="10080"
        /></el-form-item>
        <el-form-item label="入群验证"
          ><el-switch v-model="rule.verify"
        /></el-form-item>
        <el-form-item label="验证时间（分钟）"
          ><el-input-number v-model="rule.verify_minutes" :min="1" :max="1440"
        /></el-form-item>
        <el-form-item label="答题次数"
          ><el-input-number v-model="rule.attempts" :min="1" :max="20"
        /></el-form-item>
        <el-form-item label="冷却（分钟）"
          ><el-input-number
            v-model="rule.cooldown_minutes"
            :min="0"
            :max="1440"
        /></el-form-item>
        <el-form-item label="失败处理"
          ><el-radio-group v-model="rule.failure"
            ><el-radio-button value="hold">保持禁言</el-radio-button
            ><el-radio-button value="kick"
              >移出群组</el-radio-button
            ></el-radio-group
          ></el-form-item
        > </el-form
      ><template #footer
        ><el-button @click="modal = false">取消</el-button
        ><el-button type="primary" :loading="busy" @click="save"
          >保存规则</el-button
        ></template
      ></el-dialog
    >
  </div>
</template>
<style src="./admin.css"></style>
