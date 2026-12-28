// Aborting fetch is not enough: an already-settled promise can still resume.
// Every completion checks its controller so stale responses and errors stay out.
export function createRequestGate() {
  let active = null
  function cancel() {
    active?.abort()
    active = null
  }
  return {
    cancel,
    start() {
      cancel()
      active = new AbortController()
      return active
    },
    isCurrent(request) {
      return active === request && !request.signal.aborted
    },
  }
}
