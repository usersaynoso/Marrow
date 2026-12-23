// The mass editor: a plain table of the library with actions that apply to
// every ticked title.

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Search, Trash2 } from 'lucide-react'
import { useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes } from '@/lib/format'
import { useMe } from '@/lib/session'
import { monitorModeNames, type LibraryRow, type MediaType } from '@/lib/types'
import { Button, Checkbox, Panel, Select } from '@/ui/kit'
import { StatusBadge, useLibraryOptions } from '@/ui/media'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Result = { updated?: number; deleted?: number; searching?: boolean; failures?: string[] }

export function LibraryBulk({ type, rows }: { type: MediaType; rows: LibraryRow[] }) {
  const qc = useQueryClient()
  const { can } = useMe()
  const opts = useLibraryOptions()
  const [picked, setPicked] = useState<Set<number>>(new Set())
  const [confirm, setConfirm] = useState(false)
  const [files, setFiles] = useState(false)
  const [exclude, setExclude] = useState(false)
  const ids = rows.filter((r) => picked.has(r.id)).map((r) => r.id)
  const n = ids.length
  const noun = type === 'tv' ? 'series' : n === 1 ? 'film' : 'films'
  const run = useMutation({
    mutationFn: (change: Record<string, unknown>) => api.post<Result>('/library/bulk', { ids, ...change }),
    onSuccess: (d) => {
      void qc.invalidateQueries({ queryKey: ['library'] })
      void qc.invalidateQueries({ queryKey: ['item'] })
      if (d.deleted !== undefined) {
        setConfirm(false)
        setPicked(new Set())
        if (d.failures?.length) notify.error(`${d.deleted} removed, ${d.failures.length} could not be`, d.failures[0])
        else notify.success(`${d.deleted} removed`)
      } else if (d.searching) notify.info(`Searching ${n} ${noun}`, 'This runs in the background.')
      else notify.success(`${d.updated ?? 0} updated`)
    },
    onError: (e) => notify.error(errorMessage(e)),
  })
  const toggle = (id: number) => {
    const next = new Set(picked)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    setPicked(next)
  }
  const all = rows.length > 0 && rows.every((r) => picked.has(r.id))
  const presetName = (id: number | null) => opts.data?.presets.find((p) => p.id === id)?.name ?? ''
  const roots = (opts.data?.roots ?? []).filter((r) => r.media_type === type)
  const pick = 'h-9 w-52!'

  return (
    <div>
      <Panel className="sticky top-3 z-10 mb-4 flex flex-wrap items-center gap-2.5 p-3">
        <p className="mr-1 text-sm font-semibold">{n === 0 ? 'Tick the titles to change' : `${n} selected`}</p>
        <Button size="sm" disabled={n === 0 || run.isPending} onClick={() => run.mutate({ monitored: true })}>
          Monitor
        </Button>
        <Button size="sm" disabled={n === 0 || run.isPending} onClick={() => run.mutate({ monitored: false })}>
          Stop monitoring
        </Button>
        <Select aria-label="Change quality preset" className={pick} value="" disabled={n === 0} onChange={(e) => e.target.value && run.mutate({ preset_id: Number(e.target.value) })}>
          <option value="">Quality preset...</option>
          {(opts.data?.presets ?? []).map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </Select>
        {roots.length > 1 && (
          <Select aria-label="Change library folder" className={pick} value="" disabled={n === 0} onChange={(e) => e.target.value && run.mutate({ root_folder_id: Number(e.target.value) })}>
            <option value="">Library folder...</option>
            {roots.map((r) => (
              <option key={r.id} value={r.id}>
                {r.path}
              </option>
            ))}
          </Select>
        )}
        {type === 'tv' && (
          <Select aria-label="Change which episodes are monitored" className={pick} value="" disabled={n === 0} onChange={(e) => e.target.value && run.mutate({ monitor_mode: e.target.value })}>
            <option value="">Episodes to monitor...</option>
            {(opts.data?.monitor_modes ?? []).map((m) => (
              <option key={m} value={m}>
                {monitorModeNames[m] ?? m}
              </option>
            ))}
          </Select>
        )}
        <Button size="sm" icon={<Search />} disabled={n === 0 || run.isPending} onClick={() => run.mutate({ search: true })}>
          Search
        </Button>
        <Button size="sm" variant="danger" icon={<Trash2 />} disabled={n === 0} onClick={() => (setFiles(false), setExclude(false), setConfirm(true))}>
          Remove
        </Button>
      </Panel>
      <Panel className="overflow-x-auto">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-line text-[12px] text-muted">
            <tr>
              <th className="w-10 px-4 py-2.5">
                <input type="checkbox" aria-label="Select all" checked={all} onChange={() => setPicked(all ? new Set() : new Set(rows.map((r) => r.id)))} className="size-4 accent-(--accent)" />
              </th>
              <th className="px-2 py-2.5 font-semibold">Title</th>
              <th className="px-2 py-2.5 font-semibold">Status</th>
              <th className="px-2 py-2.5 font-semibold">Monitored</th>
              <th className="px-2 py-2.5 font-semibold">Preset</th>
              <th className="px-4 py-2.5 text-right font-semibold">Size</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {rows.map((r) => (
              <tr key={r.id} onClick={() => toggle(r.id)} className="cursor-pointer hover:bg-ink/4">
                <td className="px-4 py-2">
                  <input type="checkbox" aria-label={`Select ${r.title}`} checked={picked.has(r.id)} onChange={() => toggle(r.id)} onClick={(e) => e.stopPropagation()} className="size-4 accent-(--accent)" />
                </td>
                <td className="px-2 py-2 font-medium">
                  {r.title} <span className="font-normal text-muted">{r.year || ''}</span>
                </td>
                <td className="px-2 py-2">
                  <StatusBadge status={r.status} ended={r.series_status === 'ended'} />
                </td>
                <td className="px-2 py-2 text-muted">{r.monitored ? 'Yes' : 'No'}</td>
                <td className="px-2 py-2 text-muted">{presetName(r.preset_id)}</td>
                <td className="px-4 py-2 text-right whitespace-nowrap text-muted tabular-nums">{r.size_bytes > 0 ? fmtBytes(r.size_bytes) : ''}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </Panel>
      <Modal
        open={confirm}
        onClose={() => setConfirm(false)}
        title={`Remove ${n} ${noun}?`}
        footer={
          <>
            <Button onClick={() => setConfirm(false)}>Cancel</Button>
            <Button variant="danger" loading={run.isPending} onClick={() => run.mutate({ delete: true, delete_files: files, exclude })}>
              Remove {n}
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-3">
          <p className="text-sm text-muted">They leave the library and stop being searched for.</p>
          {can('admin') && <Checkbox checked={files} onChange={setFiles} label="Also move their files to the trash" />}
          <Checkbox checked={exclude} onChange={setExclude} label="Keep import lists from adding them again" />
        </div>
      </Modal>
    </div>
  )
}
