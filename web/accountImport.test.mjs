import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  inspectCredentialText,
  planCredentialImport,
  createCredentialImportProgress,
  mergeCredentialBatchReport,
  processCredentialBatches,
  credentialImportLimits,
} from './accountImport.js'

const client = '11111111-1111-4111-8111-111111111111'
const secret = 'synthetic-only-refresh-secret'
const password = 'password-placeholder-never-send'
const row = (n) => `user${n}@example.org|${password}|${secret}-${n}|${client}`
const text = (n) => Array.from({ length: n }, (_, i) => row(i + 1)).join('\n')
const reply = (payload) => ({ imported: payload.split('\n').length, updated: 0, duplicates: 0, failed: [] })
const make = (n) => {
  const plan = planCredentialImport(text(n))
  return { plan, progress: createCredentialImportProgress(plan.inspection, plan.batches.length) }
}

test('inspection above100 preserves whole-file counts and never exposes password/token', () => {
  const checked = inspectCredentialText(text(1001))
  assert.equal(checked.valid, 1001)
  assert.equal(checked.total, 1001)
  assert.equal(checked.accounts.length, 1001)
  assert.ok(!JSON.stringify(checked).includes(secret) && !JSON.stringify(checked).includes(password))
})

test('batch planning accepts1001 rows, globally deduplicates and maps physical source lines', () => {
  const input =
    '\ufeff\r\n' +
    text(1001).replaceAll('\n', '\r\n') +
    '\r\nUSER1@example.org|ignored|' +
    secret +
    '-1|' +
    client +
    '\r\nwrong|row\r\n'
  const plan = planCredentialImport(input)
  assert.equal(plan.inspection.valid, 1001)
  assert.equal(plan.inspection.duplicates, 1)
  assert.equal(plan.inspection.invalid.length, 1)
  assert.equal(plan.inspection.total, 1003)
  assert.deepEqual(
    plan.inspection.invalid.map((r) => r.line),
    [1004],
  )
  assert.equal(plan.batches.length, 51)
  assert.equal(plan.batches[0].lines[0], 2)
  assert.equal(plan.batches.at(-1).lines.at(-1), 1002)
  assert.ok(
    plan.batches.every(
      (b) =>
        b.lines.length <= 20 && new TextEncoder().encode(b.text).length <= credentialImportLimits.fileBytes,
    ),
  )
  assert.ok(!JSON.stringify(plan.batches).includes(password))
  assert.ok(plan.batches[0].text.includes('|***|'))
})

test('file-byte bound remains explicit while batch size is not a total-row cap', () => {
  assert.throws(() => planCredentialImport('x'.repeat(credentialImportLimits.fileBytes + 1)), /2 MiB/)
  assert.throws(() => planCredentialImport(''), /请粘贴/)
  const { plan } = make(257)
  assert.equal(plan.batches.length, 13)
  assert.equal(plan.batches.at(-1).lines.length, 17)
})

test('batch receipt merges exact counts and original line numbers, redacting echoed token', () => {
  const plan = planCredentialImport('\n' + row(1) + '\nwrong\n' + row(2))
  const progress = createCredentialImportProgress(plan.inspection, plan.batches.length)
  const merged = mergeCredentialBatchReport(progress.report, plan.batches[0], {
    imported: 1,
    updated: 0,
    duplicates: 0,
    failed: [{ line: 2, reason: 'failed ' + secret + '-2', extra: 'ignored' }],
  })
  assert.equal(merged.imported, 1)
  assert.deepEqual(
    merged.failed.map((r) => r.line),
    [3, 4],
  )
  assert.ok(!JSON.stringify(merged).includes(secret))
  assert.equal(merged.failed[1].reason, 'failed [已隐藏]')
  for (const bad of [
    null,
    {},
    { imported: 1, duplicates: 0, failed: [] },
    { imported: -1, duplicates: 0, failed: [] },
    { imported: 0, duplicates: 0, failed: [{ line: 9, reason: 'x' }] },
    {
      imported: 0,
      duplicates: 0,
      failed: [
        { line: 1, reason: 'x' },
        { line: 1, reason: 'y' },
      ],
    },
  ]) {
    assert.throws(
      () => mergeCredentialBatchReport(progress.report, plan.batches[0], bad),
      (e) => e.uncertain === true,
    )
  }
})

