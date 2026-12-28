<script setup>
import { ref } from 'vue'
import { ExternalLink } from '@lucide/vue'
import { api, desk, notify, updateRegistration } from './api'
const emit = defineEmits(['saved'])
const value = ref(desk.client),
  busy = ref(false),
  problem = ref('')
const known = ['common', 'consumers', 'organizations']
const type = ref(known.includes(desk.tenant) ? desk.tenant : 'single')
const directory = ref(type.value === 'single' ? desk.tenant : '')
async function save() {
  if (busy.value) return
  busy.value = true
  try {
    if (value.value && type.value === 'single' && !directory.value.trim())
      throw Error('请填写该组织的目录（租户）ID')
    const saved = await api('config', {
      Text: value.value.trim(),
      Tenant: type.value === 'single' ? directory.value.trim() : type.value,
    })
    updateRegistration(saved)
    if (!saved.client) {
      type.value = 'common'
      directory.value = ''
    }
    problem.value = ''
    notify(desk.client ? '应用 ID 已保存' : '已清除本机应用 ID')
    emit('saved')
  } catch (e) {
    problem.value = e.message
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <form class="config-id" @submit.prevent="save">
    <label>
      应用程序（客户端）ID
      <input
        autocomplete="off"
        v-model.trim="value"
        placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
        :disabled="busy"
        maxlength="36"
        autocapitalize="off"
        spellcheck="false"
      />
    </label>
    <label>
      应用支持的帐户类型
      <select v-model="type" :disabled="busy">
        <option value="common">个人和多组织帐户（通用）</option>
        <option value="consumers">仅个人 Microsoft 帐户</option>
        <option value="organizations">仅多组织工作或学校帐户</option>
        <option value="single">仅一个组织（单租户）</option>
      </select>
    </label>
    <label v-if="type === 'single'">
      目录（租户）ID
      <input
        autocomplete="off"
        v-model.trim="directory"
        placeholder="组织的目录 ID（UUID）"
        :disabled="busy"
        maxlength="36"
        autocapitalize="off"
        spellcheck="false"
      />
    </label>
    <p v-if="problem" role="alert" class="error">{{ problem }}</p>
    <div class="between">
      <a target="_blank" rel="noopener noreferrer" href="https://entra.microsoft.com/">
        打开 Microsoft Entra
        <ExternalLink />
      </a>
      <button class="btn primary" type="submit" :disabled="busy || (!value && !desk.client)">保存设置</button>
    </div>
    <details :open="!desk.client">
      <summary>如何配置微软登录？</summary>
      <ol>
        <li>
          在 Microsoft Entra 注册应用。上方帐户类型要与注册时一致；个人邮箱请选择支持个人 Microsoft
          帐户的类型。
        </li>
        <li>
          在「身份验证」下选择「移动和桌面应用程序」，添加重定向 URI
          <code>http://localhost</code>
          。
        </li>
        <li>
          添加 Microsoft Graph 的
          <code>Mail.Send</code>
          委托权限。复制应用程序 ID 到上方，勿填写密码或密钥。
        </li>
      </ol>
    </details>
  </form>
</template>
