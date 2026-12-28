// SelectMenu owns presentation and keyboard navigation only. Values keep their
// original string/number type and are never inferred from visible labels.
export function selectOptions(options) {
  if (!Array.isArray(options)) return []
  const seen = new Set()
  return options.flatMap((option) => {
    if (!option || !['string', 'number'].includes(typeof option.value)) return []
    if (typeof option.value === 'number' && !Number.isFinite(option.value)) return []
    const key = typeof option.value + ':' + String(option.value)
    if (seen.has(key)) return []
    seen.add(key)
    return [
      {
        value: option.value,
        label: typeof option.label === 'string' ? option.label : String(option.value),
        description: typeof option.description === 'string' ? option.description : '',
        meta:
          typeof option.meta === 'string' || (typeof option.meta === 'number' && Number.isFinite(option.meta))
            ? String(option.meta)
            : '',
        searchText: typeof option.searchText === 'string' ? option.searchText : '',
        disabled: option.disabled === true,
      },
    ]
  })
}

export function filterSelectOptions(options, query) {
  const words = String(query || '')
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
  if (!words.length) return options
  return options.filter((option) => {
    const text = [option.label, option.description, option.meta, option.searchText, String(option.value)]
      .join(' ')
      .toLowerCase()
    return words.every((word) => text.includes(word))
  })
}

export function initialSelectIndex(options, value) {
  const selected = options.findIndex((option) => !option.disabled && Object.is(option.value, value))
  return selected >= 0 ? selected : options.findIndex((option) => !option.disabled)
}

export function moveSelectIndex(options, current, action) {
  if (!options.length) return -1
  if (action === 'first') return options.findIndex((option) => !option.disabled)
  if (action === 'last') {
    for (let index = options.length - 1; index >= 0; index--) if (!options[index].disabled) return index
    return -1
  }
  const direction = action === 'previous' ? -1 : 1
  let index = current >= 0 && current < options.length ? current : direction > 0 ? -1 : 0
  for (let tries = 0; tries < options.length; tries++) {
    index = (index + direction + options.length) % options.length
    if (!options[index].disabled) return index
  }
  return -1
}

// rect and viewport use layout-viewport coordinates; visualViewport supplies
// offsets when a mobile keyboard or browser zoom changes the visible bounds.
export function selectMenuPlacement(rect, viewport, wide = false, naturalHeight = 360) {
  const margin = 12,
    gap = 6
  const viewLeft = Number(viewport.left) || 0,
    viewTop = Number(viewport.top) || 0
  const viewWidth = Math.max(0, Number(viewport.width) || 0),
    viewHeight = Math.max(0, Number(viewport.height) || 0)
  const roomWidth = Math.max(0, viewWidth - margin * 2)
  const width = Math.min(
    roomWidth,
    420,
    Math.max(Math.min(rect.width, roomWidth), wide ? Math.min(420, roomWidth) : Math.min(220, roomWidth)),
  )
  const below = Math.max(0, viewTop + viewHeight - margin - rect.bottom - gap)
  const above = Math.max(0, rect.top - gap - viewTop - margin)
  const idealHeight = Math.min(360, Math.max(0, naturalHeight), Math.max(0, viewHeight - margin * 2))
  const side = below >= idealHeight || below >= above ? 'below' : 'above'
  const maxHeight = Math.min(360, side === 'below' ? below : above)
  const height = Math.min(idealHeight, maxHeight)
  const left = Math.max(viewLeft + margin, Math.min(rect.left, viewLeft + viewWidth - margin - width))
  const rawTop = side === 'below' ? rect.bottom + gap : rect.top - gap - height
  const top = Math.max(viewTop + margin, Math.min(rawTop, viewTop + viewHeight - margin - height))
  return { left, top, width, maxHeight, side }
}
