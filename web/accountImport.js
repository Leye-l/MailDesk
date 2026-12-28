// Local inspection never returns a password or token. Microsoft or the SMTP/IMAP
// server remains the authority for validating a credential; this only previews structure.
const uuid = /^[a-f0-9]{8}-([a-f0-9]{4}-){3}[a-f0-9]{12}$/i
const mailbox = /^[^\s@|—]+@[^\s@|—]+\.[^\s@|—]+$/
const smtpPresetDomains = new Set([
  '163.com',
  '126.com',
  'qq.com',
  'foxmail.com',
  'gmail.com',
  'googlemail.com',
])
export const credentialImportLimits = Object.freeze({
  fileBytes: 2 * 1024 * 1024,
  batchRows: 20,
  concurrentBatches: 4,
  identityWorkersPerBatch: 4,
  displayRows: 100,
})
const bytes = (value) => new TextEncoder().encode(value).length

function splitImportFields(raw) {
  for (const sep of ['----', '——', '—', '|', '\t']) {
    if (raw.includes(sep)) return raw.split(sep).map((s) => s.trim())
  }
  return [raw]
}

function smtpProviderLabel(sender) {
  const domain = String(sender || '')
    .toLowerCase()
    .split('@')[1]
  if (!domain || !smtpPresetDomains.has(domain)) return ''
  if (domain === '163.com') return '163'
  if (domain === '126.com') return '126'
  if (domain === 'qq.com' || domain === 'foxmail.com') return 'QQ'
  return 'Gmail'
}

function credentialRecords(text) {
  const inspection = { valid: 0, duplicates: 0, invalid: [], accounts: [], total: 0 }
  const records = [],
    seen = new Set()
  const lines = text
    .replace(/^\uFEFF/, '')
    .replace(/\r\n?/g, '\n')
    .split('\n')
  for (let index = 0; index < lines.length; index++) {
    const raw = lines[index].trim()
    if (!raw) continue
    inspection.total++
    const fields = splitImportFields(raw)
    if (fields.length === 4 && mailbox.test(fields[0]) && (uuid.test(fields[2]) || uuid.test(fields[3]))) {
      const clientFirst = uuid.test(fields[2]),
        token = clientFirst ? fields[3] : fields[2]
      if (!token || token.length > 16384 || /[\s\u0000-\u001f\u007f]/.test(token)) {
        inspection.invalid.push({ line: index + 1, reason: '刷新令牌为空或格式不正确' })
        continue
      }
      const key = fields[0].toLowerCase()
      if (seen.has(key)) {
        inspection.duplicates++
        continue
      }
      seen.add(key)
      inspection.valid++
      inspection.accounts.push({ line: index + 1, sender: fields[0], kind: 'oauth' })
      // The password column is a discarded format placeholder, even in a batch.
      records.push({
        line: index + 1,
        text: [fields[0], '***', token, clientFirst ? fields[2] : fields[3]].join('|'),
      })
      continue
    }
    if ((fields.length === 2 || fields.length === 3) && mailbox.test(fields[0])) {
      const provider = smtpProviderLabel(fields[0])
      if (!provider) {
        inspection.invalid.push({
          line: index + 1,
          reason: '微软账号需为四列（含客户端 ID）；授权码导入仅支持 163、126、QQ/Foxmail、Gmail',
        })
        continue
      }
      const authCode = fields[fields.length - 1]
      if (!authCode || bytes(authCode) > 1024 || /[\u0000-\u001f\u007f\u200b-\u200f\ufeff]/.test(authCode)) {
        inspection.invalid.push({ line: index + 1, reason: '授权码为空或格式不正确' })
        continue
      }
      const key = fields[0].toLowerCase()
      if (seen.has(key)) {
        inspection.duplicates++
        continue
      }
      seen.add(key)
      inspection.valid++
      inspection.accounts.push({ line: index + 1, sender: fields[0], kind: 'smtp', provider })
      // Discard the optional middle web login password immediately; only send email + auth code.
      records.push({
        line: index + 1,
        text: [fields[0], '***', authCode].join('|'),
      })
      continue
    }
    inspection.invalid.push({
      line: index + 1,
      reason: '应为微软四列（含客户端 ID），或 163/126/QQ/Gmail 2–3 列（邮箱—密码—授权码 / 邮箱|授权码）',
    })
  }
  return { inspection, records }
}

