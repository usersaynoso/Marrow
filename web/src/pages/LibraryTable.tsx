// The library as a table. Editors can tick titles in it and change them together.

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Bookmark, BookmarkX } from 'lucide-react'
import { memo, useCallback, type Dispatch, type ReactNode, type SetStateAction } from 'react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes, fmtDateShort, fmtDateTime } from '@/lib/format'
import { useMe } from '@/lib/session'
import type { LibraryRow, MediaType } from '@/lib/types'
import { IconButton, Panel, cx } from '@/ui/kit'
import { StatusBadge, useLibraryOptions } from '@/ui/media'
import { notify } from '@/ui/toast'

import { LibraryActions } from './LibraryActions'
import { More } from './More'
import { sorts, type Dir, type SortKey } from './libraryView'

/** Switches monitoring for one title. The list changes at once and goes back if the server refuses. */
export function useMonitorToggle(type: MediaType) {
  const qc = useQueryClient()
  const key = ['library', type]
  const show = (id: number, monitored: boolean) => qc.setQueryData<LibraryRow[]>(key, (rows) => rows?.map((r) => (r.id === id ? { ...r, monitored } : r)))
  const m = useMutation({
    mutationKey: ['library-monitor'],
    mutationFn: ({ row, on }: { row: LibraryRow; on: boolean }) => api.patch(`/library/${row.id}`, { monitored: on }),
    onMutate: async ({ row, on }) => {
      await qc.cancelQueries({ queryKey: key })
      show(row.id, on)
    },
    onSuccess: (_, { row, on }) => notify.success(on ? `Monitoring ${row.title}` : `Stopped monitoring ${row.title}`),
    onError: (e, { row, on }) => {
      show(row.id, !on)
      notify.error(errorMessage(e))
    },
    onSettled: () => {
      // Several in a row: only the last one reads the list again, or an early answer would undo a later click on screen.
      if (qc.isMutating({ mutationKey: ['library-monitor'] }) > 1) return
      for (const k of ['library', 'item', 'wanted', 'home']) void qc.invalidateQueries({ queryKey: [k] })
    },
  })
  return (row: LibraryRow) => m.mutate({ row, on: !row.monitored })
}

export function usePresetName() {
  const presets = useLibraryOptions().data?.presets
  return useCallback((id: number | null) => presets?.find((p) => p.id === id)?.name ?? '', [presets])
}

type Props = {
  type: MediaType
  /** The whole library, before any filter. */
  library: LibraryRow[]
  /** What the filters leave, in order. */
  rows: LibraryRow[]
  sort: SortKey
  dir: Dir
  onSort: (k: SortKey) => void
  /** How many rows to draw. Ticks and totals still cover every one. */
  limit: number
  onMore: () => void
  picked: Set<number>
  setPicked: Dispatch<SetStateAction<Set<number>>>
}