test('bounded concurrent processing submits all257 without row truncation and four overlapping requests', async () => {
  const { plan, progress } = make(257)
  let inFlight = 0,
    peak = 0,
    calls = 0,
    yields = 0
  await processCredentialBatches(
    plan,
    progress,
    async (payload) => {
      calls++
      inFlight++
      peak = Math.max(peak, inFlight)
      await new Promise((resolve) => setTimeout(resolve, 0))
      inFlight--
      return reply(payload)
    },
    {
      yieldControl: async () => {
        yields++
      },
    },
  )
  assert.equal(calls, 13)
  assert.equal(peak, 4)
  assert.equal(yields, 13)
  assert.equal(progress.report.imported, 257)
  assert.equal(progress.confirmed, 257)
  assert.equal(progress.status, 'completed')
  assert.ok(plan.batches.every((batch) => batch.text === ''))
  assert.ok(!JSON.stringify(progress).includes(secret) && !JSON.stringify(progress).includes(password))
})

test('pause waits for current receipt and resume submits only unstarted batches', async () => {
  const { plan, progress } = make(41)
  let pause = false,
    release,
    calls = 0
  const first = processCredentialBatches(
    plan,
    progress,
    async (payload) => {
      calls++
      await new Promise((resolve) => {
        release = resolve
      })
      return reply(payload)
    },
    { concurrency: 1, shouldPause: () => pause },
  )
  assert.equal(calls, 1)
  pause = true
  assert.equal(progress.confirmed, 0)
  release()
  await first
  assert.equal(progress.status, 'paused')
  assert.equal(progress.confirmed, 20)
  assert.equal(progress.nextBatch, 1)
  assert.equal(plan.batches[0].text, '')
  pause = false
  await processCredentialBatches(
    plan,
    progress,
    async (payload) => {
      calls++
      return reply(payload)
    },
    { concurrency: 1, shouldPause: () => pause },
  )
  assert.equal(calls, 3)
  assert.equal(progress.report.imported, 41)
  assert.equal(progress.status, 'completed')
})

test('lost or malformed receipt stops, tracks uncertainty separately and never retries started rows', async () => {
  for (const lost of ['network', 'malformed']) {
    const { plan, progress } = make(41)
    const submitted = []
    await processCredentialBatches(
      plan,
      progress,
      async (payload) => {
        submitted.push(payload)
        if (lost === 'network') throw Object.assign(Error('lost secret-not-rendered'), { uncertain: true })
        return { imported: 1, updated: 0, duplicates: 0, failed: [] }
      },
      { concurrency: 1 },
    )
    assert.equal(progress.status, 'paused')
    assert.equal(progress.stopReason, 'uncertain')
    assert.equal(progress.nextBatch, 1)
    assert.equal(progress.confirmed, 0)
    assert.equal(progress.report.imported, 0)
    assert.equal(progress.report.failed.length, 0)
    assert.deepEqual(
      progress.unconfirmed.map((row) => row.line),
      Array.from({ length: 20 }, (_, i) => i + 1),
    )
    assert.equal(plan.batches[0].text, '')
    await processCredentialBatches(plan, progress, async (payload) => {
      submitted.push(payload)
      return reply(payload)
    })
    assert.equal(submitted.length, 3)
    assert.equal(progress.report.imported, 21)
    assert.equal(progress.confirmed, 21)
    assert.equal(progress.unconfirmed.length, 20)
    assert.equal(progress.status, 'review')
    assert.ok(!submitted.slice(1).join('\n').includes('user1@example.org|'))
    assert.ok(!JSON.stringify(progress).includes('secret-not-rendered'))
  }
})

test('definite rejection pauses with mapped failures and preserves later payloads', async () => {
  const { plan, progress } = make(41)
  await processCredentialBatches(
    plan,
    progress,
    async () => {
      throw Object.assign(Error('bad request'), { uncertain: false })
    },
    { concurrency: 1 },
  )
  assert.equal(progress.status, 'paused')
  assert.equal(progress.stopReason, 'rejected')
  assert.equal(progress.report.failed.length, 20)
  assert.equal(progress.unconfirmed.length, 0)
  assert.equal(progress.confirmed, 20)
  assert.ok(plan.batches[1].text)
  await processCredentialBatches(plan, progress, async (payload) => reply(payload))
  assert.equal(progress.report.imported, 21)
  assert.equal(progress.report.failed.length, 20)
  assert.equal(progress.status, 'completed')
})

