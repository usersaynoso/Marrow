// Marrow's UI kit. Each control has two faces: Liquid Glass (WebGL2) and a
// flat CSS one, picked by the theme's `flat` flag (Reduced Glass, or no
// WebGL2). The Liquid Glass files in components/liquid-glass are vendored
// verbatim and only ever customised through props and class names.
//
// Placement rule: glass is for floating navigation, primary actions, modals,
// drawers, switches, sliders and active pills. Tables, candidate lists and
// logs stay crisp (see .crisp and table.data in index.css).

import { Loader2 } from 'lucide-react'
import {
  cloneElement,
  isValidElement,
  useEffect,
  useId,
  useState,
  type ButtonHTMLAttributes,
  type HTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from 'react'
import { Link } from 'react-router'

import { GlassButton, GlassCard, GlassTabs } from '@/components/liquid-glass'
import { RangeSlider } from '@/components/liquid-glass/controls/RangeSlider'
import { Switch } from '@/components/liquid-glass/controls/Switch'
import { useTheme } from '@/lib/theme'
import { PageTitle } from './title'

export const cx = (...parts: (string | false | null | undefined)[]) => parts.filter(Boolean).join(' ')

const ACCENT = { light: '#1f7ae0', dark: '#58a8ff' }

// ------------------------------------------------------------------ Button

type Variant = 'primary' | 'glass' | 'quiet' | 'danger'
type Size = 'sm' | 'md' | 'lg'

export type ButtonProps = {
  variant?: Variant
  size?: Size
  icon?: ReactNode
  iconPosition?: 'start' | 'end'
  loading?: boolean
  /** Renders a router link that looks like the button. */
  to?: string
} & Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'children'> & { children?: ReactNode }

const flatSize: Record<Size, string> = {
  sm: 'h-8 px-3.5 text-[13px] gap-1.5 [&_svg]:size-3.5',
  md: 'h-10 px-4.5 text-sm gap-2 [&_svg]:size-4',
  lg: 'h-12 px-6 text-[15px] gap-2 [&_svg]:size-[18px]',
}

const flatVariant: Record<Variant, string> = {
  primary: 'bg-accent text-accent-ink hover:brightness-110',
  glass: 'bg-surface text-ink border border-line hover:bg-raised',
  quiet: 'text-ink hover:bg-ink/8',
  danger: 'text-bad hover:bg-bad/10',
}

const base = 'inline-flex shrink-0 items-center justify-center rounded-full font-medium whitespace-nowrap transition-[filter,background-color] select-none disabled:pointer-events-none disabled:opacity-50'

/** True once `on` has stayed true for a while. */
function useSlow(on: boolean, ms = 600) {
  const [slow, setSlow] = useState(false)
  useEffect(() => {
    if (!on) {
      setSlow(false)
      return
    }
    const t = setTimeout(() => setSlow(true), ms)
    return () => clearTimeout(t)
  }, [on, ms])
  return slow
}

export function Button({ variant = 'glass', size = 'md', icon, iconPosition = 'start', loading, to, className, children, disabled, ...rest }: ButtonProps) {
  const { flat } = useTheme()
  // A quick save finishes before a spinner means anything: it only shows for a slow one.
  const slow = useSlow(!!loading)
  const shownIcon = slow ? <Loader2 className="animate-spin" /> : icon
  const inner = (
    <>
      {iconPosition === 'start' && shownIcon}
      {children}
      {iconPosition === 'end' && shownIcon}
    </>
  )
  // Quiet and danger actions never take glass: it is kept for what matters.
  const useGlass = !flat && (variant === 'primary' || variant === 'glass')
  if (!useGlass) {
    const cls = cx(base, flatSize[size], flatVariant[variant], className)
    if (to) {
      return (
        <Link to={to} className={cls} aria-label={rest['aria-label']}>
          {inner}
        </Link>
      )
    }
    return (
      <button type="button" className={cls} disabled={disabled || loading} {...rest}>
        {inner}
      </button>
    )
  }
  const tinted = variant === 'primary'
  if (to) {
    return (
      <GlassButton asChild size={size} material={tinted ? 'tinted' : 'clear'} className={cx(tinted && 'bg-accent text-accent-ink', className)}>
        <Link to={to} aria-label={rest['aria-label']}>
          {inner}
        </Link>
      </GlassButton>
    )
  }
  return (
    <GlassButton
      type="button"
      size={size}
      material={tinted ? 'tinted' : 'clear'}
      icon={shownIcon}
      iconPosition={iconPosition}
      disabled={disabled || loading}
      className={cx(tinted && 'bg-accent text-accent-ink', className)}
      {...(rest as object)}
    >
      {children}
    </GlassButton>
  )
}

/** A square icon-only button. Always needs an accessible label. */
export function IconButton({ label, children, className, ...rest }: { label: string; children: ReactNode } & ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      className={cx('inline-flex size-9 shrink-0 items-center justify-center rounded-full text-muted transition-colors hover:bg-ink/8 hover:text-ink disabled:opacity-40 [&_svg]:size-[18px]', className)}
      {...rest}
    >
      {children}
    </button>
  )
}

