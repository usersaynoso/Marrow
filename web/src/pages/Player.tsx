// The built-in player. A file the browser can open as it stands is played
// directly; one in the wrong container (an MKV, say) is repackaged on the fly
// into HLS without re-encoding; anything the browser cannot decode at all is
// handed to a media server.

import { useQuery } from '@tanstack/react-query'
import Hls from 'hls.js'
import { ArrowLeft, Download, ExternalLink, MonitorPlay, Play, TriangleAlert } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useParams } from 'react-router'

import { downloadFile, useServerLinks } from '@/features/files'
import { api, errorMessage } from '@/lib/api'
import { fmtBytes } from '@/lib/format'
import { languageName, type SubtitleTrack } from '@/lib/types'
import { Button, ErrorNote, Field, Note, Panel, Select, Spinner } from '@/ui/kit'
import { PageTitle } from '@/ui/title'

type Track = { index: number; codec: string; mime: string; language: string; title: string; channels: number; default: boolean }
export type Playback = {
  file_id: number
  media_item_id: number
  title: string
  size_bytes: number
  duration: number
  container: string
  direct_type: string
  video_codec: string
  video_mime: string
  width: number
  height: number
  hdr: string
  audio: Track[]
  can_remux: boolean
  probed: boolean
  storage: string
  remote: boolean
  metered: boolean
  encrypted: boolean
}
type Info = { playback: Playback; subtitles: SubtitleTrack[] | null; episode: { season_number: number; episode_number: number; title: string } | null }
export type Mode = 'direct' | 'remux' | 'handoff'

const probe = typeof document === 'undefined' ? null : document.createElement('video')
const plays = (type: string) => !!probe && probe.canPlayType(type) !== ''
const mseTakes = (type: string) => typeof MediaSource !== 'undefined' && MediaSource.isTypeSupported(type)
export const nativeHLS = () => plays('application/vnd.apple.mpegurl')

const channelNames: Record<number, string> = { 1: 'mono', 2: 'stereo', 6: '5.1', 8: '7.1' }
export const trackLabel = (t: Track) => [languageName(t.language || 'und'), t.codec.toUpperCase(), channelNames[t.channels] ?? (t.channels ? `${t.channels} ch` : ''), t.title].filter(Boolean).join(' · ')

/** Decides how a file can be played in this browser, and why not when it cannot. */
export function plan(p: Playback, audio: number): { mode: Mode; why?: string } {
  const track = p.audio.find((t) => t.index === audio)
  const first = p.audio.find((t) => t.default) ?? p.audio[0]
  if (!p.probed) {
    // Without ffprobe Marrow knows only the container: try it and see.
    if (p.direct_type && plays(p.direct_type)) return { mode: 'direct' }
    return p.can_remux ? { mode: 'remux' } : { mode: 'handoff', why: 'This file is in a container browsers cannot open, and ffmpeg is not installed to repackage it.' }
  }
  const videoOK = !p.video_mime ? false : plays(`video/mp4; codecs="${p.video_mime}"`) || mseTakes(`video/mp4; codecs="${p.video_mime}"`) || (p.direct_type === 'video/webm' && plays(`video/webm; codecs="${p.video_mime}"`))
  if (!videoOK) return { mode: 'handoff', why: `This browser cannot decode the video (${p.video_codec.toUpperCase() || 'unknown codec'}${p.hdr ? `, ${p.hdr.toUpperCase()}` : ''}). Marrow never re-encodes, so a media server has to play it.` }
  const audioOK = (t?: Track) => !t || (!!t.mime && (plays(`audio/mp4; codecs="${t.mime}"`) || mseTakes(`audio/mp4; codecs="${t.mime}"`) || (p.direct_type === 'video/webm' && plays(`audio/webm; codecs="${t.mime}"`))))
  const chosen = track ?? first
  // A browser plays only the first audio track of a file it opens directly.
  if (p.direct_type && plays(p.direct_type) && chosen === first && audioOK(first)) return { mode: 'direct' }
  if (!audioOK(chosen)) {
    const other = p.audio.find(audioOK)
    return { mode: 'handoff', why: other ? `This browser cannot play that audio track (${chosen!.codec.toUpperCase()}). Choose another, or use a media server.` : `This browser cannot play the audio (${chosen!.codec.toUpperCase()}). Marrow never re-encodes, so a media server has to play it.` }
  }
  if (!p.can_remux) return { mode: 'handoff', why: 'This file needs repackaging to play in a browser, and ffmpeg is not installed.' }
  if (!nativeHLS() && !Hls.isSupported()) return { mode: 'handoff', why: 'This browser cannot play streamed video.' }
  return { mode: 'remux' }
}

