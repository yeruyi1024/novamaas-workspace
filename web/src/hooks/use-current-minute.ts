import { useSyncExternalStore } from 'react'

const listeners = new Set<() => void>()
let minute = new Date()
let timer: ReturnType<typeof setTimeout>

function tick() {
  clearTimeout(timer)
  minute = new Date()
  for (const notify of listeners) notify()
  timer = setTimeout(tick, 60000 - (Date.now() % 60000))
}

function subscribe(notify: () => void) {
  listeners.add(notify)
  if (listeners.size === 1) {
    tick()
    document.addEventListener('visibilitychange', tick)
  }
  return () => {
    listeners.delete(notify)
    if (!listeners.size) {
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', tick)
    }
  }
}

const getMinute = () => minute
const inactive = () => () => {}
export function useCurrentMinute(enabled: boolean) {
  return useSyncExternalStore(
    enabled ? subscribe : inactive,
    getMinute,
    getMinute
  )
}