test('import UI has no100-total guard, bounds rendered details, protects input and freezes options', () => {
  const source = readFileSync(new URL('./MailboxDialog.vue', import.meta.url), 'utf8')
  assert.ok(!source.includes('一次最多导入 100 条凭据') && !source.includes('2 MiB · 100 条'))
  assert.ok(source.includes('不限总条数，自动并发处理'))
  assert.ok(source.includes('credentialPreview.accounts.slice(0, credentialImportLimits.displayRows)'))
  assert.ok(source.includes('credentialPreview.invalid.slice(0, credentialImportLimits.displayRows)'))
  assert.ok(source.includes('credentialReport.failed.slice(0, credentialImportLimits.displayRows)'))
  assert.ok(source.includes('Object.freeze({') && source.includes('Tenant: options.Tenant'))
  assert.ok(source.includes('RunID: crypto.randomUUID()') && source.includes('RunID: options.RunID'))
  assert.ok(
    source.includes('credentialProgress.inFlight') && source.includes('credentialProgress.activeRows'),
  )
  assert.ok(
    source.includes('credentialProgress.completedBatches') &&
      !source.includes('credentialProgress.activeBatch ||'),
  )
  assert.ok(source.includes('最多 4 批并发，每批 20 个账号，最多同时验证 16 个账号'))
  assert.ok(source.includes('要结束本次导入吗？') && source.includes('结束并清除输入'))
  assert.ok(source.includes('role="status" aria-label="凭据导入进度"'))
  assert.ok(source.includes('unsavedCredentials()') && source.includes('beforeunload'))
})

const tick = () => new Promise((resolve) => setImmediate(resolve))
function heldSender() {
  const calls = []
  const send = (payload) =>
    new Promise((resolve, reject) => {
      calls.push({ payload, resolve: (value = reply(payload)) => resolve(value), reject })
    })
  return { calls, send }
}

test('out-of-order completion frees only its own slot and immediately replenishes to four', async () => {
  const { plan, progress } = make(181)
  const { calls, send } = heldSender()
  let maximum = 0
  const operation = processCredentialBatches(plan, progress, send, {
    onChange: () => {
      maximum = Math.max(maximum, progress.inFlight)
      assert.equal(progress.inFlight, progress.activeBatches.length)
      assert.ok(progress.inFlight <= 4 && progress.inFlight >= 0)
      assert.ok(progress.activeRows >= 0)
    },
  })
  assert.equal(calls.length, 4)
  assert.equal(progress.nextBatch, 4)
  assert.equal(progress.inFlight, 4)
  assert.equal(progress.activeRows, 80)
  assert.deepEqual(progress.activeBatches, [1, 2, 3, 4])
  calls[2].resolve()
  await tick()
  assert.equal(calls.length, 5)
  assert.equal(progress.nextBatch, 5)
  assert.deepEqual(progress.activeBatches, [1, 2, 4, 5])
  assert.equal(progress.completedBatches, 1)
  assert.equal(progress.confirmed, 20)
  assert.equal(progress.inFlight, 4)
  const settled = new Set([2])
  while (progress.status === 'running') {
    for (let i = calls.length - 1; i >= 0; i--)
      if (!settled.has(i)) {
        settled.add(i)
        calls[i].resolve()
        break
      }
    await tick()
  }
  await operation
  assert.equal(maximum, 4)
  assert.equal(calls.length, 10)
  assert.equal(progress.report.imported, 181)
  assert.equal(progress.completedBatches, 10)
  assert.equal(progress.inFlight, 0)
  assert.equal(progress.activeRows, 0)
  assert.deepEqual(progress.activeBatches, [])
  const sent = calls.flatMap((c) => c.payload.split('\n').map((line) => line.split('|')[0]))
  assert.equal(new Set(sent).size, 181)
})