export function inspectCredentialText(text) {
  return credentialRecords(text).inspection
}

// The plan contains sensitive payloads and must remain in component memory only.
// Neither the plan nor payloads belong in a result, browser storage or a log.
export function planCredentialImport(text) {
  if (typeof text !== 'string' || !text.trim()) throw Error('请粘贴或选择包含凭据的文本')
  if (bytes(text) > credentialImportLimits.fileBytes) throw Error('凭据文本不能超过 2 MiB')
  const { inspection, records } = credentialRecords(text)
  const batches = []
  let lines = [],
    payload = [],
    size = 0
  const flush = () => {
    if (!lines.length) return
    batches.push({ lines, text: payload.join('\n') })
    lines = []
    payload = []
    size = 0
  }
  for (const record of records) {
    const length = bytes(record.text) + (lines.length ? 1 : 0)
    if (
      lines.length &&
      (lines.length >= credentialImportLimits.batchRows || size + length > credentialImportLimits.fileBytes)
    )
      flush()
    lines.push(record.line)
    payload.push(record.text)
    size += bytes(record.text) + (lines.length > 1 ? 1 : 0)
  }
  flush()
  return { inspection, batches }
}

export function createCredentialImportProgress(inspection, batches) {
  return {
    status: 'ready',
    nextBatch: 0,
    activeBatches: [],
    activeRows: 0,
    completedBatches: 0,
    inFlight: 0,
    batchCount: batches,
    total: inspection.total,
    valid: inspection.valid,
    confirmed: 0,
    unconfirmed: [],
    stopReason: '',
    report: {
      imported: 0,
      updated: 0,
      duplicates: inspection.duplicates,
      failed: inspection.invalid.map((row) => ({ ...row })),
    },
  }
}

function uncertainReceipt() {
  return Object.assign(Error('导入回执不完整，本批结果未确认，请先到邮箱管理核对。'), { uncertain: true })
}

export function mergeCredentialBatchReport(report, batch, response) {
  if (!response || !Array.isArray(response.failed)) throw uncertainReceipt()
  const count = batch.lines.length
  const imported = response.imported,
    updated = response.updated ?? 0,
    duplicates = response.duplicates
  if (
    [imported, updated, duplicates].some(
      (value) => !Number.isSafeInteger(value) || value < 0 || value > count,
    )
  )
    throw uncertainReceipt()
  const seen = new Set()
  const secrets = batch.text
    .split('\n')
    .map((line) => line.split('|')[2])
    .filter(Boolean)
  const failed = response.failed.map((row) => {
    if (
      !row ||
      !Number.isInteger(row.line) ||
      row.line < 1 ||
      row.line > count ||
      seen.has(row.line) ||
      typeof row.reason !== 'string'
    )
      throw uncertainReceipt()
    seen.add(row.line)
    // Backend failures are already public summaries. Never copy a response's
    // unknown fields, account tokens or arbitrary object into the result UI.
    let reason = row.reason
    for (const secret of secrets) reason = reason.replaceAll(secret, '[已隐藏]')
    return { line: batch.lines[row.line - 1], reason: reason.slice(0, 512) }
  })
  if (imported + updated + duplicates + failed.length !== count) throw uncertainReceipt()
  return {
    imported: report.imported + imported,
    updated: report.updated + updated,
    duplicates: report.duplicates + duplicates,
    failed: [...report.failed, ...failed].sort((a, b) => a.line - b.line),
  }
}

