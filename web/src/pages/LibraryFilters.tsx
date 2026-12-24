// The bar above a library: the everyday filters as pills, the rest in a
// drawer, and a line that says what is being hidden.

import { ArrowDown, ArrowUp, LayoutGrid, Search, SlidersHorizontal, Table2, X } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'

import { useShortcutsEnabled } from '@/lib/shortcuts'
import { shownStatus } from '@/lib/status'
import type { LibraryRow, MediaType } from '@/lib/types'
import { Button, Checkbox, Field, IconButton, Input, Pill, Select, cx } from '@/ui/kit'
import { useLibraryOptions } from '@/ui/media'
import { Drawer } from '@/ui/overlay'

import { filterRows, folderKey, monitoredKey, presetKey, seriesKey, sorts, sortsFor, statuses, tally, type Dir, type Filters, type Layout, type SortKey, type View } from './libraryView'

type Option = { value: string; label: string; count: number }
type Picker = { key: 'preset' | 'series' | 'genre' | 'folder'; label: string; any: string; options: Option[] }

/** The less common filters, each offered only when it would split this library (or is already on). */
function usePickers(type: MediaType, rows: LibraryRow[], view: View): { pickers: Picker[]; missing: number | null } {
  const opts = useLibraryOptions()
  return useMemo(() => {
    const make = (key: Picker['key'], label: string, any: string, of: (r: LibraryRow) => string | string[], name: (v: string) => string): Picker | null => {
      const used = new Set(tally(rows, of).keys())
      if (used.size < 2 && !view[key]) return null
      if (view[key]) used.add(view[key])
      const counts = tally(filterRows(rows, view, key), of)
      const options = [...used].map((v) => ({ value: v, label: name(v), count: counts.get(v) ?? 0 })).sort((a, b) => a.label.localeCompare(b.label))
      return { key, label, any, options }
    }
    const folderName = (v: string) => {
      const root = opts.data?.roots.find((r) => `${r.storage_backend_id}:${r.path}` === v)
      return root ? `${root.backend_name}: ${root.path}` : v === 'none' ? 'No folder' : v.slice(v.indexOf(':') + 1)
    }
    const pickers = [
      make('preset', 'Quality preset', 'Any preset', presetKey, (v) => (v === 'none' ? 'No preset' : (opts.data?.presets.find((p) => String(p.id) === v)?.name ?? 'Unknown preset'))),
      type === 'tv' ? make('series', 'Series status', 'Continuing and ended', seriesKey, (v) => (v === 'ended' ? 'Ended' : 'Continuing')) : null,
      make('genre', 'Genre', 'Any genre', (r) => r.genres, (v) => v),
      make('folder', 'Library folder', 'Any folder', folderKey, folderName),
    ].filter((p) => p !== null)
    const behind = rows.filter((r) => r.episode_missing > 0).length
    const missing = type === 'tv' && (view.missing || (behind > 0 && behind < rows.length)) ? filterRows(rows, view, 'missing').filter((r) => r.episode_missing > 0).length : null
    return { pickers, missing }
  }, [type, rows, view, opts.data])
}

const Count = ({ n }: { n: number }) => <span className="font-normal tabular-nums">{n}</span>

type Props = {
  type: MediaType
  noun: string
  /** The whole library, before any filter. */
  rows: LibraryRow[]
  shown: number
  /** `q` is what is in the box right now. */
  view: View
  /** The view the titles were last worked out for, which may be a key or two behind. The counts go with it. */
  counted: View
  onText: (text: string) => void
  onTextDone: () => void
  onFilter: (change: Partial<Filters>) => void
  onSort: (sort: SortKey, dir: Dir) => void
  onClear: () => void
  layout: Layout
  onLayout: (l: Layout) => void
}

