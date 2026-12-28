<script setup>
import { onMounted, onBeforeUnmount, ref, useId, nextTick } from 'vue'
import { X, ArrowLeft } from '@lucide/vue'
const props = defineProps({
  title: String,
  wide: Boolean,
  locked: Boolean,
  drawer: Boolean,
  back: Boolean,
  instant: Boolean,
})
const emit = defineEmits(['close', 'back'])
const node = ref(),
  body = ref(),
  moreBelow = ref(false),
  id = useId()
let oldFocus,
  tapped = false,
  resizeObserver,
  contentObserver,
  frame
function measure() {
  cancelAnimationFrame(frame)
  frame = requestAnimationFrame(() => {
    const target = body.value
    moreBelow.value = !!target && target.scrollHeight - target.clientHeight - target.scrollTop > 8
  })
}
function close() {
  if (!props.locked) emit('close')
}
onMounted(async () => {
  oldFocus = document.activeElement
  node.value.showModal()
  await nextTick()
  if (!node.value?.isConnected || !body.value) return
  const target = node.value?.querySelector('[autofocus], [data-focus]')
  if (target) target.focus({ preventScroll: true })
  resizeObserver = new ResizeObserver(measure)
  resizeObserver.observe(body.value)
  contentObserver = new MutationObserver(measure)
  contentObserver.observe(body.value, { childList: true, subtree: true, characterData: true })
  measure()
})
onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  contentObserver?.disconnect()
  cancelAnimationFrame(frame)
  node.value?.close()
  if (oldFocus?.isConnected) oldFocus.focus({ preventScroll: true })
})
function outside(e) {
  const b = node.value.getBoundingClientRect()
  return (
    e.target === node.value &&
    (e.clientX < b.left || e.clientX > b.right || e.clientY < b.top || e.clientY > b.bottom)
  )
}
</script>
<template>
  <dialog
    ref="node"
    :aria-labelledby="id"
    :class="{ wide, drawer, instant }"
    @cancel.prevent="close"
    @pointerdown="tapped = outside($event)"
    @click="tapped && outside($event) && close()"
  >
    <div class="modal-head">
      <button class="ico" v-if="back" @click="emit('back')" aria-label="返回上一步"><ArrowLeft /></button>
      <h2 :id="id">{{ title }}</h2>
      <button class="ico" :disabled="locked" aria-label="关闭" @click="close"><X /></button>
    </div>
    <div ref="body" class="modal-body" :class="{ 'more-below': moreBelow }" @scroll.passive="measure">
      <slot />
    </div>
    <div class="modal-foot" v-if="$slots.foot"><slot name="foot" /></div>
  </dialog>
</template>
