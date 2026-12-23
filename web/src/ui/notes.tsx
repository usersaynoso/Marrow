import { Fragment, type ReactNode } from 'react'

// Release notes are written in a little Markdown: headings, bullet lists,
// bold, code and links. This shows exactly that much, as ordinary elements.
// The text comes from GitHub, so nothing in it is ever treated as HTML.

const inlineRe = /\*\*([^*]+)\*\*|`([^`]+)`|\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g

function inline(text: string): ReactNode[] {
  const out: ReactNode[] = []
  let last = 0
  let n = 0
  for (const m of text.matchAll(inlineRe)) {
    if (m.index > last) out.push(text.slice(last, m.index))
    if (m[1] !== undefined) out.push(<strong key={n++}>{m[1]}</strong>)
    else if (m[2] !== undefined)
      out.push(
        <code key={n++} className="rounded bg-raised px-1 py-0.5 font-mono text-[0.92em]">
          {m[2]}
        </code>,
      )
    else
      out.push(
        <a key={n++} href={m[4]} target="_blank" rel="noreferrer" className="text-accent hover:underline">
          {m[3]}
        </a>,
      )
    last = m.index + m[0].length
  }
  if (last < text.length) out.push(text.slice(last))
  return out
}

type Block = { kind: 'h'; text: string } | { kind: 'ul'; items: string[] } | { kind: 'p'; text: string }

function blocks(body: string): Block[] {
  const out: Block[] = []
  let para: string[] = []
  const flush = () => {
    if (para.length) out.push({ kind: 'p', text: para.join(' ') })
    para = []
  }
  for (const raw of body.split('\n')) {
    const line = raw.trim()
    const heading = /^#{1,6}\s+(.*)$/.exec(line)
    const bullet = /^[-*+]\s+(.*)$/.exec(line)
    const last = out[out.length - 1]
    if (!line) flush()
    else if (heading) {
      flush()
      out.push({ kind: 'h', text: heading[1] })
    } else if (bullet) {
      flush()
      if (last?.kind === 'ul') last.items.push(bullet[1])
      else out.push({ kind: 'ul', items: [bullet[1]] })
    } else if (last?.kind === 'ul' && !para.length && /^\s+\S/.test(raw)) {
      // An indented line carries on the bullet above it.
      last.items[last.items.length - 1] += ' ' + line
    } else para.push(line)
  }
  flush()
  return out
}

export function Notes({ body }: { body: string }) {
  return (
    <div className="space-y-2.5 text-sm">
      {blocks(body).map((b, i) => (
        <Fragment key={i}>
          {b.kind === 'h' ? (
            <h4 className="pt-1.5 text-[13px] font-semibold">{inline(b.text)}</h4>
          ) : b.kind === 'ul' ? (
            <ul className="list-disc space-y-1.5 pl-5 text-muted marker:text-muted">
              {b.items.map((item, j) => (
                <li key={j}>{inline(item)}</li>
              ))}
            </ul>
          ) : (
            <p className="text-muted">{inline(b.text)}</p>
          )}
        </Fragment>
      ))}
    </div>
  )
}
