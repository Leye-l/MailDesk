<script setup>
import { computed, ref } from 'vue'
import { FileText, ChevronRight, Search } from '@lucide/vue'
import { desk, templates, useList } from './api'
import Modal from './Modal.vue'
import Pager from './Pager.vue'
import EmailTemplateFields from './EmailTemplateFields.vue'
import { applyDefaultTemplateLink, emailAutomaticTemplateState } from './emailTemplate'
const emit = defineEmits(['close', 'use'])
const { state, query, loading, issue, load, search } = useList('template')
const chosen = ref(null),
  values = ref({})
const parameterState = computed(() =>
  chosen.value ? emailAutomaticTemplateState(chosen.value, values.value) : null,
)
function choose(item) {
  if (item.Format !== 'EmailHTML') return emit('use', item)
  chosen.value = item
  values.value = applyDefaultTemplateLink(item, {}, desk.prefs.DefaultLink)
}
</script>
<template>
  <Modal title="插入模板" @close="emit('close')">
    <p>普通模板追加到末尾；完整HTML邮件需替换正文，已有内容会再次确认。</p>
    <template v-if="chosen">
      <h3>{{ chosen.Label }}</h3>
      <EmailTemplateFields :item="chosen" v-model="values" context="message" />
      <div class="row" style="margin-top: 16px; flex-wrap: wrap">
        <button class="btn" @click="chosen = null">返回模板列表</button>
        <button
          class="btn primary"
          :disabled="!parameterState?.rendered"
          @click="emit('use', parameterState.staticRendered)"
        >
          使用参数模板
        </button>
      </div>
    </template>
    <template v-else>
      <div class="find">
        <Search />
        <input
          placeholder="搜索自定义模板"
          aria-label="搜索自定义模板"
          autofocus
          v-model="query"
          @input="search"
        />
      </div>
      <p v-if="issue" class="error" role="alert">{{ issue }}</p>
      <div class="menu-list">
        <button v-for="t in state.items" :key="t.ID" @click="choose(t)">
          <FileText />
          <span class="template-picker-name">
            <strong>{{ t.Label }}</strong>
            <small>{{ t.Subject || '（未设置主题）' }}</small>
          </span>
          <ChevronRight />
        </button>
      </div>
      <Pager :state="state" :loading="loading" @load="load" />
      <p v-if="!loading && !state.items.length && !issue" class="notice">
        {{
          query
            ? '没有匹配的自定义模板，试试其他名称。'
            : '还没有自定义模板。可在「邮件模板」页创建、导入和管理。'
        }}
      </p>
      <h3>常用模板</h3>
      <div class="menu-list">
        <button v-for="t in templates" :key="t.Label" @click="choose(t)">
          <FileText />
          {{ t.Label }}
          <ChevronRight />
        </button>
      </div>
    </template>
  </Modal>
</template>
<style scoped>
.template-picker-name {
  min-width: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  text-align: left;
}
.template-picker-name strong {
  font-size: 14px;
}
.template-picker-name small {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--muted);
  font-size: 12px;
  font-weight: 400;
}
</style>
