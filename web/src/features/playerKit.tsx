// The parts of a video player that do not depend on where the video comes
// from: keyboard shortcuts, remembered volume, speed and languages, the
// screen lock, media keys, picture-in-picture, and the row of controls that
// goes under the picture. Everything works on a plain <video> element, given
// as state rather than a ref so that it is set up again when it changes.

import { Gauge, Keyboard, Maximize, Minimize, PictureInPicture2, SkipBack, SkipForward } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'

import { api, errorMessage } from '@/lib/api'
import { useShortcutsEnabled } from '@/lib/shortcuts'
import { languageName, type SubtitleTrack } from '@/lib/types'
import { Button, IconButton, Select } from '@/ui/kit'
import { Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

type VideoEl = HTMLVideoElement | null

// ------------------------------------------------------------- preferences

type SubtitleChoice = { language: string; forced: boolean; sdh: boolean }
export type PlayerPrefs = {
  volume?: number
  muted?: boolean
  speed?: number
  /** The language of the last audio track chosen by hand. */
  audio?: string
  /** The last subtitles chosen by hand, or "off". */
  subtitles?: SubtitleChoice | 'off'
}

const prefsKey = 'marrow-player'

/** What was chosen last time in this browser. */
export function readPrefs(): PlayerPrefs {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(prefsKey) ?? '{}')
    return v && typeof v === 'object' ? (v as PlayerPrefs) : {}
  } catch {
    return {}
  }
}

export function writePrefs(change: Partial<PlayerPrefs>) {
  try {
    localStorage.setItem(prefsKey, JSON.stringify({ ...readPrefs(), ...change }))
  } catch {
    // Storage is unavailable (private mode): the choice lasts for this video only.
  }
}

export const speeds = [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2]
const speedName = (n: number) => `${n}x`

/** Keeps volume and speed the same from one video to the next. */
export function useVolumeAndSpeed(video: VideoEl) {
  const [speed, setSpeed] = useState(() => {
    const s = readPrefs().speed
    return s && speeds.includes(s) ? s : 1
  })
  const wanted = useRef(speed)
  useLayoutEffect(() => {
    if (!video) return
    const p = readPrefs()
    if (typeof p.volume === 'number' && p.volume >= 0 && p.volume <= 1) video.volume = p.volume
    if (p.muted) video.muted = true
    // Loading a new source goes back to the default speed, so set both.
    video.defaultPlaybackRate = wanted.current
    video.playbackRate = wanted.current
    const onVolume = () => writePrefs({ volume: video.volume, muted: video.muted })
    // The browser's own menu can change the speed too.
    const onRate = () => {
      if (video.playbackRate === wanted.current || video.playbackRate === 0) return
      wanted.current = video.playbackRate
      video.defaultPlaybackRate = video.playbackRate
      writePrefs({ speed: video.playbackRate })
      setSpeed(video.playbackRate)
    }
    video.addEventListener('volumechange', onVolume)
    video.addEventListener('ratechange', onRate)
    return () => {
      video.removeEventListener('volumechange', onVolume)
      video.removeEventListener('ratechange', onRate)
    }
  }, [video])
  const change = useCallback(
    (n: number) => {
      wanted.current = n
      writePrefs({ speed: n })
      setSpeed(n)
      if (video) {
        video.defaultPlaybackRate = n
        video.playbackRate = n
      }
    },
    [video],
  )
  return { speed, setSpeed: change }
}

// ---------------------------------------------------------------- subtitles

/**
 * Puts the subtitles back as they were left last time and remembers changes,
 * whether made with a key or in the browser's own menu. Each <track> needs a
 * data-id with the subtitle's id.
 */
