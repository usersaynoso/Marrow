// What can be done with a file once it is in the library: play it, download
// it, manage its subtitles, send it to the trash, or open the title on a
// media server.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Captions, Check, Download, ExternalLink, File as FileIcon, Play, Search, Trash2, Wand2 } from 'lucide-react'
import { useState } from 'react'
import { useNavigate } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes, fmtClock, fmtDuration } from '@/lib/format'
import { useMe } from '@/lib/session'
import { languageName, sourceNames, type ItemDetail, type MediaFile, type SubtitleTrack } from '@/lib/types'
import { useMarkWatched, useWatchedOne } from '@/features/watched'
import { itemSlots } from '@/pages/Item'
import { Badge, Button, Checkbox, ErrorNote, IconButton, Note, Panel, Spinner } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

export type ServerLink = { server: string; kind: string; url: string }

export function useServerLinks(itemID: number | undefined, enabled = true) {
  return useQuery({ queryKey: ['links', itemID], queryFn: () => api.get<ServerLink[]>(`/library/${itemID}/links`), enabled: !!itemID && enabled, staleTime: 5 * 60_000, retry: false })
}

export const downloadFile = (id: number) => window.location.assign(`/api/v1/files/${id}/stream?download=1`)

const fileSummary = (f: MediaFile) => [f.resolution ? `${f.resolution}p` : '', f.source ? (sourceNames[f.source] ?? f.source) : '', f.codec, f.audio_codec, f.release_group, f.duration_seconds ? fmtDuration(f.duration_seconds) : '', fmtBytes(f.size_bytes)].filter(Boolean).join(' · ')

// ---------------------------------------------------------------- subtitles

type Found = { provider: string; id: string; language: string; release_name: string; hearing_impaired: boolean; forced: boolean; hash_match: boolean; trusted: boolean; downloads: number; score: number }
const originNames: Record<string, string> = { embedded: 'In the file', sidecar: 'Came with the download', provider: 'Downloaded', manual: 'Chosen by hand' }

