import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, XCircle } from 'lucide-react'
import { useEffect, useState } from 'react'

import { api, errorMessage } from '@/lib/api'
import { Button, ErrorNote, Field, Input, Note, Panel, Section, Select, Spinner } from '@/ui/kit'
import { notify } from '@/ui/toast'

type Settings = { tmdb_api_key: string; tvdb_api_key: string; language: string; region: string; configured: boolean; attribution: string }

const locales: [string, string][] = [
  ['en-GB', 'English (UK)'], ['en-US', 'English (US)'], ['fr-FR', 'French'], ['de-DE', 'German'], ['es-ES', 'Spanish'], ['it-IT', 'Italian'],
  ['pt-BR', 'Portuguese (Brazil)'], ['nl-NL', 'Dutch'], ['pl-PL', 'Polish'], ['sv-SE', 'Swedish'], ['ja-JP', 'Japanese'], ['ko-KR', 'Korean'],
]
const regions: [string, string][] = [
  ['GB', 'United Kingdom'], ['US', 'United States'], ['IE', 'Ireland'], ['CA', 'Canada'], ['AU', 'Australia'], ['NZ', 'New Zealand'], ['FR', 'France'],
  ['DE', 'Germany'], ['ES', 'Spain'], ['IT', 'Italy'], ['NL', 'Netherlands'], ['SE', 'Sweden'], ['BR', 'Brazil'], ['JP', 'Japan'], ['KR', 'South Korea'],
]

export function Metadata() {
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['settings', 'metadata'], queryFn: () => api.get<Settings>('/settings/metadata') })
  const [v, setV] = useState<Settings | null>(null)
  const [result, setResult] = useState<Record<string, string> | null>(null)
  useEffect(() => {
    if (q.data) setV(q.data)
  }, [q.data])
  const save = useMutation({
    mutationFn: () => api.put<Settings>('/settings/metadata', v),
    onSuccess: (d) => {
      qc.setQueryData(['settings', 'metadata'], d)
      void qc.invalidateQueries({ queryKey: ['discover'] })
      void qc.invalidateQueries({ queryKey: ['library-options'] })
      notify.success('Metadata settings saved')
      test.mutate()
    },
    onError: (e) => notify.error(errorMessage(e)),
  })
  const test = useMutation({ mutationFn: () => api.post<Record<string, string>>('/settings/metadata/test'), onSuccess: setResult, onError: (e) => notify.error(errorMessage(e)) })

  if (!v) return q.error ? <ErrorNote>{errorMessage(q.error)}</ErrorNote> : <Spinner />
  const line = (name: string, value: string | undefined) =>
    value && value !== 'not set' ? (
      <p className={`flex items-center gap-2 text-[13px] ${value === 'ok' ? 'text-good' : 'text-bad'}`}>
        {value === 'ok' ? <CheckCircle2 className="size-4" /> : <XCircle className="size-4" />}
        {name}: {value === 'ok' ? 'working' : value}
      </p>
    ) : null

  return (
    <div className="max-w-2xl">
      <Section title="Your keys" description="Marrow looks up films and series with your own API keys. Both services are free for personal use.">
        <Panel className="flex flex-col gap-4 p-5">
          {!v.configured && <Note tone="accent">Start here: nothing can be searched or added until a TMDB key is saved.</Note>}
          <Field
            label="TMDB API key"
            hint={
              <>
                Create an account at themoviedb.org, then copy either the API key or the read access token from Settings, API.
              </>
            }
          >
            <Input type="password" autoComplete="off" value={v.tmdb_api_key} onChange={(e) => setV({ ...v, tmdb_api_key: e.target.value })} placeholder="Paste your key" />
          </Field>
          <Field label="TVDB API key (optional)" hint="Only needed for accurate DVD and absolute episode ordering. Without it Marrow uses TMDB's own orderings where they exist.">
            <Input type="password" autoComplete="off" value={v.tvdb_api_key} onChange={(e) => setV({ ...v, tvdb_api_key: e.target.value })} placeholder="Paste your key" />
          </Field>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Language" hint="For titles and descriptions.">
              <Select value={v.language} onChange={(e) => setV({ ...v, language: e.target.value })}>
                {locales.map(([code, name]) => (
                  <option key={code} value={code}>
                    {name}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="Region" hint="For release dates.">
              <Select value={v.region} onChange={(e) => setV({ ...v, region: e.target.value })}>
                {regions.map(([code, name]) => (
                  <option key={code} value={code}>
                    {name}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
          {result && (
            <div className="flex flex-col gap-1">
              {line('TMDB', result.tmdb)}
              {line('TVDB', result.tvdb)}
            </div>
          )}
          <div className="flex gap-2.5">
            <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
              Save and test
            </Button>
            {v.configured && (
              <Button loading={test.isPending} onClick={() => test.mutate()}>
                Test keys
              </Button>
            )}
          </div>
        </Panel>
      </Section>
      <p className="text-xs text-muted">{v.attribution}</p>
    </div>
  )
}