export function useSubtitles(video: VideoEl, subs: SubtitleTrack[]) {
  const [current, setCurrent] = useState<number | null>(null)
  const applied = useRef<number | null>(null)
  const last = useRef<number | null>(null) // what the key brings back
  const ids = subs.map((s) => s.id).join()
  const list = useRef(subs)
  list.current = subs
  const tracks = useCallback(() => [...(video?.querySelectorAll('track') ?? [])], [video])
  const show = useCallback(
    (id: number | null) => {
      applied.current = id
      if (id !== null) last.current = id
      for (const el of tracks()) el.track.mode = Number(el.dataset.id) === id ? 'showing' : 'disabled'
      setCurrent(id)
    },
    [tracks],
  )
  const remember = (id: number | null) => {
    const s = list.current.find((t) => t.id === id)
    writePrefs({ subtitles: s ? { language: s.language, forced: s.forced, sdh: s.sdh } : 'off' })
  }
  useLayoutEffect(() => {
    applied.current = last.current = null
    setCurrent(null)
    if (!video || !ids) return
    const want = readPrefs().subtitles
    if (want && want !== 'off') {
      const near = (s: SubtitleTrack) => (s.forced === want.forced ? 0 : 2) + (s.sdh === want.sdh ? 0 : 1)
      const best = list.current.filter((s) => s.language === want.language).sort((a, b) => near(a) - near(b))[0]
      if (best) show(best.id)
    }
    const onChange = () => {
      const el = tracks().find((t) => t.track.mode === 'showing')
      const id = el ? Number(el.dataset.id) : null
      if (id === applied.current) return
      applied.current = id
      if (id !== null) last.current = id
      setCurrent(id)
      remember(id)
    }
    video.textTracks.addEventListener('change', onChange)
    return () => video.textTracks.removeEventListener('change', onChange)
  }, [video, ids, show, tracks])
  /** Turns subtitles on or off and returns the ones now showing. */
  const toggle = useCallback(() => {
    const id = applied.current !== null ? null : (last.current ?? list.current.find((s) => !s.forced)?.id ?? list.current[0]?.id ?? null)
    if (id === null && applied.current === null) return undefined
    show(id)
    remember(id)
    return list.current.find((s) => s.id === id) ?? null
  }, [show])
  return { current: subs.find((s) => s.id === current) ?? null, toggle }
}

const shiftText = (ms: number) => (ms === 0 ? 'on time' : `${Math.abs(ms) / 1000} s ${ms > 0 ? 'later' : 'earlier'}`)

/**
 * Moves the showing subtitles half a second at a time. The lines are moved
 * where they are, so nothing is fetched again, and the correction is saved
 * for everyone.
 */
export function SubtitleTiming({ video, track }: { video: VideoEl; track: SubtitleTrack }) {
  const [offset, setOffset] = useState(track.offset_ms)
  const saved = useRef(track.offset_ms)
  const save = useRef<{ timer: ReturnType<typeof setTimeout>; run: () => void } | null>(null)
  const lines = () => [...(video?.querySelectorAll('track') ?? [])].find((t) => Number(t.dataset.id) === track.id)
  const move = (ms: number) => {
    for (const c of lines()?.track.cues ?? []) {
      c.startTime += ms / 1000
      c.endTime += ms / 1000
    }
  }
  const nudge = (ms: number) => {
    if (lines()?.readyState !== HTMLTrackElement.LOADED) {
      notify.info('The subtitles are still loading', 'Try again in a moment.')
      return
    }
    const next = offset + ms
    move(ms)
    setOffset(next)
    if (save.current) clearTimeout(save.current.timer)
    const run = () => {
      save.current = null
      api
        .patch(`/subtitles/${track.id}`, { offset_ms: next })
        .then(() => {
          saved.current = next
          track.offset_ms = next
        })
        .catch((e) => notify.error('The subtitle timing was not saved', errorMessage(e)))
    }
    save.current = { timer: setTimeout(run, 800), run }
  }
  // Leaving does not lose the last change.
  useEffect(
    () => () => {
      if (!save.current) return
      clearTimeout(save.current.timer)
      save.current.run()
    },
    [],
  )
  return (
    <div role="group" aria-label={`Timing of the ${languageName(track.language)} subtitles`} className="flex items-center gap-1.5 text-[13px] text-muted">
      <Button size="sm" variant="quiet" aria-label="Show subtitles 0.5 seconds earlier" onClick={() => nudge(-500)}>
        -0.5 s
      </Button>
      <span aria-live="polite">Subtitles {shiftText(offset)}</span>
      <Button size="sm" variant="quiet" aria-label="Show subtitles 0.5 seconds later" onClick={() => nudge(500)}>
        +0.5 s
      </Button>
    </div>
  )
}

