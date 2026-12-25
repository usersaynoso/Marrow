import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'

export type ThemeMode = 'light' | 'dark' | 'auto'

type ThemeState = {
  mode: ThemeMode
  /** The theme actually shown: `auto` resolved against the OS. */
  resolved: 'light' | 'dark'
  setMode: (mode: ThemeMode) => void
  /** The user asked for flat surfaces (Reduced Glass). */
  reducedGlass: boolean
  setReducedGlass: (on: boolean) => void
  /** Glass is not drawn: Reduced Glass is on, or WebGL2 is unavailable. */
  flat: boolean
  webgl2: boolean
  reducedMotion: boolean
}

const Ctx = createContext<ThemeState | null>(null)

const read = (key: string) => {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}
const write = (key: string, value: string) => {
  try {
    localStorage.setItem(key, value)
  } catch {
    // Storage is unavailable (private mode): the choice lasts for this page only.
  }
}

function detectWebGL2(): boolean {
  try {
    return !!document.createElement('canvas').getContext('webgl2')
  } catch {
    return false
  }
}

function useMedia(query: string): boolean {
  const [on, setOn] = useState(() => matchMedia(query).matches)
  useEffect(() => {
    const mq = matchMedia(query)
    const change = () => setOn(mq.matches)
    mq.addEventListener('change', change)
    return () => mq.removeEventListener('change', change)
  }, [query])
  return on
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<ThemeMode>(() => {
    const saved = read('marrow.theme')
    return saved === 'light' || saved === 'dark' ? saved : 'auto'
  })
  const [reducedGlass, setReducedState] = useState(() => read('marrow.reducedGlass') === '1')
  const [webgl2] = useState(detectWebGL2)
  const osDark = useMedia('(prefers-color-scheme: dark)') // live: follows the OS while in auto
  const reducedMotion = useMedia('(prefers-reduced-motion: reduce)')
  const resolved = mode === 'auto' ? (osDark ? 'dark' : 'light') : mode
  const flat = reducedGlass || !webgl2

  useEffect(() => {
    const el = document.documentElement
    el.dataset.theme = resolved
    el.dataset.themeMode = mode
    el.classList.toggle('dark', resolved === 'dark')
    el.dataset.glass = flat ? 'flat' : 'liquid'
    el.dataset.webgl2 = webgl2 ? 'yes' : 'no'
  }, [resolved, mode, flat, webgl2])

  const setMode = useCallback((m: ThemeMode) => {
    write('marrow.theme', m)
    setModeState(m)
  }, [])
  const setReducedGlass = useCallback((on: boolean) => {
    write('marrow.reducedGlass', on ? '1' : '0')
    setReducedState(on)
  }, [])

  const value = useMemo(
    () => ({ mode, resolved, setMode, reducedGlass, setReducedGlass, flat, webgl2, reducedMotion }) satisfies ThemeState,
    [mode, resolved, setMode, reducedGlass, setReducedGlass, flat, webgl2, reducedMotion],
  )
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useTheme(): ThemeState {
  const v = useContext(Ctx)
  if (!v) throw new Error('useTheme outside ThemeProvider')
  return v
}