function Subtitles({ file }: { file: MediaFile }) {
  const qc = useQueryClient()
  const { can } = useMe()
  const edit = can('editor')
  const key = ['subtitles', file.id]
  const tracks = useQuery({ queryKey: key, queryFn: () => api.get<SubtitleTrack[]>(`/files/${file.id}/subtitles`) })
  const [found, setFound] = useState<{ results: Found[]; warnings: string[] } | null>(null)
  const refresh = () => void qc.invalidateQueries({ queryKey: key })
  const search = useMutation({
    mutationFn: () => api.post<{ results: Found[] | null; warnings: string[] | null }>(`/files/${file.id}/subtitles/search`, {}),
    onSuccess: (d) => setFound({ results: d.results ?? [], warnings: d.warnings ?? [] }),
    onError: (e) => notify.error('Subtitle search failed', errorMessage(e)),
  })
  const fetchBest = useMutation({
    mutationFn: () => api.post<{ added?: string[] | null }>(`/files/${file.id}/subtitles/fetch`, {}),
    onSuccess: (d) => (refresh(), d?.added?.length ? notify.success('Subtitles added', d.added.map(languageName).join(', ')) : notify.info('Nothing new was found')),
    onError: (e) => notify.error('Could not fetch subtitles', errorMessage(e)),
  })
  const download = useMutation({
    mutationFn: (f: Found) => api.post(`/files/${file.id}/subtitles/download`, f),
    onSuccess: () => (refresh(), notify.success('Subtitle added')),
    onError: (e) => notify.error('Could not download that subtitle', errorMessage(e)),
  })
  const remove = useMutation({ mutationFn: (id: number) => api.del(`/subtitles/${id}`), onSuccess: refresh, onError: (e) => notify.error(errorMessage(e)) })
  return (
    <div className="flex flex-col gap-3">
      {tracks.isLoading ? (
        <Spinner />
      ) : tracks.error ? (
        <ErrorNote>{errorMessage(tracks.error)}</ErrorNote>
      ) : tracks.data?.length ? (
        <Panel className="divide-y divide-line">
          {tracks.data.map((t) => (
            <div key={t.id} className="flex items-center gap-2.5 px-3 py-2 text-[13px]">
              <span className="min-w-0 flex-1 truncate font-medium">{languageName(t.language)}</span>
              {t.forced && <Badge>Forced</Badge>}
              {t.sdh && <Badge>SDH</Badge>}
              {!t.playable && <Badge tone="warn">Media server only</Badge>}
              <span className="text-xs text-muted">{originNames[t.origin] ?? t.origin}</span>
              {edit && t.origin !== 'embedded' && (
                <IconButton label={`Remove the ${languageName(t.language)} subtitle`} onClick={() => remove.mutate(t.id)}>
                  <Trash2 />
                </IconButton>
              )}
            </div>
          ))}
        </Panel>
      ) : (
        <p className="text-[13px] text-muted">This file has no subtitles yet.</p>
      )}
      {edit && (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" icon={<Wand2 />} loading={fetchBest.isPending} onClick={() => fetchBest.mutate()}>
            Fetch the best match
          </Button>
          <Button size="sm" icon={<Search />} loading={search.isPending} onClick={() => search.mutate()}>
            Search by hand
          </Button>
        </div>
      )}
      {found && (
        <>
          {found.warnings.map((w) => (
            <Note key={w} tone="warn">
              {w}
            </Note>
          ))}
          {found.results.length === 0 ? (
            <p className="text-[13px] text-muted">No subtitles were found. Check that a provider is set up under Settings.</p>
          ) : (
            <Panel className="max-h-72 divide-y divide-line overflow-y-auto">
              {found.results.map((f) => (
                <div key={f.provider + f.id} className="flex items-center gap-2.5 px-3 py-2">
                  <div className="min-w-0 flex-1">
                    <p className="truncate font-mono text-xs" title={f.release_name}>
                      {f.release_name || 'Unnamed'}
                    </p>
                    <p className="mt-0.5 text-xs text-muted">
                      {[languageName(f.language), f.provider, f.hash_match ? 'exact match for this file' : '', f.hearing_impaired ? 'SDH' : '', f.forced ? 'forced' : '', `score ${f.score}`].filter(Boolean).join(' · ')}
                    </p>
                  </div>
                  <IconButton label="Use this subtitle" disabled={download.isPending} onClick={() => download.mutate(f)}>
                    <Download />
                  </IconButton>
                </div>
              ))}
            </Panel>
          )}
        </>
      )}
    </div>
  )
}

// ------------------------------------------------------------- file dialog

/** Whether this person has watched what the file holds, with a way to change it. */
function WatchedLine({ d, file }: { d: ItemDetail; file: MediaFile }) {
  const { watched, position } = useWatchedOne(d.item.id, file.episode_id)
  const mark = useMarkWatched(d.item.id)
  // A series file that belongs to no episode has nothing to mark.
  if (d.item.media_type === 'tv' && !file.episode_id) return null
  return (
    <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
      <p className="text-[13px] text-muted">{[watched ? 'You have watched this' : '', position ? `${watched ? 'now' : 'You are'} at ${fmtClock(position.position)}` : ''].filter(Boolean).join(', ') || 'You have not watched this'}</p>
      <Button size="sm" icon={<Check />} loading={mark.isPending} onClick={() => mark.mutate({ watched: !watched, episodes: file.episode_id ? [file.episode_id] : [] })}>
        {watched ? 'Mark as not watched' : 'Mark as watched'}
      </Button>
    </div>
  )
}

