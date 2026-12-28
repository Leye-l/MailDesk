<script setup>
import { ChevronLeft, ChevronRight } from '@lucide/vue'
defineProps({ state: Object, loading: Boolean })
const emit = defineEmits(['load'])
</script>
<template>
  <footer class="pager" v-if="state.total">
    <span>共 {{ state.total.toLocaleString('zh-CN') }} 条</span>
    <template v-if="state.total > 10">
      <button
        class="ico"
        :disabled="loading || state.page === 1"
        aria-label="上一页"
        @click="emit('load', state.page - 1)"
      >
        <ChevronLeft />
      </button>
      <span>{{ state.page }} / {{ Math.ceil(state.total / 10) }}</span>
      <button
        class="ico"
        :disabled="loading || state.page * 10 >= state.total"
        aria-label="下一页"
        @click="emit('load', state.page + 1)"
      >
        <ChevronRight />
      </button>
    </template>
  </footer>
</template>