export function LibraryFilters({ type, noun, rows, shown, view, counted, onText, onTextDone, onFilter, onSort, onClear, layout, onLayout }: Props) {
  const [open, setOpen] = useState(false)
  const close = useCallback(() => setOpen(false), [])
  const box = useRef<HTMLDivElement>(null)
  const { pickers, missing } = usePickers(type, rows, counted)
  const held = useMemo(() => new Set(rows.map(shownStatus)), [rows])
  const byStatus = useMemo(() => tally(filterRows(rows, counted, 'status'), shownStatus), [rows, counted])
  const byMonitored = useMemo(() => tally(filterRows(rows, counted, 'monitored'), monitoredKey), [rows, counted])
  const anyStatus = [...byStatus.values()].reduce((n, c) => n + c, 0)

  // "/" goes to the filter box, unless something is being typed or a dialog is open.
  const shortcuts = useShortcutsEnabled()
  useEffect(() => {
    if (!shortcuts) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.ctrlKey || e.metaKey || e.altKey || e.defaultPrevented) return
      const at = e.target as HTMLElement | null
      if (at?.closest?.('input:not([type="checkbox"]),textarea,select,[contenteditable="true"]') || document.querySelector('[role="dialog"]')) return
      e.preventDefault()
      const input = box.current?.querySelector('input')
      input?.focus()
      input?.select()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [shortcuts])

  const chips: { key: keyof Filters; label: ReactNode }[] = pickers.filter((p) => view[p.key]).map((p) => ({ key: p.key, label: p.options.find((o) => o.value === view[p.key])?.label }))
  if (view.missing) chips.push({ key: 'missing', label: 'Missing episodes' })
  const filtered = chips.length > 0 || !!view.status || !!view.monitored || !!view.q.trim()
  const s = sorts[view.sort]
  const back = view.dir === 'asc' ? 'desc' : 'asc'

  return (
    <div className="mb-5 flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <div ref={box} className="relative w-full sm:w-60">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted" />
          <Input
            aria-label={`Filter ${noun}`}
            aria-keyshortcuts={shortcuts ? '/' : undefined}
            placeholder="Filter by title"
            value={view.q}
            onChange={(e) => onText(e.target.value)}
            onBlur={onTextDone}
            onKeyDown={(e) => e.key === 'Escape' && view.q && onFilter({ q: '' })}
            className="h-9 pr-9 pl-9"
          />
          {view.q ? (
            <button
              type="button"
              aria-label="Clear the text"
              onClick={() => {
                onFilter({ q: '' })
                box.current?.querySelector('input')?.focus()
              }}
              className="absolute top-1/2 right-2 flex size-6 -translate-y-1/2 items-center justify-center rounded-full text-muted hover:bg-ink/8 hover:text-ink"
            >
              <X className="size-3.5" />
            </button>
          ) : !shortcuts ? null : (
            <kbd aria-hidden title="Press / to filter" className="pointer-events-none absolute top-1/2 right-2.5 hidden -translate-y-1/2 rounded-md border border-line px-1.5 font-sans text-[11px] text-muted lg:block">
              /
            </kbd>
          )}
        </div>
        {(pickers.length > 0 || missing !== null) && (
          <button
            type="button"
            aria-haspopup="dialog"
            onClick={() => setOpen(true)}
            className={cx('inline-flex h-9 items-center gap-2 rounded-xl border px-3 text-sm font-medium transition-colors', chips.length > 0 ? 'border-accent bg-accent/14 text-accent' : 'border-line bg-surface hover:bg-raised')}
          >
            <SlidersHorizontal className="size-4" />
            Filters
            {chips.length > 0 && <Count n={chips.length} />}
          </button>
        )}
        <div className="ml-auto flex min-w-0 items-center gap-1.5 max-sm:flex-1">
          <Select aria-label="Sort by" value={view.sort} onChange={(e) => onSort(e.target.value as SortKey, sorts[e.target.value as SortKey].first)} className="h-9 min-w-0 flex-1 sm:w-36! sm:flex-none">
            {sortsFor(type).map((k) => (
              <option key={k} value={k}>
                {sorts[k].label}
              </option>
            ))}
          </Select>
          <IconButton label={`Order: ${s[view.dir]}. Change to ${s[back]}`} onClick={() => onSort(view.sort, back)}>
            {view.dir === 'asc' ? <ArrowUp /> : <ArrowDown />}
          </IconButton>
          <div role="group" aria-label="Layout" className="flex rounded-xl border border-line bg-surface p-0.5">
            {(
              [
                ['posters', 'Posters', LayoutGrid],
                ['table', 'Table', Table2],
              ] as const
            ).map(([id, label, Icon]) => (
              <button key={id} type="button" aria-label={label} title={label} aria-pressed={layout === id} onClick={() => onLayout(id)} className={cx('flex size-7.5 items-center justify-center rounded-[10px]', layout === id ? 'bg-accent/14 text-accent' : 'text-muted hover:text-ink')}>
                <Icon className="size-4" />
              </button>
            ))}
          </div>
        </div>
      </div>

      {/* A choice that would show nothing with the others that are on, such as Wanted with Unmonitored, cannot be pressed. */}
      <div className="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Status" className="contents">
          <Pill active={!view.status} onClick={() => onFilter({ status: '' })}>
            All <Count n={anyStatus} />
          </Pill>
          {statuses
            .filter((f) => held.has(f.id) || view.status === f.id)
            .map((f) => (
              <Pill key={f.id} active={view.status === f.id} disabled={!byStatus.get(f.id)} onClick={() => onFilter({ status: f.id })}>
                {f.label} <Count n={byStatus.get(f.id) ?? 0} />
              </Pill>
            ))}
        </div>
        <span aria-hidden className="mx-1 h-5 w-px bg-line max-sm:hidden" />
        <div role="group" aria-label="Monitoring" className="flex flex-wrap gap-2 max-sm:w-full">
          {(['yes', 'no'] as const).map((m) => (
            <Pill key={m} active={view.monitored === m} disabled={!byMonitored.get(m)} onClick={() => onFilter({ monitored: view.monitored === m ? '' : m })}>
              {m === 'yes' ? 'Monitored' : 'Unmonitored'} <Count n={byMonitored.get(m) ?? 0} />
            </Pill>
          ))}
        </div>
      </div>

      {filtered && (
        <div className="flex flex-wrap items-center gap-2 text-[13px]">
          <p role="status" className="mr-1 text-muted">
            Showing {shown} of {rows.length} {noun}
          </p>
          {chips.map((c) => (
            <button key={c.key} type="button" onClick={() => onFilter({ [c.key]: '' })} className="inline-flex h-7 max-w-full items-center gap-1.5 rounded-full bg-accent/14 px-3 font-medium text-accent hover:bg-accent/20">
              <span className="sr-only">Remove filter: </span>
              <span className="truncate">{c.label}</span>
              <X className="size-3.5 shrink-0" aria-hidden />
            </button>
          ))}
          {shown > 0 && (
            <button type="button" onClick={onClear} className="h-7 rounded-full px-2 font-medium text-accent hover:underline">
              Clear filters
            </button>
          )}
        </div>
      )}

      <Drawer
        open={open}
        onClose={close}
        title="Filters"
        footer={
          <>
            <Button variant="quiet" disabled={!filtered} onClick={onClear}>
              Clear filters
            </Button>
            <Button variant="primary" onClick={close}>
              {`Show ${shown} ${noun === 'films' && shown === 1 ? 'film' : noun}`}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-4">
          {pickers.map((p) => (
            <Field key={p.key} label={p.label}>
              <Select value={view[p.key]} onChange={(e) => onFilter({ [p.key]: e.target.value })}>
                <option value="">{p.any}</option>
                {p.options.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label} ({o.count})
                  </option>
                ))}
              </Select>
            </Field>
          ))}
          {missing !== null && <Checkbox checked={!!view.missing} onChange={(on) => onFilter({ missing: on ? '1' : '' })} label={`Only series with missing episodes (${missing})`} />}
        </div>
      </Drawer>
    </div>
  )
}
