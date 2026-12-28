import test from 'node:test'
import assert from 'node:assert/strict'
import {
  customerListScope,
  pageSelection,
  retainVisibleSelection,
  taskStatusFilters,
} from './listWorkspace.js'

test('selection describes only the visible page and exposes mixed state', () => {
  const rows = [{ id: 1 }, { id: 2 }, { id: 3 }]
  assert.deepEqual(pageSelection([], rows), { count: 0, all: false, partial: false })
  assert.deepEqual(pageSelection([2, 99], rows), { count: 1, all: false, partial: true })
  assert.deepEqual(pageSelection([3, 1, 2, 2], rows), { count: 3, all: true, partial: false })
  assert.deepEqual(pageSelection([], []), { count: 0, all: false, partial: false })
})

test('same-page refresh retains only surviving IDs without duplicates', () => {
  assert.deepEqual(retainVisibleSelection([3, 1, 3, 2], [{ id: 1 }, { id: 3 }, { id: 4 }]), [3, 1])
  assert.deepEqual(retainVisibleSelection([2], []), [])
  assert.deepEqual(retainVisibleSelection([3, 2], [{ ID: 2 }], 'ID'), [2])
})

test('filter and page identity differ; harmless outer query spaces do not', () => {
  const scope = customerListScope({ query: ' client ', provider: 'gmail', page: 2 })
  assert.equal(scope, customerListScope({ query: 'client', provider: 'gmail', page: 2 }))
  for (const patch of [
    { page: 1 },
    { provider: 'qq' },
    { group: 'follow-up' },
    { deliveryStatus: 'unknown' },
  ]) {
    assert.notEqual(scope, customerListScope({ query: 'client', provider: 'gmail', page: 2, ...patch }))
  }
})

test('task filters use exact existing backend states, not invented aggregate states', () => {
  assert.deepEqual(
    taskStatusFilters.map((item) => item.value),
    ['', 'draft', 'running', 'pausing', 'paused', 'interrupted', 'cancelling', 'cancelled', 'completed'],
  )
  assert.equal(new Set(taskStatusFilters.map((item) => item.value)).size, taskStatusFilters.length)
  assert.ok(taskStatusFilters.every((item) => item.label))
})
