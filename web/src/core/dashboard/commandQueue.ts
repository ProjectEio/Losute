type Command = () => Promise<boolean>

// A foreground command owns the form from the moment it enters the queue.
// Preferences share the order but never prevent further preference changes.
export function createCommandQueue() {
  let tail = Promise.resolve(true)
  let occupied = false

  function enqueue(run: Command) {
    const result = tail.then(run)
    tail = result.catch(() => false)
    return result
  }

  function foreground(run: Command) {
    if (occupied) return
    occupied = true
    return enqueue(run).finally(() => {
      occupied = false
    })
  }

  return { foreground, enqueue }
}