// A started batch owns a slot until its receipt has settled. The cursor moves
// at dispatch (not completion), so out-of-order receipts, pauses and uncertainty
// cannot replay an already started batch. Only never-started payloads can resume.
const credentialRuns = new WeakSet()
export async function processCredentialBatches(
  plan,
  progress,
  send,
  {
    concurrency = credentialImportLimits.concurrentBatches,
    shouldPause = () => false,
    onChange = () => {},
    yieldControl = () => Promise.resolve(),
  } = {},
) {
  if (credentialRuns.has(progress) || progress.status === 'running') return
  if (
    !Number.isInteger(concurrency) ||
    concurrency < 1 ||
    concurrency > credentialImportLimits.concurrentBatches
  )
    throw Error('导入并发批次数应为 1 到 4 的整数')
  credentialRuns.add(progress)
  progress.status = 'running'
  progress.stopReason = ''
  let stopped = false,
    callbackFailed = false
  const changed = () => {
    try {
      onChange()
    } catch {
      // A broken rendering hook must not release the runner while requests are
      // still in flight, or permit a second invocation to replay those rows.
      callbackFailed = true
      stopped = true
    }
  }
  const paused = () => {
    try {
      return shouldPause()
    } catch {
      callbackFailed = true
      stopped = true
      return true
    }
  }
  changed()
  async function worker() {
    while (!stopped && !paused() && progress.nextBatch < plan.batches.length) {
      const index = progress.nextBatch++,
        source = plan.batches[index],
        // Clearable source data can disappear during component unmount. The
        // current request keeps its own short-lived copy for receipt redaction.
        batch = { lines: source.lines, text: source.text }
      source.text = ''
      progress.activeBatches = [...progress.activeBatches, index + 1].sort((a, b) => a - b)
      progress.activeRows += batch.lines.length
      progress.inFlight++
      changed()
      try {
        const response = await send(batch.text)
        progress.report = mergeCredentialBatchReport(progress.report, batch, response)
        progress.confirmed += batch.lines.length
      } catch (error) {
        stopped = true
        if (error?.uncertain !== false) {
          progress.unconfirmed.push(
            ...batch.lines.map((line) => ({
              line,
              reason: '本批回执未确认，请在邮箱管理核对；不会自动重试。',
            })),
          )
          progress.unconfirmed.sort((a, b) => a.line - b.line)
          progress.stopReason = 'uncertain'
        } else {
          progress.report = {
            ...progress.report,
            failed: [
              ...progress.report.failed,
              ...batch.lines.map((line) => ({ line, reason: '本批请求未受理，请核对导入选项后重新检查。' })),
            ].sort((a, b) => a.line - b.line),
          }
          progress.confirmed += batch.lines.length
          if (progress.stopReason !== 'uncertain') progress.stopReason = 'rejected'
        }
      } finally {
        batch.text = ''
        progress.activeBatches = progress.activeBatches.filter((number) => number !== index + 1)
        progress.activeRows -= batch.lines.length
        progress.inFlight--
        progress.completedBatches++
        changed()
      }
      try {
        await yieldControl()
      } catch {
        callbackFailed = true
        stopped = true
      }
    }
  }
  try {
    // Every worker catches request/receipt failures. Await all of them before
    // making pause/resume available, including requests already in flight when
    // another batch becomes uncertain or the user requests a pause.
    await Promise.all(
      Array.from({ length: Math.min(concurrency, plan.batches.length - progress.nextBatch) }, worker),
    )
  } finally {
    if (progress.nextBatch >= plan.batches.length)
      progress.status = progress.unconfirmed.length ? 'review' : 'completed'
    else progress.status = 'paused'
    credentialRuns.delete(progress)
    changed()
  }
  if (callbackFailed) throw Error('导入显示更新中断，已等待在途批次完成；请核对结果后继续未开始批次。')
}

export function containsUnmaskedCredentials(text) {
  return text
    .replace(/^\uFEFF/, '')
    .split(/\r\n?|\n/)
    .some((raw) => {
      const line = raw.trim()
      if (!line.includes('----') && !line.includes('|') && !line.includes('—')) return false
      const fields = splitImportFields(line)
      return fields.length !== 4 || !mailbox.test(fields[0]) || fields.slice(1).some((s) => s !== '***')
    })
}
