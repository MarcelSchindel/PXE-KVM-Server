import qrcode from 'qrcode-generator'
import { type FormEvent, useEffect, useState } from 'react'
import { api, attempt, fmtTime, msg, type User, useLive } from '../api'
import { Confirm, Dialog, navigate } from '../ui'

export function Settings({ user, reload, version }: { user: User; reload: () => void; version: string }) {
  const admin = user.role === 'admin'
  return <div className="page narrow"><header><h1>Einstellungen</h1><button onClick={async () => { await api('POST', '/logout').catch(() => {}); navigate('/'); reload() }}>Abmelden</button></header>
    {admin && <><Pxe /><Proxmox /></>}<Phone /><Account user={user} reload={reload} />{admin && <><Users me={user} /><Audit /></>}
    <p className="muted">PXE-KVM {version}</p></div>
}

const standalone = matchMedia('(display-mode: standalone)').matches || (navigator as { standalone?: boolean }).standalone === true

function Phone() {
  if (standalone) return null
  return <section><h2>Als App auf dem Handy</h2>
    <p><b>iPhone und iPad:</b> Diese Seite in Safari öffnen, auf „Teilen“ und dann auf „Zum Home-Bildschirm“ tippen. <b>Android:</b> im Menü von Chrome „Zum Startbildschirm hinzufügen“ wählen.</p>
    <p className="muted">Warnt das Handy vor dem Zertifikat, hinterlege auf dem Server ein eigenes, dem dein Handy vertraut. Wie das geht, steht in der Anleitung unter „Betrieb“.</p></section>
}

type PxeInfo = { enabled: boolean; iface: string; menuSeconds: number; ifaces: { name: string; net: string; ip: string }[]; active: boolean; error: string; log: string[]; host: string; uefiFile: string; biosFile: string }

function Pxe() {
  const { data: d, reload } = useLive<PxeInfo>('/settings/pxe', ['settings'])
  if (!d) return null
  const save = (enabled: boolean, iface: string, menuSeconds = d.menuSeconds) => attempt(async () => { await api('PUT', '/settings/pxe', { enabled, iface, menuSeconds }); reload() })
  return <section><h2>PXE-Server</h2>
    <p>{d.active ? 'Der PXE-Server läuft.' : d.enabled ? 'Der PXE-Server startet …' : 'Der PXE-Server ist ausgeschaltet.'} Dein DHCP-Server vergibt weiter die Adressen. Rechner ohne Auftrag zeigen beim Netzwerk-Start das Startmenü.</p>
    {d.error && <p className="bad">{d.error}</p>}
    <label>Netzwerk<select value={d.iface} onChange={e => save(d.enabled, e.target.value)}><option value="">Automatisch</option>{d.ifaces.map(i => <option key={i.name} value={i.name}>{i.name}, {i.net}</option>)}</select></label>
    <label>Startmenü<select value={d.menuSeconds} onChange={e => save(d.enabled, d.iface, Number(e.target.value))}>{[...new Set([0, 10, 30, 60, d.menuSeconds])].sort((a, b) => a - b).map(n => <option key={n} value={n}>{n ? `Nach ${n} Sekunden von der Festplatte starten` : 'Bleibt stehen, bis du etwas auswählst'}</option>)}</select></label>
    <div className="row"><button className={d.enabled ? '' : 'primary'} onClick={() => save(!d.enabled, d.iface)}>{d.enabled ? 'Ausschalten' : 'Einschalten'}</button></div>
    <details><summary>Rechner in anderen VLANs</summary><p>PXE-Anfragen bleiben in ihrem Netz. Trage für andere VLANs im DHCP-Server als Netzwerk-Boot den Server <code>{d.host}</code> und als Datei <code>{d.uefiFile}</code> ein, für alte BIOS-Rechner <code>{d.biosFile}</code>. Bei UniFi heißt die Option „Network Boot“.</p></details>
    <details><summary>Protokoll</summary><pre className="log">{d.log.slice(-80).join('\n') || 'Noch leer'}</pre></details>
  </section>
}

type Pve = { url: string; tokenId: string; fingerprint: string; hasSecret: boolean }