// ----------------------------------------------------- screen and media keys

/** Keeps the screen on while a video is playing, where the browser can. */
export function useWakeLock(video: VideoEl) {
  useEffect(() => {
    if (!video || !('wakeLock' in navigator)) return
    let lock: WakeLockSentinel | null = null
    let asking = false
    let gone = false
    const playing = () => !gone && !video.paused && !video.ended
    const release = () => {
      void lock?.release().catch(() => {})
      lock = null
    }
    const update = async () => {
      if (!playing()) return release()
      if (asking || (lock && !lock.released) || document.visibilityState !== 'visible') return
      asking = true
      // Refused on a low battery, say: the screen then dims as usual.
      lock = await navigator.wakeLock.request('screen').catch(() => null)
      asking = false
      if (!playing()) release()
    }
    const run = () => void update()
    const on = ['playing', 'pause', 'ended', 'emptied'] as const
    for (const e of on) video.addEventListener(e, run)
    // The browser drops the lock when the tab is hidden.
    document.addEventListener('visibilitychange', run)
    run()
    return () => {
      gone = true
      for (const e of on) video.removeEventListener(e, run)
      document.removeEventListener('visibilitychange', run)
      release()
    }
  }, [video])
}

/** Names what is playing for the lock screen and media keys, and answers them. */
export function useMediaSession(active: boolean, about: { title: string; artist?: string; poster?: string }, keys: { previous?: () => void; next?: () => void; seekBy: (seconds: number) => void }) {
  const now = useRef(keys)
  now.current = keys
  const { title, artist, poster } = about
  const hasPrevious = !!keys.previous
  const hasNext = !!keys.next
  useEffect(() => {
    if (!active || !('mediaSession' in navigator)) return
    const ms = navigator.mediaSession
    ms.metadata = new MediaMetadata({ title, artist: artist ?? '', artwork: poster ? [{ src: poster }] : [] })
    const set = (action: MediaSessionAction, fn: MediaSessionActionHandler | null) => {
      try {
        ms.setActionHandler(action, fn)
      } catch {
        // An action this browser does not know.
      }
    }
    set('seekbackward', (d) => now.current.seekBy(-(d.seekOffset ?? 10)))
    set('seekforward', (d) => now.current.seekBy(d.seekOffset ?? 10))
    set('previoustrack', hasPrevious ? () => now.current.previous?.() : null)
    set('nexttrack', hasNext ? () => now.current.next?.() : null)
    return () => {
      ms.metadata = null
      for (const a of ['seekbackward', 'seekforward', 'previoustrack', 'nexttrack'] as const) set(a, null)
    }
  }, [active, title, artist, poster, hasPrevious, hasNext])
}

// -------------------------------------------------------------- full screen

/**
 * Full screen for the frame around the video rather than the video itself, so
 * that messages over the picture show too and it lasts from one episode to
 * the next. An iPhone allows only the video.
 */
export function useFullScreen(frame: React.RefObject<HTMLElement | null>, video: VideoEl) {
  const [on, setOn] = useState(false)
  useEffect(() => {
    const update = () => setOn(!!document.fullscreenElement && document.fullscreenElement === frame.current)
    document.addEventListener('fullscreenchange', update)
    return () => document.removeEventListener('fullscreenchange', update)
  }, [frame])
  const toggle = useCallback(() => {
    if (document.fullscreenElement) {
      void document.exitFullscreen().catch(() => {})
      return
    }
    if (frame.current?.requestFullscreen) void frame.current.requestFullscreen().catch(() => {})
    else (video as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | null)?.webkitEnterFullscreen?.()
  }, [frame, video])
  return { on, toggle }
}

// ------------------------------------------------------- keyboard shortcuts

export type PlayerKeys = {
  seekBy: (seconds: number) => void
  /** Jump to a part of the whole, from 0 to 0.9. */
  jumpTo: (part: number) => void
  fullScreen: () => void
  subtitles: () => void
  setSpeed: (n: number) => void
  next?: () => void
  help: () => void
  /** Says what a key did, over the picture. */
  say: (text: string) => void
}

