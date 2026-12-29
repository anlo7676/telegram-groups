<script setup lang="ts">
import { reactive } from "vue";
const login = reactive({ user: "", pass: "", code: "" });
defineProps<{ busy: boolean }>();
const emit = defineEmits<{ submit: [data: typeof login] }>();
function signIn() {
  emit("submit", { ...login });
  login.pass = "";
  login.code = "";
}
</script>
<template>
  <div class="signin">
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
</template>