function Proxmox() {
  const [v, setV] = useState<Pve | null>(null), [secret, setSecret] = useState(''), [fp, setFp] = useState(''), [err, setErr] = useState('')
  const load = () => api<Pve>('GET', '/settings/proxmox').then(setV, () => {})
  useEffect(() => { load() }, [])
  if (!v) return null
  const probe = async (e: FormEvent) => {
    e.preventDefault(); setErr('')
    if (!v.url) { save(''); return }
    try {
      const f = (await api<{ fingerprint: string }>('POST', '/settings/proxmox/probe', { url: v.url })).fingerprint
      if (f === v.fingerprint) save(f); else setFp(f)
    } catch (x) { setErr(msg(x)) }
  }
  const save = async (fingerprint: string) => {
    setFp('')
    if (await attempt(() => api('PUT', '/settings/proxmox', { url: v.url, tokenId: v.tokenId, secret, fingerprint }), v.url ? 'Verbindung geprüft und gespeichert' : 'Verbindung entfernt')) { setSecret(''); load() }
  }
  return <section><h2>Proxmox</h2><p>Für die Konsole, Power-Steuerung und Installation deiner VMs.</p>
    <form onSubmit={probe}>
      <label>Adresse<input value={v.url} onChange={e => setV({ ...v, url: e.target.value })} placeholder="https://10.10.1.10:8006" /></label>
      <label>Token-ID<input value={v.tokenId} onChange={e => setV({ ...v, tokenId: e.target.value })} placeholder="pxekvm@pve!server" autoComplete="off" /></label>
      <label>Token-Geheimnis<input type="password" value={secret} onChange={e => setSecret(e.target.value)} placeholder={v.hasSecret ? 'gespeichert' : ''} autoComplete="off" /></label>
      {err && <p className="bad">{err}</p>}<div className="row"><button className="primary">Prüfen und speichern</button></div>
    </form>
    <details><summary>Benutzer und Token anlegen</summary><p>Auf dem Proxmox-Host in der Shell ausführen. Das Geheimnis wird nur einmal angezeigt.</p>
      <pre className="log">{`pveum role add PXEKVM --privs "VM.Audit VM.Console VM.PowerMgmt VM.Config.Options"
pveum user add pxekvm@pve
pveum acl modify /vms --users pxekvm@pve --roles PXEKVM
pveum user token add pxekvm@pve server --privsep 0`}</pre></details>
    {fp && <Dialog title="Zertifikat bestätigen" onClose={() => setFp('')}><p>Proxmox nutzt meist ein eigenes Zertifikat. Vergleiche den Fingerabdruck mit dem in Proxmox unter Node, System, Zertifikate. Danach akzeptiert der Server nur noch dieses.</p>
      <p><code className="wrap">{fp.toUpperCase().match(/../g)!.join(':')}</code></p><footer><button onClick={() => setFp('')}>Abbrechen</button><button className="primary" onClick={() => save(fp)}>Stimmt überein</button></footer></Dialog>}
  </section>
}

function Account({ user, reload }: { user: User; reload: () => void }) {
  const [dlg, setDlg] = useState<'' | 'pw' | 'on' | 'off'>('')
  return <section><h2>Dein Konto</h2><p>{user.name}, {user.role === 'admin' ? 'Administrator' : 'nur ansehen'}. Zwei-Faktor-Anmeldung ist {user.totp ? 'eingeschaltet' : 'ausgeschaltet'}.</p>
    <div className="row"><button onClick={() => setDlg('pw')}>Passwort ändern</button><button className={user.totp ? '' : 'primary'} onClick={() => setDlg(user.totp ? 'off' : 'on')}>{user.totp ? 'Zwei-Faktor ausschalten' : 'Zwei-Faktor einschalten'}</button></div>
    {dlg && <AccountDialog kind={dlg} close={() => { setDlg(''); reload() }} />}</section>
}

