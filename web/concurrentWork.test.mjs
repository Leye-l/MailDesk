import test from 'node:test'
import assert from 'node:assert/strict'
import { concurrentMap } from './concurrentWork.js'
import { readFileSync } from 'node:fs'

const defer = () => {
  let resolve, reject
  const promise = new Promise((yes, no) => {
    resolve = yes
    reject = no
  })
  return { promise, resolve, reject }
}
const tick = () => new Promise((resolve) => setTimeout(resolve, 0))

test('bounded independent work overlaps four, replenishes immediately and retains input order', async () => {
  const gates = Array.from({ length: 10 }, defer),
    started = []
  let active = 0,
    peak = 0
  const result = concurrentMap(gates, async (gate, index) => {
    started.push(index)
    active++
    peak = Math.max(peak, active)
    await gate.promise
    active--
    return index * 2
  })
  assert.deepEqual(started, [0, 1, 2, 3])
  gates[2].resolve()
  await tick()
  assert.deepEqual(started, [0, 1, 2, 3, 4])
  for (const gate of gates) gate.resolve()
  assert.deepEqual(
    await result,
    Array.from({ length: 10 }, (_, i) => i * 2),
  )
  assert.equal(peak, 4)
  assert.equal(active, 0)
})

test('first error stops dispatch and drains other in-flight work before rejecting', async () => {
  const gates = Array.from({ length: 10 }, defer),
    started = []
  let ended = false
  const task = concurrentMap(gates, async (gate, index) => {
    started.push(index)
    await gate.promise
    return index
  }).then(
    () => assert.fail('must reject'),
    (e) => {
      assert.equal(e.message, 'synthetic')
      ended = true
    },
  )
  gates[1].reject(Error('synthetic'))
  await tick()
  assert.equal(ended, false)
  assert.deepEqual(started, [0, 1, 2, 3])
  gates[0].resolve()
  gates[2].resolve()
  gates[3].reject(Error('second'))
  await task
  assert.equal(ended, true)
  assert.equal(started.length, 4)
})

test('abort and an explicit stop prevent further dispatch, without replay or detached work', async () => {
  for (const abort of [true, false]) {
    const controller = new AbortController(),
      gates = Array.from({ length: 8 }, defer)
    let stop = false,
      calls = 0
    const task = concurrentMap(
      gates,
      async (gate) => {
        calls++
        await gate.promise
      },
      { signal: controller.signal, shouldStop: () => stop },
    )
    if (abort) controller.abort()
    else stop = true
    for (const gate of gates) gate.resolve()
    if (abort) await assert.rejects(task, { name: 'AbortError' })
    else await task
    assert.equal(calls, 4)
  }
})

test('a throwing stop callback also drains all in-flight work', async () => {
  const gates = Array.from({ length: 10 }, defer)
  let calls = 0,
    broken = false,
    ended = false
  const task = concurrentMap(
    gates,
    async (gate) => {
      calls++
      await gate.promise
    },
    {
      shouldStop: () => {
        if (broken) throw Error('hook')
        return false
      },
    },
  ).catch((e) => {
    assert.equal(e.message, 'hook')
    ended = true
  })
  broken = true
  gates[1].resolve()
  await tick()
  assert.equal(ended, false)
  assert.equal(calls, 4)
  for (const gate of gates) gate.resolve()
  await task
  assert.equal(ended, true)
})

test('empty inputs and concurrency validation do not perform I/O', async () => {
  assert.deepEqual(await concurrentMap([], () => assert.fail()), [])
  for (const limit of [0, 9, NaN, 1.5, '4'])
    await assert.rejects(
      concurrentMap([1], () => assert.fail(), { limit }),
      /并发数/,
    )
})

test('task resource pages, audience seed pages, template import/delete/export use bounded work', () => {
  const tasks = readFileSync(new URL('./Tasks.vue', import.meta.url), 'utf8')
  const templates = readFileSync(new URL('./Templates.vue', import.meta.url), 'utf8')
  assert.match(tasks, /concurrentMap\(\s*pages,/)
  assert.match(tasks, /concurrentMap\(\s*seedPages,/)
  for (const point of [
    'concurrentMap(rows,',
    'concurrentMap(importRows.value,',
    'concurrentMap(pages,',
    'concurrentMap(items,',
  ])
    assert.ok(templates.replaceAll(/\s+/g, '').includes(point.replaceAll(/\s+/g, '')), point)
  assert.ok(templates.includes('SaveKey: row.key'))
  assert.ok(templates.includes('shouldStop: () => destroyed || paused'))
})
