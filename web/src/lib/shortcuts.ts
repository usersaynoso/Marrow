// Single-key shortcuts, and the choice to do without them. The choice is kept
// in this browser: people who speak to their computer, or whose keyboard
// presses itself, need them off where they are, not everywhere.

import { useEffect, useRef, useSyncExternalStore } from 'react'

const KEY = 'marrow.shortcuts'
const listeners = new Set<() => void>()

function read(): boolean {
  try {
    return localStorage.getItem(KEY) !== '0'
  } catch {
    return true
  }
}
let enabled = read()

function subscribe(fn: () => void) {
  // Another tab may change it.
  const other = (e: StorageEvent) => {
    if (e.key !== KEY && e.key !== null) return
    enabled = read()
    fn()
  }
  listeners.add(fn)
  window.addEventListener('storage', other)
  return () => {
    listeners.delete(fn)
    window.removeEventListener('storage', other)
  }
}

export function setShortcutsEnabled(on: boolean) {
  enabled = on
  try {
    localStorage.setItem(KEY, on ? '1' : '0')
  } catch {
    // Storage is unavailable (private mode): the choice lasts for this page only.
  }
  listeners.forEach((l) => l())
}

/** Whether single-key shortcuts are on. Hide any mention of a key when they are not. */
export const useShortcutsEnabled = () => useSyncExternalStore(subscribe, () => enabled)

const typing = 'input:not([type="checkbox"]):not([type="radio"]),textarea,select,[contenteditable]:not([contenteditable="false"])'

/**
 * Single-key shortcuts for a page, by the key's name in lower case. They do
 * nothing when switched off, while someone is typing, while a window is open on
 * top, or when a modifier is held. `active` is the page's own say.
 */
export function useShortcuts(keys: Record<string, () => void>, active = true) {
  const on = useShortcutsEnabled() && active
  const now = useRef(keys)
  useEffect(() => {
    now.current = keys
  })
  useEffect(() => {
    if (!on) return
    const press = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || e.repeat || e.isComposing || e.defaultPrevented) return
      // Some keyboards need Shift to reach a sign such as "/", but never a letter.
      if (e.shiftKey && (e.key.length > 1 || e.key.toLowerCase() !== e.key.toUpperCase())) return
      if (document.activeElement?.matches(typing) || document.querySelector('[aria-modal="true"]')) return
      const name = e.key.toLowerCase()
      if (!Object.hasOwn(now.current, name)) return
      e.preventDefault()
      now.current[name]()
    }
    document.addEventListener('keydown', press)
    return () => document.removeEventListener('keydown', press)
  }, [on])
}