// -------------------------------------------------------------------- Card

/** A floating glass surface (nav, sheets, hero panels). Flat mode: a plain card. */
export function Card({ className, children, live, ...rest }: { live?: boolean } & HTMLAttributes<HTMLDivElement>) {
  const { flat } = useTheme()
  if (flat) {
    return (
      <div className={cx('rounded-3xl border border-line bg-surface shadow-[0_1px_2px_rgb(0_0_0/0.04),0_8px_24px_rgb(0_0_0/0.06)]', className)} {...rest}>
        {children}
      </div>
    )
  }
  return (
    <GlassCard live={live} className={cx('rounded-3xl', className)} {...rest}>
      {children}
    </GlassCard>
  )
}

/** A crisp, non-glass panel for dense content: tables, lists, logs, forms. */
export function Panel({ className, children, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={cx('crisp', className)} {...rest}>
      {children}
    </div>
  )
}

// -------------------------------------------------------------------- Tabs

export type TabOption<T extends string> = { value: T; label: ReactNode; icon?: ReactNode }

export function Tabs<T extends string>({ options, value, onChange, label, size = 'md', className }: { options: readonly TabOption<T>[]; value: T; onChange: (v: T) => void; label: string; size?: Size; className?: string }) {
  const { flat } = useTheme()
  if (!flat) {
    return <GlassTabs aria-label={label} options={options} value={value} onValueChange={onChange} size={size} className={className} />
  }
  return (
    <div role="radiogroup" aria-label={label} className={cx('inline-flex rounded-full border border-line bg-raised p-1', className)}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={o.value === value}
          onClick={() => onChange(o.value)}
          className={cx(
            'inline-flex items-center gap-1.5 rounded-full px-3.5 font-medium transition-colors [&_svg]:size-4',
            size === 'sm' ? 'h-7 text-xs' : size === 'lg' ? 'h-10 text-sm' : 'h-8 text-[13px]',
            o.value === value ? 'bg-surface text-ink shadow-sm' : 'text-muted hover:text-ink',
          )}
        >
          {o.icon}
          {o.label}
        </button>
      ))}
    </div>
  )
}

// ------------------------------------------------------------------ Toggle

export function Toggle({ checked, onChange, label, description, disabled }: { checked: boolean; onChange: (on: boolean) => void; label: string; description?: string; disabled?: boolean }) {
  const { flat, resolved } = useTheme()
  const id = useId()
  if (!flat) {
    return <Switch label={label} description={description} checked={checked} onChange={onChange} disabled={disabled} theme={resolved} color={ACCENT[resolved]} labelSide="left" />
  }
  return (
    <div className="flex items-center justify-between gap-4">
      <label htmlFor={id} className="min-w-0">
        <span className="block text-sm font-medium">{label}</span>
        {description && <span className="block text-[13px] text-muted">{description}</span>}
      </label>
      <button
        id={id}
        type="button"
        role="switch"
        aria-checked={checked}
        disabled={disabled}
        onClick={() => onChange(!checked)}
        className={cx('relative h-7 w-12 shrink-0 rounded-full transition-colors disabled:opacity-50', checked ? 'bg-accent' : 'bg-ink/20')}
      >
        <span className={cx('absolute top-0.5 left-0.5 size-6 rounded-full bg-white shadow transition-transform', checked && 'translate-x-5')} />
      </button>
    </div>
  )
}

// ------------------------------------------------------------------ Slider

export function Slider({ value, onChange, min = 0, max = 100, step = 1, label }: { value: number; onChange: (v: number) => void; min?: number; max?: number; step?: number; label: string }) {
  const { flat, resolved } = useTheme()
  if (!flat) {
    return <RangeSlider label={label} value={value} onChange={onChange} min={min} max={max} step={step} theme={resolved} color={ACCENT[resolved]} startIcon="none" endIcon="none" showValue={false} size="sm" />
  }
  return <input type="range" aria-label={label} value={value} min={min} max={max} step={step} onChange={(e) => onChange(Number(e.target.value))} className="w-full accent-(--accent)" />
}

// ------------------------------------------------------------------- Forms
// Form fields are deliberately plain: dense forms read better without glass.

export function Field({ label, hint, error, children, className }: { label: string; hint?: ReactNode; error?: string | null; children: ReactNode; className?: string }) {
  // The hint or error describes the control instead of being part of its
  // name, so a screen reader says "Password" and then the advice.
  const noteId = useId()
  const note = error || hint
  const control = note && isValidElement<{ 'aria-describedby'?: string; 'aria-invalid'?: boolean }>(children) ? cloneElement(children, { 'aria-describedby': noteId, ...(error ? { 'aria-invalid': true } : {}) }) : children
  return (
    <div className={cx('block', className)}>
      <label className="block">
        <span className="mb-1.5 block text-[13px] font-medium">{label}</span>
        {control}
      </label>
      {note && (
        <span id={noteId} className={cx('mt-1 block text-[13px]', error ? 'text-bad' : 'text-muted')}>
          {note}
        </span>
      )}
    </div>
  )
}