export const LibraryTable = memo(function LibraryTable({ type, library, rows, sort, dir, onSort, limit, onMore, picked, setPicked }: Props) {
  const { can } = useMe()
  const presetName = usePresetName()
  const toggleMonitor = useMonitorToggle(type)
  const ticks = can('editor')
  const ids = rows.filter((r) => picked.has(r.id)).map((r) => r.id)
  const all = rows.length > 0 && ids.length === rows.length
  const toggle = (id: number) =>
    setPicked((cur) => {
      const next = new Set(cur)
      if (!next.delete(id)) next.add(id)
      return next
    })
  // Only what is on show: titles a filter is hiding keep the tick they had, and are not acted on.
  const toggleAll = () =>
    setPicked((cur) => {
      const next = new Set(cur)
      for (const r of rows) {
        if (all) next.delete(r.id)
        else next.add(r.id)
      }
      return next
    })
  // Added gives way first when it is tight, sooner for series, which have one more column. Disk space is then the last one.
  const narrow = type === 'tv' ? 'max-[1152px]:hidden' : 'max-md:hidden'
  const last = type === 'tv' ? 'max-[1152px]:pr-4' : 'max-md:pr-4'
  const Arrow = dir === 'asc' ? ArrowUp : ArrowDown
  const head = (k: SortKey, label: ReactNode, cls?: string): ReactNode => (
    <th aria-sort={sort === k ? (dir === 'asc' ? 'ascending' : 'descending') : undefined} className={cx('px-2 py-2.5 font-semibold', cls)}>
      <button type="button" title={`Sort by ${sorts[k].label.toLowerCase()}`} onClick={() => onSort(k)} className={cx('inline-flex items-center gap-1 whitespace-nowrap hover:text-ink', sort === k && 'text-ink')}>
        {label}
        {sort === k && <Arrow className="size-3.5" aria-hidden />}
      </button>
    </th>
  )
  return (
    <>
      <Panel>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-line text-[12px] text-muted">
              <tr>
                {ticks && (
                  <th className="w-10 py-2.5 pr-2 pl-4">
                    <input type="checkbox" aria-label="Select all" checked={all} ref={(el) => void (el && (el.indeterminate = ids.length > 0 && !all))} onChange={toggleAll} className="size-4 accent-(--accent)" />
                  </th>
                )}
                {head('title', 'Title', ticks ? '' : 'pl-4')}
                {head('year', 'Year', 'max-sm:hidden')}
                {head('status', 'Status', 'max-sm:hidden')}
                {type === 'tv' && head('missing', 'Episodes', 'max-md:hidden')}
                {head('monitored', <span className="max-sm:sr-only">Monitored</span>)}
                {head('preset', 'Preset', 'max-md:hidden')}
                {head('size', 'Disk space', cx('text-right', last))}
                {head('added', 'Added', cx('pr-4', narrow))}
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {rows.slice(0, limit).map((r) => (
                <tr key={r.id} className={picked.has(r.id) && ticks ? 'bg-accent/8' : 'hover:bg-ink/4'}>
                  {ticks && (
                    <td className="py-2 pr-2 pl-4">
                      <input type="checkbox" aria-label={`Select ${r.title}`} checked={picked.has(r.id)} onChange={() => toggle(r.id)} className="size-4 accent-(--accent)" />
                    </td>
                  )}
                  <td className={cx('min-w-32 px-2 py-2 font-medium', !ticks && 'pl-4')}>
                    <Link to={`/library/${r.id}`} className="hover:text-accent hover:underline">
                      {r.title}
                    </Link>
                    <span className="font-normal text-muted sm:hidden"> {r.year || ''}</span>
                    {/* On a phone the status sits under the title, which leaves room for the disk space. */}
                    <span className="mt-1 block sm:hidden">
                      <StatusBadge status={r.status} monitored={r.monitored} ended={r.series_status === 'ended'} />
                    </span>
                  </td>
                  <td className="px-2 py-2 text-muted tabular-nums max-sm:hidden">{r.year || ''}</td>
                  <td className="px-2 py-2 max-sm:hidden">
                    <StatusBadge status={r.status} monitored={r.monitored} ended={r.series_status === 'ended'} />
                  </td>
                  {type === 'tv' && (
                    <td className="px-2 py-2 whitespace-nowrap text-muted tabular-nums max-md:hidden">
                      {r.episode_count > 0 && `${r.episode_have}/${r.episode_count}`}
                      {r.episode_missing > 0 && ` · ${r.episode_missing} missing`}
                    </td>
                  )}
                  <td className="px-2 py-1 text-muted">
                    {ticks ? (
                      <IconButton label={`Monitor ${r.title}`} title={r.monitored ? 'Stop monitoring' : 'Monitor'} aria-pressed={r.monitored} onClick={() => toggleMonitor(r)}>
                        {r.monitored ? <Bookmark className="fill-current text-accent" /> : <BookmarkX />}
                      </IconButton>
                    ) : r.monitored ? (
                      'Yes'
                    ) : (
                      'No'
                    )}
                  </td>
                  <td className="px-2 py-2 text-muted max-md:hidden">{presetName(r.preset_id)}</td>
                  <td className={cx('px-2 py-2 text-right whitespace-nowrap text-muted tabular-nums', last)}>
                    {r.size_bytes > 0 ? (
                      fmtBytes(r.size_bytes)
                    ) : (
                      <>
                        <span aria-hidden>-</span>
                        <span className="sr-only">Nothing yet</span>
                      </>
                    )}
                  </td>
                  <td className={cx('py-2 pr-4 pl-2 whitespace-nowrap text-muted tabular-nums', narrow)} title={fmtDateTime(r.added_at)}>
                    {fmtDateShort(r.added_at)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <More shown={limit} of={rows.length} onMore={onMore} />
        <p className="flex flex-wrap justify-between gap-x-4 border-t border-line px-4 py-2.5 text-[13px] text-muted">
          <span>
            {rows.length} {type === 'tv' ? 'series' : rows.length === 1 ? 'film' : 'films'}
          </span>
          <span>
            Disk space used: <strong className="font-semibold text-ink tabular-nums">{fmtBytes(rows.reduce((n, r) => n + r.size_bytes, 0))}</strong>
          </span>
        </p>
      </Panel>
      {ids.length > 0 && ticks && <LibraryActions type={type} ids={ids} hidden={library.filter((r) => picked.has(r.id)).length - ids.length} onClear={() => setPicked(new Set())} />}
    </>
  )
})
