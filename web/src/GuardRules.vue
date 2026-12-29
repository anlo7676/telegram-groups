<script setup lang="ts">
const rule = defineModel<Record<string, any>>({ required: true });
</script>
<template>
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
    <el-checkbox v-model="rule.guard.GlobalBan">启用全局黑名单</el-checkbox>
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
      ><el-input-number v-model="rule.guard.Cooldown" :min="0" :max="86400"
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
        ><el-select v-model="rule.guard.FloodAction" placeholder="沿用审核策略"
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
        ><el-input-number v-model="rule.guard.NewHours" :min="0" :max="168"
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
        :model-value="(rule.guard.BlockMedia || '').split(',').filter(Boolean)"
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
      <el-input v-model="rule.guard.Pattern" placeholder="审核正则（可选）" />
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
</template>