test('pause drains every in-flight request, with no new dispatch, then resumes only unstarted rows', async () => {
  const { plan, progress } = make(181)
  const { calls, send } = heldSender()
  let pause = false
  const operation = processCredentialBatches(plan, progress, send, { shouldPause: () => pause })
  assert.equal(calls.length, 4)
  pause = true
  calls[3].resolve()
  await tick()
  assert.equal(progress.status, 'running')
  assert.equal(progress.inFlight, 3)
  assert.equal(calls.length, 4)
  calls[1].resolve()
  calls[0].resolve()
  await tick()
  assert.equal(progress.inFlight, 1)
  assert.equal(progress.status, 'running')
  calls[2].resolve()
  await operation
  assert.equal(progress.status, 'paused')
  assert.equal(progress.confirmed, 80)
  assert.equal(progress.nextBatch, 4)
  assert.equal(progress.completedBatches, 4)
  assert.equal(progress.inFlight, 0)
  assert.ok(plan.batches.slice(0, 4).every((b) => b.text === ''))
  assert.ok(plan.batches.slice(4).every((b) => b.text))
  pause = false
  const rest = []
  await processCredentialBatches(plan, progress, async (payload) => {
    rest.push(payload)
    return reply(payload)
  })
  assert.equal(rest.length, 6)
  assert.ok(!rest.join('\n').includes('user1@example.org|'))
  assert.equal(progress.report.imported, 181)
  assert.equal(progress.completedBatches, 10)
  assert.equal(progress.status, 'completed')
})

test('uncertain, rejected and successful overlapping receipts all drain exactly without replay or lost totals', async () => {
  for (const uncertain of ['network', 'malformed']) {
    const { plan, progress } = make(181)
    const { calls, send } = heldSender()
    const operation = processCredentialBatches(plan, progress, send)
    assert.equal(calls.length, 4)
    if (uncertain === 'network') calls[2].reject(Error(secret))
    else calls[2].resolve({ imported: 1, duplicates: 0, failed: [] })
    await tick()
    assert.equal(progress.inFlight, 3)
    assert.equal(progress.status, 'running')
    assert.equal(progress.stopReason, 'uncertain')
    assert.equal(progress.unconfirmed.length, 20)
    assert.equal(progress.nextBatch, 4)
    calls[1].reject(Object.assign(Error(secret), { uncertain: false }))
    calls[3].resolve()
    calls[0].resolve({
      imported: 19,
      updated: 0,
      duplicates: 0,
      failed: [{ line: 2, reason: 'failed ' + secret + '-2' }],
    })
    await operation
    assert.equal(calls.length, 4)
    assert.equal(progress.inFlight, 0)
    assert.equal(progress.activeRows, 0)
    assert.equal(progress.status, 'paused')
    assert.equal(progress.stopReason, 'uncertain')
    assert.equal(progress.confirmed, 60)
    assert.equal(progress.report.imported, 39)
    assert.equal(progress.report.failed.length, 21)
    assert.deepEqual(
      progress.report.failed.map((r) => r.line),
      [2, ...Array.from({ length: 20 }, (_, i) => i + 21)],
    )
    assert.deepEqual(
      progress.unconfirmed.map((r) => r.line),
      Array.from({ length: 20 }, (_, i) => i + 41),
    )
    assert.ok(!JSON.stringify(progress).includes(secret))
    assert.equal(progress.completedBatches, 4)
    const rest = []
    await processCredentialBatches(plan, progress, async (payload) => {
      rest.push(payload)
      return reply(payload)
    })
    assert.equal(rest.length, 6)
    assert.equal(progress.report.imported, 140)
    assert.equal(progress.confirmed, 161)
    assert.equal(progress.status, 'review')
    assert.equal(progress.unconfirmed.length, 20)
    const sent = [...calls.map((c) => c.payload), ...rest].flatMap((payload) =>
      payload.split('\n').map((line) => line.split('|')[0]),
    )
    assert.equal(sent.length, 181)
    assert.equal(new Set(sent).size, 181)
  }
})

test('a second runner cannot dispatch while four active requests or a draining pause owns the plan', async () => {
  const { plan, progress } = make(101)
  const { calls, send } = heldSender()
  let pause = false
  const operation = processCredentialBatches(plan, progress, send, { shouldPause: () => pause })
  let unexpected = 0
  await processCredentialBatches(plan, progress, async () => {
    unexpected++
    return reply('x')
  })
  assert.equal(unexpected, 0)
  assert.equal(calls.length, 4)
  pause = true
  calls[3].resolve()
  await tick()
  await processCredentialBatches(plan, progress, async () => {
    unexpected++
    return reply('x')
  })
  assert.equal(unexpected, 0)
  calls.slice(0, 3).forEach((call) => call.resolve())
  await operation
  assert.equal(progress.status, 'paused')
  assert.equal(progress.nextBatch, 4)
})

