<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted } from "vue";
import {
  ChatDotRound,
  CircleCheck,
  Clock,
  View,
  ArrowRight,
  Connection,
} from "@element-plus/icons-vue";
import { titles, pages, fmt } from "./display";
type Row = Record<string, any>;
const props = defineProps<{
  session: Row;
  api: (path: string) => Promise<Row>;
}>();
const emit = defineEmits<{ navigate: [page: string] }>();
const navigate = (page: string) => emit("navigate", page);
const metrics = computed<Row>(() => props.session.items?.[0] || {});
const clock = ref(props.session.time * 1000 || Date.now()),
  unavailable = ref(false);
const healthy = computed(
  () => props.session.poll * 1000 > clock.value - 90000 && !unavailable.value,
);
let timer: number,
  inFlight = false;
async function refresh() {
  if (document.hidden || inFlight) return;
  inFlight = true;
  const current = props.session;
  try {
    const data = await props.api("runtime");
    if (current !== props.session) return;
    clock.value = data.time * 1000 || Date.now();
    current.poll = data.poll;
    current.connections = data.connections;
    unavailable.value = false;
  } catch {
    unavailable.value = true;
  } finally {
    inFlight = false;
  }
}
onMounted(() => {
  timer = window.setInterval(refresh, 15000);
  document.addEventListener("visibilitychange", refresh);
});
onUnmounted(() => {
  clearInterval(timer);
  document.removeEventListener("visibilitychange", refresh);
});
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
</script>
<template>
  <div class="botline">
    <span class="status" :class="{ late: !healthy }">{{
      healthy ? "轮询正常" : unavailable ? "状态获取失败" : "等待轮询"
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
