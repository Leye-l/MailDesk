import test from 'node:test'
import assert from 'node:assert/strict'
import { createRequestGate } from './requestGate.js'

test('only the newest list or detail request may publish a result', () => {
  const gate = createRequestGate()
  const first = gate.start()
  assert.equal(gate.isCurrent(first), true)
  const second = gate.start()
  assert.equal(first.signal.aborted, true)
  assert.equal(gate.isCurrent(first), false)
  assert.equal(gate.isCurrent(second), true)
})

test('closing a detail invalidates both late successes and non-abort errors', async () => {
  const gate = createRequestGate()
  const request = gate.start()
  let published = null
  const success = Promise.resolve({ email: 'previous@example.org' }).then((result) => {
    if (gate.isCurrent(request)) published = result
  })
  const failure = Promise.reject(Error('previous request failed')).catch((error) => {
    if (gate.isCurrent(request)) published = error.message
  })
  gate.cancel()
  await Promise.all([success, failure])
  assert.equal(request.signal.aborted, true)
  assert.equal(gate.isCurrent(request), false)
  assert.equal(published, null)
  gate.cancel()
})

test('list search cancellation does not invalidate the independent detail request', () => {
  const list = createRequestGate()
  const details = createRequestGate()
  const search = list.start()
  const history = details.start()
  list.cancel()
  assert.equal(list.isCurrent(search), false)
  assert.equal(details.isCurrent(history), true)
  const nextSearch = list.start()
  assert.equal(list.isCurrent(nextSearch), true)
  assert.equal(details.isCurrent(history), true)
})
