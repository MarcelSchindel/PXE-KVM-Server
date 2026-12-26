import { FitAddon } from '@xterm/addon-fit'
import { Terminal as XTerm } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import { type FormEvent, useEffect, useRef, useState } from 'react'
import { api, attempt, type Machine } from '../api'

type Creds = { host: string; user: string; password: string; key: string }

export default function Terminal({ m }: { m: Machine }) {
  const [creds, setCreds] = useState<Creds | null>(null), [err, setErr] = useState(''), [useKey, setUseKey] = useState(false)
  const last = useRef({ host: m.ip, user: '' })
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!creds) return
    const t = new XTerm({ fontFamily: 'ui-monospace, "Cascadia Mono", Consolas, monospace', fontSize: 14, cursorBlink: true, scrollback: 10000, theme: { background: '#000000' } })
    const fit = new FitAddon()
    t.loadAddon(fit); t.open(box.current!); fit.fit(); t.focus()
    const ws = new WebSocket(`wss://${location.host}/api/machines/${m.id}/ssh`)
    ws.binaryType = 'arraybuffer'
    let gone = false, failed = ''
    ws.onopen = () => ws.send(JSON.stringify({ ...creds, cols: t.cols, rows: t.rows }))
    ws.onmessage = e => {
      if (typeof e.data === 'string') { failed = JSON.parse(e.data).error; return }
      t.write(new Uint8Array(e.data))
    }
    ws.onclose = () => { if (!gone) { setErr(failed || 'Die Sitzung wurde beendet.'); setCreds(null) } }
    const enc = new TextEncoder()
    t.onData(d => { if (ws.readyState === 1) ws.send(enc.encode(d)) })
    t.onResize(s => { if (ws.readyState === 1) ws.send(JSON.stringify(s)) })
    const ro = new ResizeObserver(() => fit.fit())
    ro.observe(box.current!)
    return () => { gone = true; ro.disconnect(); ws.close(); t.dispose() }
  }, [creds, m.id])
  if (creds) return <div className="console"><div className="stage term"><div ref={box} className="xt" /></div></div>
  const hk = err.startsWith('hostkey:') ? err.slice(8) : ''
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const f = Object.fromEntries(new FormData(e.currentTarget)) as Record<string, string>
    last.current = { host: f.host, user: f.user }
    setErr(''); setCreds({ host: f.host, user: f.user, password: f.password ?? '', key: f.key ?? '' })
  }
  return <div className="page narrow"><form onSubmit={submit}>
    <h2>SSH-Terminal</h2><p>Die Zugangsdaten gelten nur für diese Sitzung und werden nicht gespeichert.</p>
    <label>Adresse<input name="host" defaultValue={last.current.host} required placeholder="10.10.1.20 oder host:22" /></label>
    <label>Benutzer<input name="user" defaultValue={last.current.user} required autoCapitalize="none" autoComplete="off" /></label>
    <label className="check"><input type="checkbox" checked={useKey} onChange={e => setUseKey(e.target.checked)} /> Mit privatem Schlüssel anmelden</label>
    {useKey && <label>Privater Schlüssel<textarea name="key" rows={5} required spellCheck={false} /></label>}
    <label>{useKey ? 'Passphrase, falls vorhanden' : 'Passwort'}<input name="password" type="password" required={!useKey} autoComplete="off" /></label>
    {hk ? <div className="warn"><p>Der Hostschlüssel von {hk} hat sich geändert. Nach einer Neuinstallation ist das normal, sonst könnte sich jemand dazwischengeschaltet haben.</p>
      <button type="button" onClick={() => attempt(async () => { await api('DELETE', '/hostkeys/' + encodeURIComponent(hk)); setErr('') }, 'Alter Schlüssel entfernt')}>Alten Schlüssel entfernen</button></div> : err && <p className="bad" role="alert">{err}</p>}
    <div className="row"><button className="primary">Verbinden</button></div>
  </form></div>
}
