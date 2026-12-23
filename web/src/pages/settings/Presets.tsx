import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Copy, FlaskConical, Pencil, Plus, Trash2, X } from 'lucide-react'
import { useEffect, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { fmtBytes } from '@/lib/format'
import { languages, sourceNames, stepName, type HardBlocks, type LadderStep, type Preset } from '@/lib/types'
import { Badge, Button, Card, ErrorNote, Field, IconButton, Input, Note, Panel, Select, Slider, Spinner, Textarea, Toggle, cx } from '@/ui/kit'
import { Advanced, Drawer, Modal } from '@/ui/overlay'
import { notify } from '@/ui/toast'

const blank: Preset = {
  id: 0,
  name: '',
  is_builtin: false,
  max_gb_per_hour: 3,
  min_bytes: null,
  max_bytes: null,
  audio_pref: 'original',
  preferred_language: 'en',
  upgrade_enabled: false,
  upgrade_cutoff_tier: 0,
  hard_blocks: { cam: true, ts: true, scr: true, passworded: true, fakes: true, dead: true, hardsub: true },
  tie_breakers: { size: 'smallest', codec_efficiency: true, audio_efficiency: true, health: true, trusted_groups: [], avoid_groups: [] },
  ladder: [{ resolution: 1080, source: 'webdl' }],
}

const blockNames: [keyof HardBlocks, string, string][] = [
  ['cam', 'Camera recordings', 'CAM and HDCAM, filmed in a cinema.'],
  ['ts', 'Telesyncs', 'TS and TC: cinema video with a direct audio feed.'],
  ['scr', 'Screeners', 'Leaked review copies, often watermarked.'],
  ['hardsub', 'Hardcoded subtitles', 'Subtitles burnt into the picture.'],
  ['passworded', 'Passworded archives', 'Usenet posts locked with a password.'],
  ['fakes', 'Suspected fakes', 'Impossible sizes, wrong file types, releases dated before the film is out.'],
  ['dead', 'Dead releases', 'Torrents with no seeders, incomplete or expired Usenet posts.'],
]

const audioModes = [
  ['original', 'Original language', 'Reject dubs: the original audio must be there.'],
  ['preferred_dub', 'Dubbed into my language', 'Only accept releases with audio in your language.'],
  ['fallback_original', 'My language, else original', 'Prefer your language, accept the original when there is no dub.'],
  ['multi_audio', 'Multi-audio only', 'Only accept releases carrying more than one language.'],
] as const

const GIB = 1024 ** 3

function summary(p: Preset): string {
  const parts: string[] = []
  const top = p.ladder[p.ladder.length - 1]
  if (top) parts.push(p.ladder.length === 1 ? stepName(top) : `${p.ladder.length} qualities up to ${stepName(top)}`)
  if (p.max_gb_per_hour) parts.push(`up to ${p.max_gb_per_hour} GB an hour`)
  parts.push(p.upgrade_enabled ? `upgrades until ${stepName(p.ladder[Math.min(p.upgrade_cutoff_tier, p.ladder.length - 1)])}` : 'stops at the first match')
  if (p.tie_breakers.size !== 'none') parts.push(`${p.tie_breakers.size} file wins`)
  return parts.join(' · ')
}

function LadderEditor({ value, onChange, cutoff, upgrades }: { value: LadderStep[]; onChange: (v: LadderStep[]) => void; cutoff: number; upgrades: boolean }) {
  const [res, setRes] = useState('1080')
  const [src, setSrc] = useState('webdl')
  const move = (i: number, by: number) => {
    const next = [...value]
    const [x] = next.splice(i, 1)
    next.splice(i + by, 0, x)
    onChange(next)
  }
  // Shown best first; stored worst first.
  const shown = value.map((s, i) => ({ s, i })).reverse()
  return (
    <div>
      <ul className="mb-3 flex flex-col gap-1.5">
        {shown.map(({ s, i }, row) => (
          <li key={`${s.resolution}-${s.source}-${i}`} className="flex items-center gap-2 rounded-xl border border-line bg-surface px-3 py-1.5">
            <span className="w-5 text-xs text-muted">{row + 1}</span>
            <span className="flex-1 text-[13px] font-medium">{stepName(s)}</span>
            {upgrades && i === cutoff && <Badge tone="accent">Stop here</Badge>}
            <IconButton label="Move up" disabled={i === value.length - 1} onClick={() => move(i, 1)}>
              <ArrowUp />
            </IconButton>
            <IconButton label="Move down" disabled={i === 0} onClick={() => move(i, -1)}>
              <ArrowDown />
            </IconButton>
            <IconButton label="Remove" disabled={value.length === 1} onClick={() => onChange(value.filter((_, n) => n !== i))}>
              <X />
            </IconButton>
          </li>
        ))}
      </ul>
      <div className="flex flex-wrap gap-2">
        <Select aria-label="Resolution" value={res} onChange={(e) => setRes(e.target.value)} className="h-9 w-36">
          {[2160, 1080, 720, 576, 480, 0].map((r) => (
            <option key={r} value={r}>
              {r ? `${r}p` : 'Any resolution'}
            </option>
          ))}
        </Select>
        <Select aria-label="Source" value={src} onChange={(e) => setSrc(e.target.value)} className="h-9 w-36">
          {['remux', 'bluray', 'webdl', 'webrip', 'hdtv', 'dvd', 'any'].map((s) => (
            <option key={s} value={s}>
              {sourceNames[s]}
            </option>
          ))}
        </Select>
        <Button
          size="sm"
          icon={<Plus />}
          disabled={value.some((s) => s.resolution === Number(res) && s.source === src)}
          onClick={() => onChange([...value, { resolution: Number(res), source: src }])}
        >
          Add quality
        </Button>
      </div>
    </div>
  )
}

type Verdict = { candidate: { title: string; size_bytes: number }; decision: { accepted: boolean; rejections: string[]; score: number; breakdown: { label: string; points: number }[] } }

function Tester({ preset }: { preset: Preset }) {
  const [text, setText] = useState('Film.2024.1080p.WEB-DL.DDP5.1.H.264-FLUX | 5.2\nFilm.2024.1080p.WEBRip.x265.AAC-SMALL | 1.9\nFilm.2024.1080p.BluRay.x264.DTS-BIG | 11\nFilm.2024.2160p.WEB-DL.DV.HEVC-UHD | 18\nFilm.2024.HDCAM.x264-NOPE | 1.4')
  const [runtime, setRuntime] = useState(120)
  const [out, setOut] = useState<{ ranked: Verdict[]; max_bytes: number } | null>(null)
  const run = useMutation({
    mutationFn: () =>
      api.post<{ ranked: Verdict[]; max_bytes: number }>('/presets/evaluate', {
        preset,
        runtime_minutes: runtime,
        candidates: text
          .split('\n')
          .map((l) => l.split('|'))
          .filter((p) => p[0].trim())
          .map((p) => ({ title: p[0].trim(), size_gb: Number(p[1]) || 0, seeders: 50 })),
      }),
    onSuccess: setOut,
    onError: (e) => notify.error(errorMessage(e)),
  })
  return (
    <div className="flex flex-col gap-3">
      <p className="text-[13px] text-muted">Paste release names, one per line, with an optional size in GB after a bar. Marrow shows what this preset would do with each.</p>
      <Textarea value={text} onChange={(e) => setText(e.target.value)} rows={6} spellCheck={false} />
      <div className="flex items-end gap-3">
        <Field label="Runtime (minutes)" className="w-40">
          <Input type="number" min={1} value={runtime} onChange={(e) => setRuntime(Number(e.target.value))} />
        </Field>
        <Button icon={<FlaskConical />} loading={run.isPending} onClick={() => run.mutate()}>
          Try it
        </Button>
      </div>
      {out && (
        <ul className="flex flex-col gap-1.5">
          {out.max_bytes > 0 && <li className="text-xs text-muted">Size cap for this runtime: {fmtBytes(out.max_bytes)}</li>}
          {out.ranked.map((r, i) => (
            <li key={r.candidate.title + i} className="rounded-xl border border-line px-3 py-2">
              <div className="flex items-center gap-2">
                <Badge tone={r.decision.accepted ? (i === 0 ? 'good' : 'accent') : 'bad'}>{r.decision.accepted ? (i === 0 ? 'Would grab' : 'Acceptable') : 'Rejected'}</Badge>
                <span className="min-w-0 flex-1 truncate font-mono text-xs">{r.candidate.title}</span>
                {r.decision.accepted && <span className="text-xs text-muted">{r.decision.score} pts</span>}
              </div>
              <p className="mt-1 text-xs text-muted">{r.decision.accepted ? r.decision.breakdown.map((b) => `${b.label} +${b.points}`).join(' · ') : r.decision.rejections.join(' · ')}</p>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function Editor({ initial, onClose }: { initial: Preset | null; onClose: () => void }) {
  const qc = useQueryClient()
  const [p, setP] = useState<Preset>(blank)
  const [error, setError] = useState<string | null>(null)
  const [minGB, setMinGB] = useState('')
  const [maxGB, setMaxGB] = useState('')
  useEffect(() => {
    if (!initial) return
    setP(initial)
    setMinGB(initial.min_bytes ? String(+(initial.min_bytes / GIB).toFixed(2)) : '')
    setMaxGB(initial.max_bytes ? String(+(initial.max_bytes / GIB).toFixed(2)) : '')
    setError(null)
  }, [initial])
  const body = (): Preset => ({ ...p, min_bytes: minGB ? Math.round(Number(minGB) * GIB) : null, max_bytes: maxGB ? Math.round(Number(maxGB) * GIB) : null, upgrade_cutoff_tier: Math.min(p.upgrade_cutoff_tier, p.ladder.length - 1) })
  const save = useMutation({
    mutationFn: () => (p.id ? api.put(`/presets/${p.id}`, body()) : api.post('/presets', body())),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['presets'] })
      void qc.invalidateQueries({ queryKey: ['library-options'] })
      notify.success('Preset saved')
      onClose()
    },
    onError: (e) => setError(errorMessage(e)),
  })
  const tb = p.tie_breakers
  const setTB = (patch: Partial<Preset['tie_breakers']>) => setP({ ...p, tie_breakers: { ...tb, ...patch } })
  const groups = (s: string) => s.split(/[\s,]+/).filter(Boolean)
  const twoHours = p.max_gb_per_hour ? p.max_gb_per_hour * 2 : 0

  return (
    <Drawer
      open={!!initial}
      onClose={onClose}
      title={p.id ? `Edit ${initial?.name ?? 'preset'}` : 'New preset'}
      footer={
        <>
          <Button variant="quiet" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
            Save preset
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-5">
        <Field label="Name">
          <Input value={p.name} onChange={(e) => setP({ ...p, name: e.target.value })} data-autofocus />
        </Field>

        <div>
          <p className="mb-1.5 text-[13px] font-medium">Qualities, best first</p>
          <LadderEditor value={p.ladder} onChange={(ladder) => setP({ ...p, ladder })} cutoff={Math.min(p.upgrade_cutoff_tier, p.ladder.length - 1)} upgrades={p.upgrade_enabled} />
        </div>

        <div>
          <div className="mb-1.5 flex items-baseline justify-between">
            <p className="text-[13px] font-medium">Size limit</p>
            <p className="text-[13px] text-muted">{p.max_gb_per_hour ? `${p.max_gb_per_hour} GB per hour` : 'No limit'}</p>
          </div>
          <Slider label="Maximum gigabytes per hour of runtime" value={p.max_gb_per_hour ?? 0} min={0} max={40} step={0.5} onChange={(n) => setP({ ...p, max_gb_per_hour: n || null })} />
          <p className="mt-1 text-[13px] text-muted">{twoHours ? `A two hour film can be up to ${twoHours} GB; a 45 minute episode up to ${+(p.max_gb_per_hour! * 0.75).toFixed(2)} GB.` : 'Slide right to cap file size by runtime, which keeps long films and short episodes in proportion.'}</p>
        </div>

        <Toggle checked={p.upgrade_enabled} onChange={(on) => setP({ ...p, upgrade_enabled: on })} label="Keep upgrading" description="Replace a file when a better quality on the list turns up. Off means the first acceptable release is kept." />
        <Toggle
          checked={!!tb.smaller_replaces}
          onChange={(on) => setTB({ smaller_replaces: on })}
          label="Replace with a smaller copy"
          description="A copy of the same quality that is at least a fifth smaller takes the file's place. Marrow looks for one by itself, about once a week for each title, and whenever you search a title for an upgrade. The old file goes to the trash."
        />
        {p.upgrade_enabled && p.ladder.length > 1 && (
          <Field label="Stop upgrading at">
            <Select value={Math.min(p.upgrade_cutoff_tier, p.ladder.length - 1)} onChange={(e) => setP({ ...p, upgrade_cutoff_tier: Number(e.target.value) })}>
              {p.ladder
                .map((s, i) => ({ s, i }))
                .reverse()
                .map(({ s, i }) => (
                  <option key={i} value={i}>
                    {stepName(s)}
                  </option>
                ))}
            </Select>
          </Field>
        )}

        <Field label="Audio" hint={audioModes.find((m) => m[0] === p.audio_pref)?.[2]}>
          <Select value={p.audio_pref} onChange={(e) => setP({ ...p, audio_pref: e.target.value as Preset['audio_pref'] })}>
            {audioModes.map(([v, label]) => (
              <option key={v} value={v}>
                {label}
              </option>
            ))}
          </Select>
        </Field>
        {p.audio_pref !== 'original' && p.audio_pref !== 'multi_audio' && (
          <Field label="My language">
            <Select value={p.preferred_language} onChange={(e) => setP({ ...p, preferred_language: e.target.value })}>
              {languages.map(([code, name]) => (
                <option key={code} value={code}>
                  {name}
                </option>
              ))}
            </Select>
          </Field>
        )}

        <Field label="When several releases qualify">
          <Select value={tb.size} onChange={(e) => setTB({ size: e.target.value as Preset['tie_breakers']['size'] })}>
            <option value="smallest">Prefer the smallest file</option>
            <option value="largest">Prefer the largest file</option>
            <option value="none">Size does not matter</option>
          </Select>
        </Field>

        <Advanced label="Advanced: blocks, tie-breakers and flat limits">
          <div className="flex flex-col gap-5">
            <div className="flex flex-col gap-3">
              <p className="text-[13px] font-medium">Always reject</p>
              {blockNames.map(([key, label, desc]) => (
                <Toggle key={key} checked={p.hard_blocks[key]} onChange={(on) => setP({ ...p, hard_blocks: { ...p.hard_blocks, [key]: on } })} label={label} description={desc} />
              ))}
            </div>
            <div className="flex flex-col gap-3">
              <p className="text-[13px] font-medium">Tie-breakers</p>
              <Toggle checked={tb.codec_efficiency} onChange={(on) => setTB({ codec_efficiency: on })} label="Favour efficient video" description="AV1 and HEVC over H.264." />
              <Toggle checked={tb.audio_efficiency} onChange={(on) => setTB({ audio_efficiency: on })} label="Favour efficient audio" description="Opus, AAC and Dolby Digital Plus over lossless tracks." />
              <Toggle checked={tb.health} onChange={(on) => setTB({ health: on })} label="Favour healthy releases" description="More seeders, or fresher and complete Usenet posts." />
            </div>
            <Field label="Trusted release groups" hint="Comma separated. These rank higher.">
              <Input value={tb.trusted_groups.join(', ')} onChange={(e) => setTB({ trusted_groups: groups(e.target.value) })} placeholder="FLUX, NTb" />
            </Field>
            <Field label="Groups to avoid" hint="Comma separated. These are always rejected.">
              <Input value={tb.avoid_groups.join(', ')} onChange={(e) => setTB({ avoid_groups: groups(e.target.value) })} />
            </Field>
            <div className="grid grid-cols-2 gap-3">
              <Field label="Minimum size (GB)" hint="Flat, whatever the runtime.">
                <Input type="number" min={0} step={0.1} value={minGB} onChange={(e) => setMinGB(e.target.value)} placeholder="None" />
              </Field>
              <Field label="Maximum size (GB)" hint="Applies with the hourly cap.">
                <Input type="number" min={0} step={0.1} value={maxGB} onChange={(e) => setMaxGB(e.target.value)} placeholder="None" />
              </Field>
            </div>
          </div>
        </Advanced>
        <Advanced label="Try this preset">
          <Tester preset={body()} />
        </Advanced>
        <ErrorNote>{error}</ErrorNote>
      </div>
    </Drawer>
  )
}

export function Presets() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['presets'], queryFn: () => api.get<Preset[]>('/presets') })
  const [editing, setEditing] = useState<Preset | null>(null)
  const [deleting, setDeleting] = useState<Preset | null>(null)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['presets'] })
    void qc.invalidateQueries({ queryKey: ['library-options'] })
  }
  const clone = useMutation({ mutationFn: (p: Preset) => api.post<Preset>(`/presets/${p.id}/clone`, {}), onSuccess: (p) => (refresh(), setEditing(p)), onError: (e) => notify.error(errorMessage(e)) })
  const remove = useMutation({ mutationFn: (p: Preset) => api.del(`/presets/${p.id}`), onSuccess: () => (refresh(), setDeleting(null)), onError: (e) => notify.error(errorMessage(e)) })

  if (q.isLoading) return <Spinner />
  if (q.error) return <ErrorNote>{errorMessage(q.error)}</ErrorNote>
  return (
    <div>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <p className="max-w-xl text-[13px] text-muted">A preset decides which releases are good enough and which one wins. Pick one when you add a title; change it any time.</p>
        <Button variant="primary" size="sm" icon={<Plus />} onClick={() => setEditing({ ...blank })}>
          New preset
        </Button>
      </div>
      <div className="grid gap-3 lg:grid-cols-2">
        {q.data?.map((p, i) => (
          <Card key={p.id} className={cx('flex flex-col gap-3 p-4', i === 0 && 'lg:col-span-2')}>
            <div className="flex items-start gap-3">
              <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 text-[15px] font-semibold">
                  {p.name}
                  {p.is_builtin && <Badge>Built in</Badge>}
                </p>
                <p className="mt-1 text-[13px] text-muted">{summary(p)}</p>
              </div>
              <div className="flex shrink-0 items-center gap-0.5">
                <IconButton label={`Edit ${p.name}`} onClick={() => setEditing(p)}>
                  <Pencil />
                </IconButton>
                <IconButton label={`Duplicate ${p.name}`} onClick={() => clone.mutate(p)}>
                  <Copy />
                </IconButton>
                <IconButton label={`Delete ${p.name}`} onClick={() => setDeleting(p)}>
                  <Trash2 />
                </IconButton>
              </div>
            </div>
            <div className="flex flex-wrap gap-1.5">
              {[...p.ladder].reverse().map((s, n) => (
                <Badge key={n} tone={n === 0 ? 'accent' : 'neutral'}>
                  {stepName(s)}
                </Badge>
              ))}
            </div>
          </Card>
        ))}
      </div>
      <Panel className="mt-4 p-4">
        <Note>Built-in presets can be edited like any other. Duplicate one first if you would rather keep the original.</Note>
      </Panel>
      <Editor initial={editing} onClose={() => setEditing(null)} />
      <Modal
        open={!!deleting}
        onClose={() => setDeleting(null)}
        title={`Delete ${deleting?.name ?? ''}?`}
        footer={
          <>
            <Button variant="quiet" onClick={() => setDeleting(null)}>
              Keep it
            </Button>
            <Button variant="danger" loading={remove.isPending} onClick={() => deleting && remove.mutate(deleting)}>
              Delete
            </Button>
          </>
        }
      >
        <p className="text-sm text-muted">A preset still used by a title or a list cannot be deleted until those are moved to another.</p>
      </Modal>
    </div>
  )
}
