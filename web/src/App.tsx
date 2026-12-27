import { type FormEvent, useCallback, useEffect, useState } from 'react'
import { api, closeEvents, connectEvents, jobActive, jobLabel, type Machine, msg, type User, useLive } from './api'
import { Images } from './pages/Images'
import { MachinePage } from './pages/Machine'
import { Overview } from './pages/Overview'
import { Settings } from './pages/Settings'
import { Dot, Link, navigate, Toasts, usePath } from './ui'

type State = { setup: boolean; user: User | null; version: string }

export function App() {
  const [st, setSt] = useState<State | null>(null)
  const [err, setErr] = useState('')
  const load = useCallback(() => api<State>('GET', '/state').then(s => { setSt(s); setErr('') }, e => setErr(msg(e))), [])
  useEffect(() => {
    load()
    addEventListener('signed-out', load)
    return () => removeEventListener('signed-out', load)
  }, [load])
  useEffect(() => { if (st?.user) connectEvents(); else closeEvents() }, [st?.user])
  if (!st) return <main className="gate"><p>{err || 'Wird geladen …'}</p>{err && <button onClick={load}>Erneut versuchen</button>}</main>
  return <>{st.user ? <Shell user={st.user} version={st.version} reload={load} /> : <Gate setup={st.setup} done={load} />}<Toasts /></>
}

function Gate({ setup, done }: { setup: boolean; done: () => void }) {
  const [err, setErr] = useState(''), [need, setNeed] = useState(false), [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const f = Object.fromEntries(new FormData(e.currentTarget)) as Record<string, string>
    if (setup && f.password !== f.again) { setErr('Die Passwörter sind nicht gleich'); return }
    setBusy(true); setErr('')
    try {
      const r = await api<{ needCode?: boolean } | undefined>('POST', setup ? '/setup' : '/login', f)
      if (r?.needCode) setNeed(true); else done()
    } catch (x) { setErr(msg(x)) }
    setBusy(false)
  }
  return <main className="gate">
    <form onSubmit={submit}>
      <h1>PXE-KVM</h1>
      {setup && <><p>Lege das erste Administratorkonto an. Den Einrichtungscode zeigt der Server auf seiner Konsole und mit <code>sudo cat /var/lib/pxekvm/setup-code</code>.</p>
        <label>Einrichtungscode<input name="code" required autoFocus autoComplete="off" spellCheck={false} /></label></>}
      <label>Benutzername<input name="name" required autoFocus={!setup} autoComplete="username" autoCapitalize="none" /></label>
      <label>Passwort<input name="password" type="password" required minLength={setup ? 10 : 1} autoComplete={setup ? 'new-password' : 'current-password'} /></label>
      {setup && <label>Passwort wiederholen<input name="again" type="password" required autoComplete="new-password" /></label>}
      {need && <label>Code aus der Authenticator-App<input name="code" inputMode="numeric" autoComplete="one-time-code" autoFocus /></label>}
      {err && <p className="bad" role="alert">{err}</p>}
      <button className="primary" disabled={busy}>{setup ? 'Konto anlegen' : 'Anmelden'}</button>
    </form>
  </main>
}

export function machineDot(m: Machine): 'on' | 'off' | 'work' | 'bad' {
  if (jobActive(m.job)) return 'work'
  if (m.console === 'agent') return !m.agent ? 'bad' : m.agent.signal || m.agent.power === 'on' ? 'on' : 'off'
  return 'off'
}
export function machineState(m: Machine): string {
  if (jobActive(m.job)) return jobLabel[m.job!.status]
  if (m.console === 'agent') return !m.agent ? 'KVM-Box getrennt' : m.agent.power === 'off' ? 'Aus' : m.agent.signal ? `${m.agent.width} × ${m.agent.height}, ${m.agent.fps} Hz` : 'Kein Signal'
  if (m.console === 'proxmox') return `VM ${m.vmid} auf ${m.node}`
  return 'Ohne Konsole'
}

function Shell({ user, version, reload }: { user: User; version: string; reload: () => void }) {
  const path = usePath(), admin = user.role === 'admin'
  const { data: machines, error } = useLive<Machine[]>('/machines', ['machines'])
  const id = Number(path.match(/^\/rechner\/(\d+)/)?.[1])
  const m = machines?.find(x => x.id === id)
  useEffect(() => { document.title = m ? `${m.name} – PXE-KVM` : 'PXE-KVM' }, [m])
  let page
  if (path.startsWith('/images')) page = <Images admin={admin} />
  else if (path.startsWith('/einstellungen')) page = <Settings user={user} reload={reload} version={version} />
  else if (id) page = m ? <MachinePage key={m.id} m={m} admin={admin} path={path} /> : <div className="page"><p>{machines ? 'Diesen Rechner gibt es nicht mehr.' : error || 'Wird geladen …'}</p></div>
  else page = <Overview machines={machines} admin={admin} error={error} />
  return <div className="shell">
    <aside>
      <Link to="/" className="brand" current={path === '/'}><img src="/icon.svg" alt="" width="26" height="26" />PXE-KVM</Link>
      <nav aria-label="Rechner" className="machines">
        {machines?.map(x => <Link key={x.id} to={`/rechner/${x.id}`} current={x.id === id}>
          <Dot kind={machineDot(x)} /><span><b>{x.name}</b><small>{machineState(x)}</small></span></Link>)}
        {admin && <Link to="/?neu" className="add">Rechner hinzufügen</Link>}
      </nav>
      <nav aria-label="Verwaltung" className="admin">
        <Link to="/images" current={path.startsWith('/images')}>Images</Link>
        <Link to="/einstellungen" current={path.startsWith('/einstellungen')}>Einstellungen</Link>
        <button onClick={async () => { await api('POST', '/logout').catch(() => {}); navigate('/'); reload() }}>{user.name} abmelden</button>
      </nav>
    </aside>
    <main>{page}</main>
    <nav aria-label="Hauptmenü" className="tabs">
      <Link to="/" current={path === '/' || !!id}><svg viewBox="0 0 24 24" aria-hidden><path d="M3 4h18v12H3zM9 20h6M12 16v4" /></svg>Rechner</Link>
      <Link to="/images" current={path.startsWith('/images')}><svg viewBox="0 0 24 24" aria-hidden><circle cx="12" cy="12" r="9" /><circle cx="12" cy="12" r="2.5" /></svg>Images</Link>
      <Link to="/einstellungen" current={path.startsWith('/einstellungen')}><svg viewBox="0 0 24 24" aria-hidden><path d="M3 7h9M18 7h3M3 17h3M12 17h9" /><circle cx="15" cy="7" r="2.6" /><circle cx="9" cy="17" r="2.6" /></svg>Einstellungen</Link>
    </nav>
  </div>
}
