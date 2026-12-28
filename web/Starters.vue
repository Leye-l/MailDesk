<script setup>
import {
  ArrowUpRight,
  CalendarDays,
  ChartNoAxesCombined,
  HeartHandshake,
  ChevronRight,
  Sparkles,
  ShieldCheck,
  Gift,
  Rocket,
  Newspaper,
  KeyRound,
  MailCheck,
} from '@lucide/vue'
import { templates } from './api'
import { emailTemplateEntry } from './emailTemplate'
defineProps({ more: Boolean })
const emit = defineEmits(['go'])
const icons = [
  KeyRound,
  MailCheck,
  Sparkles,
  ShieldCheck,
  HeartHandshake,
  Gift,
  Rocket,
  ShieldCheck,
  HeartHandshake,
  Newspaper,
  CalendarDays,
  ChartNoAxesCombined,
  HeartHandshake,
]
</script>
<template>
  <div class="subheading">
    <h2>常用模板</h2>
    <button class="link" v-if="more" @click="emit('go', 'template')">
      全部模板
      <ChevronRight />
    </button>
  </div>
  <div class="starters">
    <button
      v-for="(t, index) in templates"
      :key="t.Label"
      class="launch-tile"
      @click="emit('go', 'write', emailTemplateEntry(t, { builtin: true }))"
    >
      <span class="stamp"><component :is="icons[index % icons.length]" /></span>
      <span>
        <strong>{{ t.Label }}</strong>
        <small>{{ t.desc }}</small>
      </span>
      <ArrowUpRight class="launch-arrow" />
    </button>
  </div>
</template>
