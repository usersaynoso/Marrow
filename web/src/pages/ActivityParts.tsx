// Small pieces shared by the three lists on the Activity page.

import { Search } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router'

import { fmtAgo, fmtDateTime } from '@/lib/format'
import { Input, cx } from '@/ui/kit'

export function ItemLink({ id, title }: { id: number | null; title: string | null }) {
  if (!id || !title) return <span className="text-muted">Removed title</span>
  return (
    <Link to={`/library/${id}`} className="font-medium hover:text-accent">
      {title}
    </Link>
  )
}

/** "3h ago", with the exact date and time on hover. */
export function Ago({ at }: { at: number }) {
  return (
    <time dateTime={new Date(at * 1000).toISOString()} title={fmtDateTime(at)}>
      {fmtAgo(at)}
    </time>
  )
}

/** Filters live in the address, so a reload, a link and Back all keep them. */
export function useFilters() {
  const [params, setParams] = useSearchParams()
  const set = (changes: Record<string, string | null>) => {
    // Read from the address itself: on a slow device what was last drawn can
    // be behind it, and a filter chosen a moment ago would be lost.
    const next = new URLSearchParams(window.location.search)
    for (const [k, v] of Object.entries(changes)) {
      if (v) next.set(k, v)
      else next.delete(k)
    }
    setParams(next, { replace: true })
  }
  return { get: (name: string) => params.get(name) ?? '', set }
}

/** A text filter that reports a moment after typing stops. */
export function FilterBox({ value, onChange, label, className }: { value: string; onChange: (v: string) => void; label: string; className?: string }) {
  const [text, setText] = useState(value)
  const report = useRef(onChange)
  const sent = useRef(value)
  useEffect(() => void (report.current = onChange))
  // Changed from outside: Back, a link, or "Show everything".
  useEffect(() => {
    if (value !== sent.current) {
      sent.current = value
      setText(value)
    }
  }, [value])
  useEffect(() => {
    const next = text.trim()
    if (next === sent.current) return
    const t = setTimeout(() => {
      sent.current = next
      report.current(next)
    }, 250)
    return () => clearTimeout(t)
  }, [text])
  return (
    <div role="search" className={cx('relative w-full sm:w-64', className)}>
      <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" />
      <Input type="search" aria-label={label} placeholder={label} maxLength={200} value={text} onChange={(e) => setText(e.target.value)} className="h-9! pl-9!" />
    </div>
  )
}

/** Tick boxes for a table. Only rows on show count as picked. */
export function usePicked<T extends { id: number }>(shown: T[]) {
  const [picked, setPicked] = useState<Set<number>>(new Set())
  const rows = shown.filter((r) => picked.has(r.id))
  const all = shown.length > 0 && rows.length === shown.length
  return {
    rows,
    has: (id: number) => picked.has(id),
    clear: () => setPicked(new Set()),
    toggle: (id: number) => {
      const next = new Set(picked)
      if (!next.delete(id)) next.add(id)
      setPicked(next)
    },
    all,
    toggleAll: () => setPicked(all ? new Set() : new Set(shown.map((r) => r.id))),
  }
}

export function PickBox({ label, checked, some, onChange }: { label: string; checked: boolean; some?: boolean; onChange: () => void }) {
  return (
    <input
      type="checkbox"
      aria-label={label}
      checked={checked}
      ref={(el) => {
        if (el) el.indeterminate = !checked && !!some
      }}
      onChange={onChange}
      className="size-4 align-middle accent-(--accent)"
    />
  )
}
