// One Server-Sent Events connection for the whole app. Each topic refreshes
// the queries that depend on it, so screens stay current without polling.

import { useQueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'

import { notify } from '@/ui/toast'

const refresh: Record<string, string[][]> = {
  media: [['library'], ['item'], ['wanted'], ['calendar'], ['home'], ['history']],
  request: [['requests'], ['quota'], ['discover'], ['home']],
  health: [['portal'], ['health'], ['home']],
  queue: [['queue'], ['home'], ['item'], ['history'], ['blocklist']],
  task: [['tasks']],
  tunnel: [['tunnel']],
  watched: [['watched'], ['continue']],
}

type Listener = (data: unknown) => void
const listeners = new Map<string, Set<Listener>>()

/** Subscribe a component to raw events on a topic (logs, queue progress). */
export function useTopic(topic: string, fn: Listener) {
  useEffect(() => {
    let set = listeners.get(topic)
    if (!set) listeners.set(topic, (set = new Set()))
    set.add(fn)
    return () => void set.delete(fn)
  }, [topic, fn])
}

export function useLive() {
  const qc = useQueryClient()
  useEffect(() => {
    let es: EventSource | null = null
    let retry: ReturnType<typeof setTimeout> | undefined
    let stopped = false
    const pending = new Set<string>()
    let flush: ReturnType<typeof setTimeout> | undefined
    const connect = () => {
      es = new EventSource('/api/v1/events')
      for (const topic of [...Object.keys(refresh), 'log', 'notify']) {
        es.addEventListener(topic, (ev) => {
          let data: unknown = null
          try {
            data = JSON.parse((ev as MessageEvent).data)
          } catch {
            return
          }
          listeners.get(topic)?.forEach((fn) => fn(data))
          if (topic === 'notify') {
            const n = data as { kind?: string; title?: string; message?: string }
            if (n?.title) (n.kind === 'failure' || n.kind === 'tunnel_down' ? notify.error : notify.info)(n.title, n.message)
            return
          }
          if (!refresh[topic]) return
          // Bursts (a season import) collapse into one refetch.
          pending.add(topic)
          clearTimeout(flush)
          flush = setTimeout(() => {
            for (const t of pending) for (const key of refresh[t]) void qc.invalidateQueries({ queryKey: key })
            pending.clear()
          }, 400)
        })
      }
      es.onerror = () => {
        es?.close()
        if (!stopped) retry = setTimeout(connect, 5000)
      }
    }
    connect()
    return () => {
      stopped = true
      clearTimeout(retry)
      clearTimeout(flush)
      es?.close()
    }
  }, [qc])
}