function Video({ info, mode, audio, onFail }: { info: Info; mode: 'direct' | 'remux'; audio: number; onFail: (msg: string) => void }) {
  const ref = useRef<HTMLVideoElement>(null)
  const [starting, setStarting] = useState(mode === 'remux')
  const id = info.playback.file_id
  useEffect(() => {
    const video = ref.current
    if (!video) return
    let hls: Hls | null = null
    let gone = false
    if (mode === 'direct') {
      video.src = `/api/v1/files/${id}/stream`
      return () => {
        video.removeAttribute('src')
        video.load()
      }
    }
    setStarting(true)
    api
      .post<{ url: string }>(`/files/${id}/hls`, audio >= 0 ? { audio } : {})
      .then(({ url }) => {
        if (gone) return
        setStarting(false)
        if (!Hls.isSupported()) {
          video.src = url
          return
        }
        hls = new Hls({ startPosition: 0, xhrSetup: (xhr) => xhr.setRequestHeader('X-Requested-With', 'marrow') })
        hls.on(Hls.Events.ERROR, (_e, data) => {
          if (!data.fatal) return
          if (data.type === Hls.ErrorTypes.MEDIA_ERROR) {
            hls?.recoverMediaError()
            return
          }
          onFail(data.response?.code === 410 ? 'Playback stopped because it sat idle. Reload to start again.' : `Playback failed (${data.details}).`)
        })
        hls.loadSource(url)
        hls.attachMedia(video)
      })
      .catch((e) => !gone && onFail(errorMessage(e)))
    return () => {
      gone = true
      hls?.destroy()
      video.removeAttribute('src')
      video.load()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, mode, audio])
  const subs = (info.subtitles ?? []).filter((s) => s.playable)
  return (
    <div className="relative aspect-video w-full overflow-hidden rounded-2xl bg-black">
      <video
        ref={ref}
        className="size-full"
        controls
        autoPlay
        playsInline
        onError={() => mode === 'direct' && onFail('The browser could not play this file directly.')}
      >
        {subs.map((s) => (
          <track key={s.id} kind={s.sdh ? 'captions' : 'subtitles'} src={`/api/v1/subtitles/${s.id}/vtt`} srcLang={s.language} label={`${languageName(s.language)}${s.forced ? ' (forced)' : ''}${s.sdh ? ' (SDH)' : ''}`} />
        ))}
      </video>
      {starting && (
        <div className="absolute inset-0 grid place-items-center bg-black/60">
          <Spinner />
        </div>
      )}
    </div>
  )
}

export function Player() {
  const { id } = useParams()
  const q = useQuery({ queryKey: ['playback', id], queryFn: () => api.get<Info>(`/files/${id}/playback`), retry: false, staleTime: 60_000 })
  const p = q.data?.playback
  const [audio, setAudio] = useState(-1)
  const [failed, setFailed] = useState<string | null>(null)
  const [fallback, setFallback] = useState(false) // direct play failed: repackage instead
  const [agreed, setAgreed] = useState(false)
  useEffect(() => {
    setAudio(-1)
    setFailed(null)
    setFallback(false)
    setAgreed(false)
  }, [id])
  const decided = useMemo(() => {
    if (!p) return null
    const d = plan(p, audio)
    if (d.mode === 'direct' && fallback) return p.can_remux ? { mode: 'remux' as Mode } : { mode: 'handoff' as Mode, why: 'The browser could not play this file, and ffmpeg is not installed to repackage it.' }
    return d
  }, [p, audio, fallback])
  const handoff = decided?.mode === 'handoff' || !!failed
  const links = useServerLinks(p?.media_item_id, handoff)

  if (q.isLoading)
    return (
      <div className="grid h-64 place-items-center">
        <Spinner />
      </div>
    )
  if (q.error || !p || !decided) return <ErrorNote>{q.error ? errorMessage(q.error) : 'That file is not in the library.'}</ErrorNote>

  const ep = q.data!.episode
  const heading = ep ? `${p.title} · S${String(ep.season_number).padStart(2, '0')}E${String(ep.episode_number).padStart(2, '0')}${ep.title ? ` · ${ep.title}` : ''}` : p.title
  const selected = audio >= 0 ? audio : ((p.audio.find((t) => t.default) ?? p.audio[0])?.index ?? -1)
  const waiting = p.metered && !agreed && !handoff
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-4">
      <PageTitle title={heading} />
      <div className="flex items-center gap-3">
        <Link to={`/library/${p.media_item_id}`} className="grid size-9 shrink-0 place-items-center rounded-full border border-line text-muted hover:text-ink" aria-label="Back to the title">
          <ArrowLeft className="size-4" />
        </Link>
        <h1 className="min-w-0 flex-1 truncate text-lg font-semibold">{heading}</h1>
      </div>

      {handoff ? (
        <Panel className="flex flex-col items-start gap-4 p-6">
          <div className="flex items-start gap-3">
            <TriangleAlert className="mt-0.5 size-5 shrink-0 text-warn" />
            <div>
              <p className="font-medium">This one will not play in the browser</p>
              <p className="mt-1 text-[13px] text-muted">{failed ?? decided.why}</p>
            </div>
          </div>
          <div className="flex flex-wrap gap-2">
            {links.data?.map((l) => (
              <Button key={l.server + l.url} variant="primary" icon={<ExternalLink />} onClick={() => window.open(l.url, '_blank', 'noopener')}>
                Open in {l.server}
              </Button>
            ))}
            <Button icon={<Download />} onClick={() => downloadFile(p.file_id)}>
              Download ({fmtBytes(p.size_bytes)})
            </Button>
            {failed && (
              <Button variant="quiet" onClick={() => (setFailed(null), setFallback(false))}>
                Try again
              </Button>
            )}
          </div>
          {links.isLoading && <p className="text-xs text-muted">Looking for this title on your media servers...</p>}
          {links.data?.length === 0 && !p.encrypted && <p className="text-xs text-muted">Add Plex, Jellyfin or Emby under Settings &gt; Media servers and a link to this title appears here.</p>}
          {p.encrypted && <p className="text-xs text-muted">This file is encrypted on {p.storage}, so a media server cannot read it there either. Download it to watch elsewhere.</p>}
        </Panel>
      ) : waiting ? (
        <Panel className="flex aspect-video flex-col items-center justify-center gap-4 p-6 text-center">
          <MonitorPlay className="size-8 text-muted" />
          <p className="max-w-md text-[13px] text-muted">
            This file is kept on {p.storage}, which may charge for downloads. Playing all of it fetches up to {fmtBytes(p.size_bytes)}.
          </p>
          <Button variant="primary" icon={<Play />} onClick={() => setAgreed(true)}>
            Play
          </Button>
        </Panel>
      ) : (
        <Video key={`${decided.mode}:${audio}`} info={q.data!} mode={decided.mode as 'direct' | 'remux'} audio={audio} onFail={(msg) => (decided.mode === 'direct' && p.can_remux && !fallback ? setFallback(true) : setFailed(msg))} />
      )}

      <div className="flex flex-wrap items-end gap-4">
        {p.audio.length > 1 && (
          <Field label="Audio" className="min-w-64">
            <Select value={selected} onChange={(e) => (setFailed(null), setAudio(Number(e.target.value)))}>
              {p.audio.map((t) => (
                <option key={t.index} value={t.index}>
                  {trackLabel(t)}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <p className="pb-2 text-xs text-muted">
          {[p.height ? `${p.width}×${p.height}` : '', p.video_codec.toUpperCase(), p.hdr.toUpperCase(), p.container.toUpperCase(), fmtBytes(p.size_bytes), handoff ? '' : decided.mode === 'direct' ? 'playing the file as it is' : 'repackaged for the browser, not re-encoded'].filter(Boolean).join(' · ')}
        </p>
      </div>
      {decided.mode === 'remux' && !handoff && <Note>While a file is being repackaged you can skip only as far as Marrow has got. It runs well ahead of playback, so give it a moment before jumping to the end.</Note>}
      {!p.probed && <Note tone="warn">ffprobe is not installed, so Marrow cannot tell in advance whether a file will play. Install ffmpeg for dependable playback.</Note>}
    </div>
  )
}
