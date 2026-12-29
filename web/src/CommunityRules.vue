<script setup lang="ts">
const rule = defineModel<Record<string, any>>({ required: true });
</script>
<template>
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
    <el-input v-model="rule.community.Link" placeholder="按钮 HTTPS 链接" />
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
      <el-input v-model="rule.community.Clock" placeholder="北京时间 HH:mm" />
      <el-form-item label="每周几，0 每天"
        ><el-input-number v-model="rule.community.Weekday" :min="0" :max="7"
      /></el-form-item>
      <el-input
        v-model="rule.community.Once"
        placeholder="可选单次日期 YYYY-MM-DD，优先于周期"
      />
    </template>
  </details>
</template>