function FileDialog({ d, file, onClose }: { d: ItemDetail; file: MediaFile; onClose: () => void }) {
  const qc = useQueryClient()
  const { can } = useMe()
  const [confirming, setConfirming] = useState(false)
  // Ticked to begin with: a file worth deleting is rarely worth fetching again.
  const [block, setBlock] = useState(true)
  const blocking = file.grabbed && block
  const episode = d.seasons.flatMap((s) => s.episodes).find((e) => e.id === file.episode_id)
  const monitored = d.item.monitored && (episode?.monitored ?? true)
  const del = useMutation({
    mutationFn: () => api.del(`/files/${file.id}?blocklist=${blocking}`),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['item', d.item.id] })
      void qc.invalidateQueries({ queryKey: ['trash'] })
      void qc.invalidateQueries({ queryKey: ['blocklist'] })
      if (blocking) notify.success('Deleted, and the release is blocked', monitored ? 'Marrow is looking for another.' : 'It is listed under Activity > Blocklist.')
      else notify.success('Moved to the trash', 'It can be put back from Settings > Trash.')
      onClose()
    },
    onError: (e) => notify.error('Could not delete the file', errorMessage(e)),
  })
  return (
    <Modal
      open
      onClose={onClose}
      title="File"
      footer={
        confirming ? (
          <>
            <div className="flex w-full flex-col gap-1.5">
              <span className="text-[13px] text-muted">Send this file to the trash?</span>
              {file.grabbed && <Checkbox checked={block} onChange={setBlock} label={monitored ? 'Never grab this release again, and look for another' : 'Never grab this release again'} />}
            </div>
            <Button variant="quiet" onClick={() => setConfirming(false)}>
              Keep it
            </Button>
            <Button variant="danger" loading={del.isPending} onClick={() => del.mutate()}>
              Delete
            </Button>
          </>
        ) : (
          <>
            {can('editor') && (
              <Button variant="quiet" icon={<Trash2 />} className="mr-auto" onClick={() => setConfirming(true)}>
                Delete
              </Button>
            )}
            <Button icon={<Download />} onClick={() => downloadFile(file.id)}>
              Download
            </Button>
            <Button variant="primary" icon={<Play />} to={`/play/${file.id}`}>
              Play
            </Button>
          </>
        )
      }
    >
      <p className="break-all font-mono text-xs">{file.storage_key}</p>
      <p className="mt-1 text-xs text-muted">{fileSummary(file)}</p>
      {file.release_title && <p className="mt-1 break-all text-xs text-muted">From {file.release_title}</p>}
      <WatchedLine d={d} file={file} />
      <h3 className="mb-2 mt-5 flex items-center gap-2 text-[13px] font-semibold">
        <Captions className="size-4 text-muted" /> Subtitles
      </h3>
      <Subtitles file={file} />
    </Modal>
  )
}

function FileButtons({ d, file }: { d: ItemDetail; file: MediaFile }) {
  const [open, setOpen] = useState(false)
  const navigate = useNavigate()
  return (
    <>
      <IconButton label="Play" className="max-sm:-mx-1.5" onClick={() => navigate(`/play/${file.id}`)}>
        <Play />
      </IconButton>
      <IconButton label="File, subtitles and download" className="max-sm:-mx-1.5" onClick={() => setOpen(true)}>
        <FileIcon />
      </IconButton>
      {open && <FileDialog d={d} file={file} onClose={() => setOpen(false)} />}
    </>
  )
}

function ItemPlay({ d }: { d: ItemDetail }) {
  const links = useServerLinks(d.item.id, d.files.length > 0)
  const file = d.item.media_type === 'movie' ? d.files[0] : undefined
  const { position } = useWatchedOne(d.item.id, null)
  return (
    <>
      {file && (
        <Button variant="primary" icon={<Play />} to={`/play/${file.id}${position ? '?resume=1' : ''}`}>
          {position ? `Resume from ${fmtClock(position.position)}` : 'Play'}
        </Button>
      )}
      {links.data?.map((l) => (
        <Button key={l.server + l.url} icon={<ExternalLink />} onClick={() => window.open(l.url, '_blank', 'noopener')}>
          Open in {l.server}
        </Button>
      ))}
    </>
  )
}

const prev = { ...itemSlots }
itemSlots.actions = (d) => (
  <>
    <ItemPlay d={d} />
    {prev.actions?.(d)}
  </>
)
itemSlots.fileActions = (d, f) => (
  <>
    {prev.fileActions?.(d, f)}
    <FileButtons d={d} file={f} />
  </>
)
itemSlots.episodeActions = (d, e) => {
  const f = d.files.find((x) => x.episode_id === e.id)
  return (
    <>
      {f && <FileButtons d={d} file={f} />}
      {prev.episodeActions?.(d, e)}
    </>
  )
}
