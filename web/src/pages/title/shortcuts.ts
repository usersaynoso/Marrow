import { useEffect, useRef } from 'react'

const typing = 'input:not([type="checkbox"]):not([type="radio"]),textarea,select,[contenteditable]:not([contenteditable="false"])'

/**
 * Single-letter shortcuts for a page. They stay out of the way while someone is
 * typing, while a window is open on top, and when a modifier key is held.
 */
export function useShortcuts(keys: Record<string, () => void>, on: boolean) {
  const now = useRef(keys)
  useEffect(() => {
    now.current = keys
  })
  useEffect(() => {
    if (!on) return
    const press = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey || e.repeat || e.isComposing || e.defaultPrevented) return
      if (document.activeElement?.matches(typing) || document.querySelector('[aria-modal="true"]')) return
      const run = Object.hasOwn(now.current, e.key.toLowerCase()) ? now.current[e.key.toLowerCase()] : undefined
      if (!run) return
      e.preventDefault()
      run()
    }
    document.addEventListener('keydown', press)
    return () => document.removeEventListener('keydown', press)
  }, [on])
}
