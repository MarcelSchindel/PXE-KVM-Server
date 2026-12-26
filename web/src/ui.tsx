import { type ReactNode, useEffect, useRef, useState } from 'react'
import { type Toast, toasts } from './api'

export function Dialog({ title, onClose, children, wide }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { const d = ref.current!; d.showModal(); return () => d.close() }, [])
  return <dialog ref={ref} className={wide ? 'wide' : ''} onCancel={e => { e.preventDefault(); onClose() }} onKeyDown={e => e.stopPropagation()} aria-label={title}>
    <h2>{title}</h2>{children}
  </dialog>
}

export function Confirm({ title, text, action, onOk, onClose }: { title: string; text: string; action: string; onOk: () => void; onClose: () => void }) {
  return <Dialog title={title} onClose={onClose}><p>{text}</p>
    <footer><button onClick={onClose}>Abbrechen</button><button className="danger solid" onClick={() => { onOk(); onClose() }}>{action}</button></footer>
  </Dialog>
}

export function Menu({ label, children, disabled, title }: { label: string; children: ReactNode; disabled?: boolean; title?: string }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const out = (e: Event) => { if (!ref.current?.contains(e.target as Node)) setOpen(false) }
    const esc = (e: KeyboardEvent) => { if (e.key === 'Escape') { setOpen(false); ref.current?.querySelector('button')?.focus() } }
    document.addEventListener('pointerdown', out, true); document.addEventListener('keydown', esc)
    return () => { document.removeEventListener('pointerdown', out, true); document.removeEventListener('keydown', esc) }
  }, [open])
  return <div className="menu" ref={ref}>
    <button aria-expanded={open} disabled={disabled} title={title} onClick={() => setOpen(!open)}>{label}<svg width="9" height="6" aria-hidden><path d="M1 1l3.5 3.5L8 1" fill="none" stroke="currentColor" strokeWidth="1.5" /></svg></button>
    {open && <div className="pop" onClick={e => { if ((e.target as HTMLElement).closest('button')) setOpen(false) }}>{children}</div>}
  </div>
}

export function Toasts() {
  const [list, setList] = useState<Toast[]>([])
  useEffect(() => {
    const on = (e: Event) => {
      const t = (e as CustomEvent<Toast>).detail
      setList(l => [...l.slice(-3), t])
      setTimeout(() => setList(l => l.filter(x => x.id !== t.id)), t.bad ? 9000 : 3500)
    }
    toasts.addEventListener('toast', on)
    return () => toasts.removeEventListener('toast', on)
  }, [])
  return <div className="toasts" role="status">{list.map(t => <div key={t.id} className={t.bad ? 'bad' : ''}>{t.text}</div>)}</div>
}

/** Farbpunkt wie die Buchsen am PC: Grün läuft, Violett arbeitet, Grau aus. */
export function Dot({ kind }: { kind: 'on' | 'off' | 'work' | 'bad' }) { return <i className={'dot ' + kind} aria-hidden /> }

export function navigate(to: string) {
  history.pushState(null, '', to)
  window.dispatchEvent(new PopStateEvent('popstate'))
}
export function Link({ to, children, className, current }: { to: string; children: ReactNode; className?: string; current?: boolean }) {
  return <a href={to} className={className} aria-current={current ? 'page' : undefined} onClick={e => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button) return
    e.preventDefault(); navigate(to)
  }}>{children}</a>
}
export function usePath() {
  const [p, set] = useState(location.pathname)
  useEffect(() => { const f = () => set(location.pathname); addEventListener('popstate', f); return () => removeEventListener('popstate', f) }, [])
  return p
}

export function Copy({ text }: { text: string }) {
  const [ok, setOk] = useState(false)
  return <div className="copy"><code>{text}</code><button onClick={async () => { await navigator.clipboard.writeText(text); setOk(true); setTimeout(() => setOk(false), 2000) }}>{ok ? 'Kopiert' : 'Kopieren'}</button></div>
}
