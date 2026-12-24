// What can be done to every ticked title at once: the bar under the table.

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Search, Trash2, X } from 'lucide-react'
import { useCallback, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { useMe } from '@/lib/session'
import { monitorModeNames, type MediaType } from '@/lib/types'
import { Button, Checkbox, IconButton, Panel, Select } from '@/ui/kit'
import { useLibraryOptions } from '@/ui/media'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type Result = { updated?: number; deleted?: number; searching?: boolean; failures?: string[] }

/** The most titles the server takes in one go. */
const BATCH = 2000

class Stopped extends Error {
  constructor(
    done: number,
    of: number,
    public why: string,
  ) {
    super(`Stopped after ${done} of ${of}`)
  }
}

/** One batch after another, with the results added up. The first one refused stops the rest. */
async function inBatches(ids: number[], change: Record<string, unknown>): Promise<Result> {
  const sum: Result = {}
  for (let at = 0; at < ids.length; at += BATCH) {
    try {
      const d = await api.post<Result>('/library/bulk', { ids: ids.slice(at, at + BATCH), ...change })
      if (d.updated !== undefined) sum.updated = (sum.updated ?? 0) + d.updated
      if (d.deleted !== undefined) sum.deleted = (sum.deleted ?? 0) + d.deleted
      sum.searching ||= d.searching
      sum.failures = [...(sum.failures ?? []), ...(d.failures ?? [])]
    } catch (e) {
      if (at === 0) throw e
      throw new Stopped(change.delete ? (sum.deleted ?? 0) : at, ids.length, errorMessage(e))
    }
  }
  return sum
}

/** `ids` are the ticked titles on show, the only ones acted on. `hidden` counts the ticks a filter is hiding. */
export function LibraryActions({ type, ids, hidden, onClear }: { type: MediaType; ids: number[]; hidden: number; onClear: () => void }) {
  const qc = useQueryClient()
  const { can } = useMe()
  const opts = useLibraryOptions()
  const [confirm, setConfirm] = useState(false)
  const [files, setFiles] = useState(false)
  const [exclude, setExclude] = useState(false)
  // Steady, so the dialog does not take the focus back each time a box in it is ticked.
  const close = useCallback(() => setConfirm(false), [])
  const nounFor = (k: number) => (type === 'tv' ? 'series' : k === 1 ? 'film' : 'films')
  const run = useMutation({
    mutationFn: ({ ids, change }: { ids: number[]; change: Record<string, unknown> }) => inBatches(ids, change),
    onSuccess: (d, { ids }) => {
      if (d.deleted !== undefined) {
        setConfirm(false)
        onClear()
        if (d.failures?.length) notify.error(`${d.deleted} removed, ${d.failures.length} could not be`, d.failures[0])
        else notify.success(`${d.deleted} removed`)
      } else if (d.searching) notify.info(`Searching ${ids.length} ${nounFor(ids.length)}`, 'This runs in the background.')
      else notify.success(`${d.updated ?? 0} updated`)
    },
    onError: (e) => (e instanceof Stopped ? notify.error(e.message, e.why) : notify.error(errorMessage(e))),
    // Also after a failure: some batches may have gone through.
    onSettled: () => {
      for (const k of ['library', 'item', 'wanted', 'home']) void qc.invalidateQueries({ queryKey: [k] })
    },
  })
  // While it runs the list may already be shrinking: the number asked for is the one to show.
  const n = run.isPending ? run.variables.ids.length : ids.length
  const noun = nounFor(n)
  const apply = (change: Record<string, unknown>) => run.mutate({ ids, change })
  const roots = (opts.data?.roots ?? []).filter((r) => r.media_type === type)
  const pick = 'h-9 w-52! shrink-0'

  return (
    <div className="sticky bottom-3 z-10 mt-3">
      <Panel className="flex flex-wrap items-center gap-2.5 p-3 shadow-[0_8px_30px_rgb(0_0_0/0.18)] max-sm:flex-nowrap max-sm:overflow-x-auto">
        <p role="status" className="mr-1 shrink-0 text-sm font-semibold">
          {n} selected
          {hidden > 0 && <span className="font-normal text-muted"> ({hidden} more hidden by the filters)</span>}
        </p>
        <Button size="sm" disabled={run.isPending} onClick={() => apply({ monitored: true })}>
          Monitor
        </Button>
        <Button size="sm" disabled={run.isPending} onClick={() => apply({ monitored: false })}>
          Stop monitoring
        </Button>
        <Select aria-label="Change quality preset" className={pick} value="" disabled={run.isPending} onChange={(e) => e.target.value && apply({ preset_id: Number(e.target.value) })}>
          <option value="">Quality preset...</option>
          {(opts.data?.presets ?? []).map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </Select>
        {roots.length > 1 && (
          <Select aria-label="Change library folder" className={pick} value="" disabled={run.isPending} onChange={(e) => e.target.value && apply({ root_folder_id: Number(e.target.value) })}>
            <option value="">Library folder...</option>
            {roots.map((r) => (
              <option key={r.id} value={r.id}>
                {r.path}
              </option>
            ))}
          </Select>
        )}
        {type === 'tv' && (
          <Select aria-label="Change which episodes are monitored" className={pick} value="" disabled={run.isPending} onChange={(e) => e.target.value && apply({ monitor_mode: e.target.value })}>
            <option value="">Episodes to monitor...</option>
            {(opts.data?.monitor_modes ?? []).map((m) => (
              <option key={m} value={m}>
                {monitorModeNames[m] ?? m}
              </option>
            ))}
          </Select>
        )}
        <Button size="sm" icon={<Search />} disabled={run.isPending} onClick={() => apply({ search: true })}>
          Search
        </Button>
        <Button size="sm" variant="danger" icon={<Trash2 />} disabled={run.isPending} onClick={() => (setFiles(false), setExclude(false), setConfirm(true))}>
          Remove
        </Button>
        <IconButton label="Clear the selection" onClick={onClear} className="ml-auto">
          <X />
        </IconButton>
      </Panel>
      <Modal
        open={confirm}
        onClose={close}
        title={`Remove ${n} ${noun}?`}
        footer={
          <>
            <Button onClick={close}>Cancel</Button>
            <Button variant="danger" loading={run.isPending} onClick={() => apply({ delete: true, delete_files: files, exclude })}>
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