const control = 'w-full rounded-xl border border-line bg-surface px-3 text-sm text-ink placeholder:text-muted/70 transition-shadow focus:border-accent focus:ring-3 focus:ring-accent/20 focus:outline-none disabled:opacity-60'

export function Input({ className, ...rest }: InputHTMLAttributes<HTMLInputElement>) {
  return <input className={cx(control, 'h-10', className)} {...rest} />
}

export function Select({ className, children, ...rest }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select className={cx(control, 'h-10 pr-8', className)} {...rest}>
      {children}
    </select>
  )
}

export function Textarea({ className, ...rest }: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea className={cx(control, 'min-h-24 py-2 font-mono text-[13px]', className)} {...rest} />
}

export function Checkbox({ checked, onChange, label, disabled }: { checked: boolean; onChange: (on: boolean) => void; label: ReactNode; disabled?: boolean }) {
  return (
    <label className="inline-flex cursor-pointer items-center gap-2 text-sm">
      <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} className="size-4 rounded accent-(--accent)" />
      {label}
    </label>
  )
}

// ------------------------------------------------------------- Small parts

type Tone = 'neutral' | 'good' | 'warn' | 'bad' | 'accent'
const tones: Record<Tone, string> = {
  neutral: 'bg-ink/8 text-muted',
  good: 'bg-good/12 text-good',
  warn: 'bg-warn/14 text-warn',
  bad: 'bg-bad/12 text-bad',
  accent: 'bg-accent/14 text-accent',
}

export function Badge({ tone = 'neutral', children, className }: { tone?: Tone; children: ReactNode; className?: string }) {
  return <span className={cx('inline-flex h-5.5 items-center gap-1 rounded-full px-2 text-[11.5px] font-semibold whitespace-nowrap [&_svg]:size-3', tones[tone], className)}>{children}</span>
}

/** A filter pill. The active one takes glass; the rest stay quiet. */
export function Pill({ active, onClick, children, disabled }: { active: boolean; onClick: () => void; children: ReactNode; disabled?: boolean }) {
  if (active) {
    return (
      <Button variant="primary" size="sm" onClick={onClick} aria-pressed>
        {children}
      </Button>
    )
  }
  return (
    <button type="button" aria-pressed={false} disabled={disabled} onClick={onClick} className="inline-flex h-8 items-center gap-1.5 rounded-full border border-line px-3.5 text-[13px] font-medium text-muted transition-colors enabled:hover:text-ink disabled:opacity-50">
      {children}
    </button>
  )
}

export function Spinner({ className }: { className?: string }) {
  return <Loader2 role="status" aria-label="Loading" className={cx('size-5 animate-spin text-muted', className)} />
}

export function Empty({ icon, title, children, action }: { icon?: ReactNode; title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-3 px-6 py-16 text-center">
      {icon && <div className="text-muted [&_svg]:size-8">{icon}</div>}
      <p className="text-base font-semibold">{title}</p>
      {children && <p className="max-w-md text-sm text-muted">{children}</p>}
      {action}
    </div>
  )
}

/** The heading of a page. It names the browser tab too; `tab` gives the tab a different name. */
export function PageHeader({ title, subtitle, actions, tab }: { title: string; subtitle?: ReactNode; actions?: ReactNode; tab?: string }) {
  return (
    <header className="mb-6 flex flex-wrap items-end justify-between gap-4">
      <PageTitle title={tab ?? title} />
      <div className="min-w-0">
        <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
        {subtitle && <p className="mt-1 text-sm text-muted">{subtitle}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2.5">{actions}</div>}
    </header>
  )
}

export function Section({ title, description, children, actions }: { title: string; description?: ReactNode; children: ReactNode; actions?: ReactNode }) {
  return (
    <section className="mb-8">
      <div className="mb-3 flex flex-wrap items-end justify-between gap-3">
        <div>
          <h2 className="text-[15px] font-semibold">{title}</h2>
          {description && <p className="mt-0.5 text-[13px] text-muted">{description}</p>}
        </div>
        {actions}
      </div>
      {children}
    </section>
  )
}

export function ErrorNote({ children }: { children: ReactNode }) {
  if (!children) return null
  return (
    <p role="alert" className="rounded-xl bg-bad/10 px-3 py-2 text-[13px] text-bad">
      {children}
    </p>
  )
}

export function Note({ tone = 'neutral', children }: { tone?: Tone; children: ReactNode }) {
  return <p className={cx('rounded-xl px-3 py-2 text-[13px]', tones[tone])}>{children}</p>
}