function AccountDialog({ kind, close }: { kind: 'pw' | 'on' | 'off'; close: () => void }) {
  const [t, setT] = useState<{ secret: string; uri: string } | null>(null), [err, setErr] = useState('')
  useEffect(() => { if (kind === 'on') api<{ secret: string; uri: string }>('POST', '/me/totp', {}).then(setT, e => setErr(msg(e))) }, [kind])
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const f = Object.fromEntries(new FormData(e.currentTarget))
    try {
      if (kind === 'pw') await api('POST', '/me/password', f)
      else if (kind === 'off') await api('DELETE', '/me/totp', f)
      else await api('POST', '/me/totp', { ...f, secret: t!.secret })
      close()
    } catch (x) { setErr(msg(x)) }
  }
  let qr = ''
  if (t) { const q = qrcode(0, 'M'); q.addData(t.uri); q.make(); qr = q.createDataURL(4, 12) }
  return <Dialog title={{ pw: 'Passwort ändern', on: 'Zwei-Faktor einschalten', off: 'Zwei-Faktor ausschalten' }[kind]} onClose={close}><form onSubmit={submit}>
    {t && <><p>Scanne den Code mit deiner Authenticator-App und gib danach die sechs Ziffern ein.</p><img className="qr" src={qr} alt="QR-Code für die Authenticator-App" /><p>Oder von Hand: <code className="wrap">{t.secret}</code></p>
      <label>Code aus der App<input name="code" required inputMode="numeric" autoComplete="one-time-code" /></label></>}
    {kind === 'pw' ? <><label>Aktuelles Passwort<input name="current" type="password" required autoComplete="current-password" /></label><label>Neues Passwort<input name="new" type="password" required minLength={10} autoComplete="new-password" /></label></>
      : <label>Dein Passwort<input name="password" type="password" required autoComplete="current-password" /></label>}
    {err && <p className="bad" role="alert">{err}</p>}<footer><button type="button" onClick={close}>Abbrechen</button><button className="primary">{kind === 'off' ? 'Ausschalten' : kind === 'on' ? 'Einschalten' : 'Ändern'}</button></footer></form></Dialog>
}

function Users({ me }: { me: User }) {
  const { data, reload } = useLive<User[]>('/users', [])
  const [add, setAdd] = useState(false), [del, setDel] = useState<User | null>(null), [err, setErr] = useState('')
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    try { await api('POST', '/users', Object.fromEntries(new FormData(e.currentTarget))); setAdd(false); setErr(''); reload() } catch (x) { setErr(msg(x)) }
  }
  return <section><h2>Benutzer</h2><ul className="pick">{data?.map(u => <li key={u.id}><span>{u.name}<small>{u.role === 'admin' ? 'Administrator' : 'Nur ansehen'}{u.totp ? ', Zwei-Faktor aktiv' : ''}</small></span>{u.id !== me.id && <button onClick={() => setDel(u)}>Löschen</button>}</li>)}</ul>
    <button onClick={() => setAdd(true)}>Benutzer hinzufügen</button>
    {add && <Dialog title="Benutzer hinzufügen" onClose={() => setAdd(false)}><form onSubmit={submit}><label>Benutzername<input name="name" required autoFocus autoComplete="off" autoCapitalize="none" /></label><label>Passwort<input name="password" type="password" required minLength={10} autoComplete="new-password" /></label>
      <label>Rechte<select name="role" defaultValue="viewer"><option value="viewer">Nur ansehen, keine Eingaben</option><option value="admin">Administrator</option></select></label>{err && <p className="bad">{err}</p>}
      <footer><button type="button" onClick={() => setAdd(false)}>Abbrechen</button><button className="primary">Hinzufügen</button></footer></form></Dialog>}
    {del && <Confirm title={`${del.name} löschen?`} text="Offene Sitzungen enden sofort." action="Löschen" onClose={() => setDel(null)} onOk={() => attempt(async () => { await api('DELETE', `/users/${del.id}`); reload() }, 'Gelöscht')} />}
  </section>
}

type Entry = { ts: number; user: string; ip: string; action: string; target: string }
function Audit() {
  const [list, setList] = useState<Entry[] | null>(null)
  return <section><h2>Verlauf</h2><details onToggle={e => { if ((e.target as HTMLDetailsElement).open) api<Entry[]>('GET', '/audit').then(setList, () => {}) }}><summary>Letzte Aktionen anzeigen</summary>
    <table className="list"><tbody>{list?.map((e, i) => <tr key={i}><td className="num">{fmtTime(e.ts)}</td><td>{e.user}</td><td>{e.action} {e.target && <b>{e.target}</b>}</td><td className="num">{e.ip}</td></tr>)}</tbody></table></details></section>
}
