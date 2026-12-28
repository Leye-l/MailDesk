// Bounded independent I/O, not Promise.all over an unbounded input. Results
// retain input order. The first rejection stops dispatch, but all requests that
// have already started are drained before the caller can retry or leave.
export async function concurrentMap(items, work, { limit = 4, signal, shouldStop = () => false } = {}) {
  if (!Number.isInteger(limit) || limit < 1 || limit > 8) throw Error('并发数应为 1–8 的整数')
  const results = new Array(items.length)
  let next = 0,
    failure,
    failed = false
  const stopped = () => {
    if (failed || signal?.aborted) return true
    try {
      return shouldStop()
    } catch (error) {
      failure = error
      failed = true
      return true
    }
  }
  const run = async () => {
    while (!stopped() && next < items.length) {
      const index = next++
      try {
        results[index] = await work(items[index], index)
      } catch (error) {
        if (!failed) failure = error
        failed = true
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, run))
  if (failed) throw failure
  if (signal?.aborted) throw new DOMException('操作已取消', 'AbortError')
  return results
}
