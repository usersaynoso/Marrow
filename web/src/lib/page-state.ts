// Small hooks for what a page is showing: choices kept between visits, text
// that settles before it is searched for, and the width of the window.

import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { useSearchParams } from 'react-router'

/** A choice kept in this browser between visits. Anything unknown in storage falls back. */
export function useRemembered<T extends string>(key: string, options: readonly T[], fallback: T): [T, (v: T) => void] {
  const [value, setValue] = useState<T>(() => {
    try {
      const v = localStorage.getItem(key) as T | null
      return v !== null && options.includes(v) ? v : fallback
    } catch {
      return fallback
    }
  })
  const set = useCallback(
    (v: T) => {
      setValue(v)
      try {
        localStorage.setItem(key, v)
      } catch {
        // Storage is unavailable (private mode): the choice lasts for this page only.
      }
    },
    [key],
  )
  return [value, set]
}

const onOff = ['1', '0'] as const

/** An on or off choice kept in this browser between visits. */
export function useRememberedSwitch(key: string, fallback: boolean): [boolean, (on: boolean) => void] {
  const [v, set] = useRemembered(key, onOff, fallback ? '1' : '0')
  return [v === '1', useCallback((on: boolean) => set(on ? '1' : '0'), [set])]
}

export function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

/** Whether a media query matches, kept up to date. */
export function useMedia(query: string): boolean {
  const subscribe = useCallback(
    (cb: () => void) => {
      const m = window.matchMedia(query)
      m.addEventListener('change', cb)
      return () => m.removeEventListener('change', cb)
    },
    [query],
  )
  return useSyncExternalStore(subscribe, () => window.matchMedia(query).matches)
}

/**
 * What a page is showing, kept in the address so that Back and a reload return
 * to it. `choose` changes some of it; an empty value takes a choice out.
 */
export function useUrlChoices(): [URLSearchParams, (changes: Record<string, string>) => void] {
  const [params, setParams] = useSearchParams()
  const choose = (changes: Record<string, string>) => {
    // From the address itself: `params` is a render behind when two choices
    // are made in quick succession, and the first would be lost.
    const next = new URLSearchParams(window.location.search)
    for (const [k, v] of Object.entries(changes)) {
      if (v) next.set(k, v)
      else next.delete(k)
    }
    setParams(next, { replace: true })
  }
  return [params, choose]
}

/**
 * A text box whose settled text lives in the address bar. `apply` puts it
 * there. A change of address from elsewhere, such as Back or a link in the
 * menu, changes the box.
 */
export function useUrlText(current: string, apply: (text: string) => void, ms = 350): [string, (v: string) => void] {
  const [text, setText] = useState(current)
  const [seen, setSeen] = useState(current)
  // What this box last sent. The address catches up a moment later, and by then
  // more may have been typed, which must stay.
  const [sent, setSent] = useState<string | null>(null)
  if (current !== seen) {
    setSeen(current)
    setSent(null)
    if (current !== sent) setText(current)
  }
  // The newest `apply`, so a choice made while the text settles is not undone.
  const latest = useRef(apply)
  useEffect(() => {
    latest.current = apply
  })
  useEffect(() => {
    const next = text.trim()
    if (next === current) return
    const t = setTimeout(() => {
      setSent(next)
      latest.current(next)
    }, ms)
    return () => clearTimeout(t)
  }, [text, current, ms])
  return [text, setText]
}