const shortcuts: [string, string][] = [
  ['Space or K', 'Play or pause'],
  ['Left or J', 'Back 10 seconds'],
  ['Right or L', 'On 10 seconds'],
  ['Up and Down', 'Volume'],
  ['M', 'Sound on or off'],
  ['F', 'Full screen'],
  ['C', 'Subtitles on or off'],
  ['0 to 9', 'Jump to that tenth of the way through'],
  ['< and >', 'Slower and faster'],
  ['N', 'Next episode'],
  ['?', 'This list'],
]

// With the video itself focused the browser answers these. Doing it here as
// well would play and pause in one press.
const browserKeys = new Set([' ', 'ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'])

/** They do nothing when single-key shortcuts are switched off. The browser's own, on the video itself, still work. */
export function usePlayerKeys(video: VideoEl, keys: PlayerKeys) {
  const enabled = useShortcutsEnabled()
  const now = useRef(keys)
  now.current = keys
  useEffect(() => {
    if (!video || !enabled) return
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return
      if (document.querySelector('[role=dialog]')) return
      const at = e.target instanceof HTMLElement ? e.target : null
      if (at?.closest('input, select, textarea, [contenteditable=true], [role=slider]')) return
      if (at === video && browserKeys.has(e.key)) return
      if (e.key === ' ' && at?.closest('button, a, summary, [role=button]')) return // it presses what has the focus
      const k = now.current
      const volume = (by: number) => {
        video.muted = false
        video.volume = Math.round(Math.min(1, Math.max(0, video.volume + by)) * 100) / 100
        k.say(`Volume ${Math.round(video.volume * 100)}%`)
      }
      const speed = (by: number) => {
        const i = speeds.findIndex((s) => s >= video.playbackRate)
        const n = speeds[Math.min(speeds.length - 1, Math.max(0, (i < 0 ? speeds.length - 1 : i) + by))]
        k.setSpeed(n)
        k.say(speedName(n))
      }
      const seek = (by: number) => {
        k.seekBy(by)
        k.say(by < 0 ? 'Back 10 seconds' : 'On 10 seconds')
      }
      const held: Record<string, () => void> = {
        ArrowLeft: () => seek(-10),
        j: () => seek(-10),
        ArrowRight: () => seek(10),
        l: () => seek(10),
        ArrowUp: () => volume(0.05),
        ArrowDown: () => volume(-0.05),
      }
      const toggle = () => (video.paused ? void video.play().catch(() => {}) : video.pause())
      const once: Record<string, () => void> = {
        ' ': toggle,
        k: toggle,
        m: () => {
          video.muted = !video.muted
          k.say(video.muted ? 'Sound off' : 'Sound on')
        },
        f: k.fullScreen,
        c: k.subtitles,
        '<': () => speed(-1),
        '>': () => speed(1),
        '?': k.help,
        ...(k.next ? { n: k.next } : {}),
      }
      const key = e.key.length === 1 ? e.key.toLowerCase() : e.key
      const act = held[key] ?? (/^\d$/.test(key) ? () => k.jumpTo(Number(key) / 10) : once[key])
      if (!act) return
      e.preventDefault()
      if (e.repeat && !held[key]) return
      act()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [video, enabled])
}

export function ShortcutsDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Modal open={open} onClose={onClose} title="Keyboard shortcuts">
      <dl className="divide-y divide-line text-[13px]">
        {shortcuts.map(([keys, what]) => (
          <div key={keys} className="flex items-center justify-between gap-4 py-2">
            <dt className="text-muted">{what}</dt>
            <dd className="font-mono text-xs font-semibold whitespace-nowrap">{keys}</dd>
          </div>
        ))}
      </dl>
    </Modal>
  )
}

