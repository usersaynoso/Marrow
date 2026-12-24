// Notifications. Liquid mode uses GlassToaster; flat mode a small CSS toaster
// fed by the same notify() calls.

import { CheckCircle2, Info, TriangleAlert, X } from 'lucide-react'
import { useSyncExternalStore } from 'react'

import { GlassToaster, toast as glassToast } from '@/components/liquid-glass/glass-toast'
import { useTheme } from '@/lib/theme'

type Kind = 'success' | 'error' | 'info'
/** One thing to do about it, such as Undo. It closes the notification. */
export type ToastAction = { label: string; onAction: () => void }
type Item = { id: number; kind: Kind; title: string; description?: string; action?: ToastAction }

let items: Item[] = []
let seq = 0
const listeners = new Set<() => void>()
const emit = () => listeners.forEach((l) => l())

function dismiss(id: number) {
  items = items.filter((i) => i.id !== id)
  emit()
}

function push(kind: Kind, title: string, description?: string, action?: ToastAction) {
  if (document.documentElement.dataset.glass !== 'flat') {
    glassToast[kind](title, description || action ? { description, action } : undefined)
    return
  }
  const id = ++seq
  items = [...items, { id, kind, title, description, action }].slice(-4)
  emit()
  setTimeout(() => dismiss(id), kind === 'error' ? 8000 : 5000)
}

export const notify = {
  success: (title: string, description?: string, action?: ToastAction) => push('success', title, description, action),
  error: (title: string, description?: string, action?: ToastAction) => push('error', title, description, action),
  info: (title: string, description?: string, action?: ToastAction) => push('info', title, description, action),
}

const icons = { success: CheckCircle2, error: TriangleAlert, info: Info }
const tone = { success: 'text-good', error: 'text-bad', info: 'text-accent' }

function FlatToaster() {
  const list = useSyncExternalStore(
    (cb) => {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
    () => items,
  )
  return (
    <div role="region" aria-label="Notifications" aria-live="polite" className="pointer-events-none fixed top-4 right-4 z-[60] flex w-[min(22rem,calc(100vw-2rem))] flex-col gap-2">
      {list.map((t) => {
        const Icon = icons[t.kind]
        return (
          <div key={t.id} className="anim-rise pointer-events-auto flex items-start gap-3 rounded-2xl border border-line bg-surface p-3.5 shadow-lg">
            <Icon className={`mt-0.5 size-4.5 shrink-0 ${tone[t.kind]}`} />
            <div className="min-w-0 flex-1">
              <p className="text-sm font-semibold">{t.title}</p>
              {t.description && <p className="mt-0.5 text-[13px] text-muted">{t.description}</p>}
            </div>
            {t.action && (
              <button type="button" onClick={() => (dismiss(t.id), t.action?.onAction())} className="shrink-0 text-[13px] font-semibold text-accent hover:underline">
                {t.action.label}
              </button>
            )}
            <button type="button" aria-label="Dismiss" onClick={() => dismiss(t.id)} className="text-muted hover:text-ink">
              <X className="size-4" />
            </button>
          </div>
        )
      })}
    </div>
  )
}

export function Toaster() {
  const { flat, reducedMotion } = useTheme()
  return flat ? <FlatToaster /> : <GlassToaster gather={false} aria-label="Notifications" />
}
