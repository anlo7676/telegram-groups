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
  Close,
} from "@element-plus/icons-vue";
import { ElMessage, ElMessageBox } from "element-plus";
type Row = Record<string, any>;
import { pages, labels, titles, fmt, ruleSummary, reviewInfo } from "./display";
import { createApi, ApiError } from "./api";
import Overview from "./Overview.vue";
import SignIn from "./SignIn.vue";
import CommunityRules from "./CommunityRules.vue";
import GuardRules from "./GuardRules.vue";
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

function navigate(key: string) {
  run(async () => {
    await load(key, 1);
    drawer.value = false;
    window.scrollTo(0, 0);
  });
}
function clearSession() {
  Object.assign(access, {
    chat: "",
    ids: "",
    policy: "black",
    reason: "",
    days: 0,
  });
  Object.assign(grant, { user: "", role: "viewer", chats: "" });
  tab.value = "overview";
  page.value = 1;
  search.value = query.value = since.value = until.value = sample.value = "";
  preview.value = null;
  cursors.length = 0;
  session.value = {};
  modal.value = false;
  drawer.value = false;
  selected.value = [];
  rule.value = {};
  target.value = {};
}
const api = createApi(() => session.value.csrf || "", clearSession);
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
function signIn(login: Row) {
  run(async () => {
    await api("login", login);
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
        ? action === "ticket"
          ? "请先在 Telegram 核对实际结果。确认后仅标记工单已核对，不会重复处罚。"
          : "请先在 Telegram 核对申请。确认后转为人工处理，不会重新发送审批请求。"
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
            if (state.note)
              ElMessage.warning(state.note + " · " + reviewInfo(state));
            else ElMessage.success("成员核对完成 · " + reviewInfo(state));
            break;
          }
          if (state.status === "review") {
            ElMessage.warning(
              task +
                " 未完成，" +
                state.note +
                " · 最近核对 " +
                reviewInfo(state),
            );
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
  <SignIn v-if="!session.user" :busy="busy" @submit="signIn" />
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
                clearSession();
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
      <Overview
        v-if="tab === 'overview'"
        :api="api"
        :session="session"
        @navigate="navigate"
      />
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
              ruleSummary(row.rules)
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
              ><el-button
                v-else-if="tab === 'tickets' && row.status === 'check'"
                link
                type="primary"
                :disabled="busy || !reviewable"
                @click="handleCase(row, 'reconcile')"
                >确认已核对</el-button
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
        <CommunityRules v-model="rule" /><GuardRules v-model="rule" />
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