test('unmount-style clearing of plan data does not lose in-flight receipt redaction', async () => {
  const { plan, progress } = make(101)
  const { calls, send } = heldSender()
  let disposed = false
  const operation = processCredentialBatches(plan, progress, send, { shouldPause: () => disposed })
  disposed = true
  for (const batch of plan.batches) batch.text = ''
  calls[0].resolve({
    imported: 19,
    updated: 0,
    duplicates: 0,
    failed: [{ line: 1, reason: 'echo ' + secret + '-1' }],
  })
  calls.slice(1).forEach((call) => call.resolve())
  await operation
  assert.equal(calls.length, 4)
  assert.equal(progress.report.failed[0].reason, 'echo [已隐藏]')
  assert.ok(!JSON.stringify(progress).includes(secret))
  assert.equal(progress.status, 'paused')
  assert.equal(progress.inFlight, 0)
})

test('render/yield hook errors wait for in-flight work instead of releasing the runner early', async () => {
  const { plan, progress } = make(101)
  const { calls, send } = heldSender()
  let updates = 0
  const operation = processCredentialBatches(plan, progress, send, {
    onChange: () => {
      if (++updates === 6) throw Error(secret)
    },
    yieldControl: async () => {
      throw Error(secret)
    },
  })
  assert.equal(calls.length, 4)
  calls[0].resolve()
  await tick()
  assert.equal(progress.inFlight, 3)
  assert.equal(progress.status, 'running')
  calls.slice(1).forEach((call) => call.resolve())
  await assert.rejects(operation, /显示更新中断/)
  assert.equal(progress.status, 'paused')
  assert.equal(progress.inFlight, 0)
  assert.equal(progress.confirmed, 80)
})

test('concurrency settings reject invalid values before dispatching or consuming payloads', async () => {
  for (const concurrency of [0, -1, 5, 1.5, '4', NaN]) {
    const { plan, progress } = make(41)
    await assert.rejects(
      processCredentialBatches(
        plan,
        progress,
        async () => {
          throw Error('unexpected')
        },
        { concurrency },
      ),
      /1 到 4/,
    )
    assert.equal(progress.nextBatch, 0)
    assert.equal(progress.status, 'ready')
    assert.ok(plan.batches.every((b) => b.text))
  }
})

test('SMTP preset records (163/126/QQ/Gmail) support em-dash, four-dash, pipe and drop web password', () => {
  const input = [
    'demo1@163.com—WebPass123!—AuthCode163A',
    'demo2@126.com----WebPass456----AuthCode126B',
    '10001@qq.com|AuthCodeQQC',
    'demo3@gmail.com\tWebPassG\tAppPassGmailD',
    'demo1@163.com—Duplicate—AnotherCode',
    'unknown@hotmail.com—WebPass—NoUUID',
  ].join('\n')
  const plan = planCredentialImport(input)
  assert.equal(plan.inspection.valid, 4)
  assert.equal(plan.inspection.duplicates, 1)
  assert.equal(plan.inspection.invalid.length, 1)
  assert.equal(plan.inspection.invalid[0].line, 6)
  assert.equal(plan.inspection.accounts[0].provider, '163')
  // Web login passwords must never enter inspection or batch payload.
  const serialized = JSON.stringify(plan)
  assert.ok(!serialized.includes('WebPass123!') && !serialized.includes('WebPass456') && !serialized.includes('WebPassG'))
  assert.ok(!JSON.stringify(plan.inspection).includes('AuthCode163A'))
  assert.equal(plan.batches[0].text.split('\n')[0], 'demo1@163.com|***|AuthCode163A')

  // Failure redaction also redacts SMTP authorization codes.
  const progress = createCredentialImportProgress(plan.inspection, plan.batches.length)
  const merged = mergeCredentialBatchReport(progress.report, plan.batches[0], {
    imported: 3,
    updated: 0,
    duplicates: 0,
    failed: [{ line: 1, reason: 'auth failed AuthCode163A' }],
  })
  assert.ok(!JSON.stringify(merged).includes('AuthCode163A'))
  assert.equal(merged.failed[0].reason, 'auth failed [已隐藏]')
})