/** A short message over the picture. `say` shows it for a moment. */
export function useSay() {
  const [text, setText] = useState('')
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const say = useCallback((t: string) => {
    setText(t)
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setText(''), 1100)
  }, [])
  useEffect(() => () => clearTimeout(timer.current), [])
  const said = (
    <div role="status" className="pointer-events-none absolute inset-x-0 top-4 z-10 flex justify-center">
      {text && <span className="anim-fade rounded-full bg-black/70 px-4 py-1.5 text-sm font-semibold text-white">{text}</span>}
    </div>
  )
  return { say, said }
}

// ----------------------------------------------------------------- controls

function PipButton({ video }: { video: VideoEl }) {
  if (!video || !document.pictureInPictureEnabled || !('requestPictureInPicture' in video)) return null
  const toggle = () => (document.pictureInPictureElement ? document.exitPictureInPicture() : video.requestPictureInPicture()).catch(() => notify.info('Picture-in-picture is not ready yet', 'Try again once the video is playing.'))
  return (
    <IconButton label="Picture-in-picture" onClick={() => void toggle()}>
      <PictureInPicture2 />
    </IconButton>
  )
}

/** The row under the picture. `children` go before the speed chooser. */
export function PlayerBar({ video, speed, setSpeed, full, onFull, onHelp, previous, next, children }: { video: VideoEl; speed: number; setSpeed: (n: number) => void; full: boolean; onFull: () => void; onHelp: () => void; previous?: () => void; next?: () => void; children?: ReactNode }) {
  const shortcuts = useShortcutsEnabled()
  return (
    <div className="flex flex-wrap items-center gap-2">
      {previous && (
        <Button size="sm" icon={<SkipBack />} onClick={previous}>
          Previous episode
        </Button>
      )}
      {next && (
        <Button size="sm" icon={<SkipForward />} onClick={next}>
          Next episode
        </Button>
      )}
      {children}
      <span className="flex-1" />
      <label className="flex items-center gap-1.5 text-muted" title="Speed">
        <Gauge className="size-[18px]" aria-hidden />
        <span className="sr-only">Speed</span>
        <Select value={speed} onChange={(e) => setSpeed(Number(e.target.value))} className="h-9! w-24!">
          {(speeds.includes(speed) ? speeds : [...speeds, speed].sort((a, b) => a - b)).map((s) => (
            <option key={s} value={s}>
              {speedName(s)}
            </option>
          ))}
        </Select>
      </label>
      <PipButton video={video} />
      {shortcuts && (
        <IconButton label="Keyboard shortcuts" className="max-sm:hidden" onClick={onHelp}>
          <Keyboard />
        </IconButton>
      )}
      <IconButton label={full ? 'Leave full screen' : 'Full screen'} onClick={onFull}>
        {full ? <Minimize /> : <Maximize />}
      </IconButton>
    </div>
  )
}

/** Counts down to the next episode over the end of this one. */
export function NextCard({ label, seconds = 10, onPlay, onCancel }: { label: string; seconds?: number; onPlay: () => void; onCancel: () => void }) {
  const [left, setLeft] = useState(seconds)
  const play = useRef(onPlay)
  play.current = onPlay
  useEffect(() => {
    if (left <= 0) {
      play.current()
      return
    }
    const t = setTimeout(() => setLeft(left - 1), 1000)
    return () => clearTimeout(t)
  }, [left])
  return (
    <div role="group" aria-label="Next episode" className="anim-rise absolute inset-x-3 bottom-3 z-10 rounded-2xl bg-black/85 p-4 text-white sm:inset-x-auto sm:right-5 sm:bottom-16 sm:w-80">
      <p className="text-[13px] font-semibold" role="status">
        Next: {label}
      </p>
      <p className="mt-0.5 text-xs text-white/75">
        Playing in {left} {left === 1 ? 'second' : 'seconds'}
      </p>
      <div className="mt-3 flex gap-2">
        <button type="button" autoFocus onClick={onPlay} className="h-9 rounded-full bg-white px-4 text-[13px] font-semibold text-black hover:bg-white/90">
          Play now
        </button>
        <button type="button" onClick={onCancel} className="h-9 rounded-full px-4 text-[13px] font-semibold text-white hover:bg-white/15">
          Cancel
        </button>
      </div>
    </div>
  )
}
