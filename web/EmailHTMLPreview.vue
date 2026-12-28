<script setup>
import { computed } from 'vue'
import { emailPreviewCSP } from './emailTemplate'
const props = defineProps({
  body: { type: String, default: '' },
  scale: { type: Number, default: 1 },
})
const safeScale = computed(() => {
  const n = Number(props.scale)
  if (!Number.isFinite(n)) return 1
  return Math.min(1.25, Math.max(0.5, n))
})
const documentHTML = computed(() => {
  // A template is inert: no resources are fetched while preparing this preview.
  // Temporary wrappers retain document-level head/body styles without mounting
  // raw email nodes in the application, or rewriting the stored original HTML.
  const holder = document.createElement('template')
  holder.innerHTML = props.body.replace(
    /<(\/?)(html|head|body)(?=[\s>])/gi,
    (_, close, tag) => `<${close}div${close ? '' : ` data-email-section="${tag.toLowerCase()}"`}`,
  )
  for (const node of holder.content.querySelectorAll(
    'script,noscript,template,iframe,frame,frameset,object,embed,link,meta,base,form,input,button,textarea,select,option,svg,math,audio,video,source,track',
  ))
    node.remove()
  for (const node of holder.content.querySelectorAll('*')) {
    for (const attr of [...node.attributes]) {
      const name = attr.name.toLowerCase()
      if (
        name.startsWith('on') ||
        [
          'href',
          'xlink:href',
          'srcset',
          'action',
          'formaction',
          'target',
          'download',
          'ping',
          'contenteditable',
          'autofocus',
          'background',
        ].includes(name) ||
        (name === 'src' &&
          !(node.tagName === 'IMG' && /^data:image\/(png|gif|jpeg|webp);base64,/i.test(attr.value)))
      )
        node.removeAttribute(attr.name)
    }
    if (node.tagName === 'A') node.setAttribute('tabindex', '-1')
  }
  const root = holder.content.querySelector('[data-email-section="html"]') || holder.content
  const head = root.querySelector('[data-email-section="head"]')
  const body = root.querySelector('[data-email-section="body"]')
  const style = body?.getAttribute('style') || ''
  const esc = (value) => value.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;')
  const zoomRule = safeScale.value === 1 ? '' : `zoom:${safeScale.value};`
  return `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="${emailPreviewCSP}"><meta name="referrer" content="no-referrer"><meta name="viewport" content="width=device-width,initial-scale=1">${head?.innerHTML || ''}<style>html{overflow-wrap:anywhere}a{pointer-events:none!important}body{max-width:100%;${zoomRule}}img{max-width:100%;height:auto}</style></head><body style="${esc(style)}">${body ? body.innerHTML : holder.innerHTML}</body></html>`
})
</script>
<template>
  <iframe
    class="email-html-preview"
    title="HTML邮件隔离预览"
    sandbox=""
    referrerpolicy="no-referrer"
    :srcdoc="documentHTML"
  ></iframe>
</template>
<style scoped>
.email-html-preview {
  display: block;
  width: 100%;
  min-height: 480px;
  height: 560px;
  max-height: 70vh;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: #fff;
}
</style>
