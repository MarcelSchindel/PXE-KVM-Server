import { useCallback, useEffect, useRef, useState } from 'react'

export type User = { id: number; name: string; role: 'admin' | 'viewer'; totp: boolean }
export type AgentStatus = {
  version: string; signal: boolean; width: number; height: number; fps: number; encoder: string; usb: boolean
  power: 'on' | 'off' | 'unknown'; hasAtx: boolean; media: string; mediaLoad: number; viewers: number; simulated: boolean; error?: string
}
export type JobStatus = 'waiting' | 'booting' | 'installing' | 'done' | 'failed' | 'cancelled'
export type Job = { id: number; imageName: string; status: JobStatus; created: number; updated: number; events: { ts: number; text: string }[] }
export type Profile = { bootKey: number; delaySec: number; repeatSec: number; then: number[] }
export type Machine = {
  id: number; name: string; mac: string; ip: string; console: 'none' | 'agent' | 'proxmox'; node: string; vmid: number
  profile: Profile; notes: string; demo: boolean; lastSeen: number; agent: AgentStatus | null; job: Job | null
}
export type Image = {
  id: number; name: string; kind: 'debian' | 'ubuntu' | 'kickstart' | 'cachyos' | 'windows' | 'live' | 'linux' | 'iso'; status: 'loading' | 'preparing' | 'ready' | 'error'
  error: string; size: number; sha256: string; spec: { disk?: string; url?: string; key?: string; editions?: { index: number; name: string; core?: boolean }[] }; created: number; progress: number; netboot: boolean
}
export type Found = { mac: string; ip: string; vendor: string; product: string; platform: string; seen: number; waiting: boolean }
export type CatalogEntry = { key: string; name: string; kind: string; group: 'auto' | 'live' | 'windows'; note?: string; page?: string; langs?: boolean }
export type ImageList = { images: Image[]; catalog: CatalogEntry[]; free: number }

export class ApiError extends Error {
  constructor(public status: number, msg: string) { super(msg) }
}

export async function api<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  let r: Response
  try {
    r = await fetch('/api' + path, {
      method, headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, 'Der Server ist nicht erreichbar')
  }
  if (r.status === 204) return undefined as T
  const j = await r.json().catch(() => ({}))
  if (!r.ok) {
    if (r.status === 401 && path !== '/login') window.dispatchEvent(new Event('signed-out'))
    throw new ApiError(r.status, j.error || `Fehler ${r.status}`)
  }
  return j as T
}

export const msg = (e: unknown) => (e instanceof Error ? e.message : String(e))

// Live-Meldungen: Der Server nennt nur das Thema, die Ansicht lädt dann neu.
const bus = new EventTarget()
let es: EventSource | null = null
export function connectEvents() {
  if (es) return
  es = new EventSource('/api/events')
  es.onmessage = e => {
    const d = e.data as string
    if (d.startsWith('error:')) toast(d.slice(6), true)
    else bus.dispatchEvent(new Event(d))
  }
}
export function closeEvents() { es?.close(); es = null }

export function useLive<T>(path: string, topics: string[]) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState('')
  const busy = useRef(false), again = useRef(false)
  const load = useCallback(async () => {
    if (busy.current) { again.current = true; return }
    busy.current = true
    try { setData(await api<T>('GET', path)); setError('') } catch (e) { setError(msg(e)) }
    busy.current = false
    if (again.current) { again.current = false; load() }
  }, [path])
  const key = topics.join()
  useEffect(() => {
    load()
    const ts = [...key.split(','), 'hello']
    ts.forEach(t => bus.addEventListener(t, load))
    return () => ts.forEach(t => bus.removeEventListener(t, load))
  }, [load, key])
  return { data, error, reload: load }
}

export type Toast = { id: number; text: string; bad: boolean }
let toastId = 0
export const toasts = new EventTarget()
export function toast(text: string, bad = false) {
  toasts.dispatchEvent(new CustomEvent('toast', { detail: { id: ++toastId, text, bad } }))
}
export async function attempt(f: () => Promise<unknown>, ok?: string) {
  try { await f(); if (ok) toast(ok); return true } catch (e) { toast(msg(e), true); return false }
}

export const fmtSize = (n: number) => {
  if (!n) return '0 MB'
  const g = n / 1e9
  return g >= 1 ? g.toLocaleString('de-DE', { maximumFractionDigits: 1 }) + ' GB' : Math.max(1, Math.round(n / 1e6)) + ' MB'
}
export const fmtTime = (t: number) => new Date(t * 1000).toLocaleString('de-DE', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })
export const jobActive = (j: Job | null) => !!j && (j.status === 'waiting' || j.status === 'booting' || j.status === 'installing')
export const jobLabel: Record<JobStatus, string> = {
  waiting: 'Wartet auf Netzwerk-Boot', booting: 'Installer wird geladen', installing: 'Wird installiert',
  done: 'Installiert', failed: 'Fehlgeschlagen', cancelled: 'Abgebrochen',
}
