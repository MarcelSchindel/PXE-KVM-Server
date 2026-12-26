import { type FormEvent, lazy, Suspense, useState } from 'react'
import { machineDot, machineState } from '../App'
import { api, attempt, fmtTime, type Image, type ImageList, jobActive, jobLabel, type Machine, msg, useLive } from '../api'
import { KvmConsole } from '../kvm/Console'
import { keyName, keyNames } from '../kvm/keymap'
import { Confirm, Copy, Dialog, Dot, Link, navigate } from '../ui'

const VmConsole = lazy(() => import('../kvm/VmConsole'))
const Terminal = lazy(() => import('../kvm/Terminal'))

export function MachinePage({ m, admin, path }: { m: Machine; admin: boolean; path: string }) {
  const tab = path.split('/')[3] ?? (m.console === 'none' ? 'installation' : 'konsole')
  const tabs = [m.console !== 'none' && ['konsole', 'Konsole'], admin && !m.demo && ['terminal', 'Terminal'], ['installation', 'Installation'], admin && ['bearbeiten', 'Bearbeiten']].filter(Boolean) as string[][]
  return <div className={'machine ' + tab}>
    <header>
      <h1><Dot kind={machineDot(m)} />{m.name}</h1><span className="state">{machineState(m)}</span>
      <nav aria-label="Ansicht">{tabs.map(([k, n]) => <Link key={k} to={`/rechner/${m.id}/${k}`} current={tab === k}>{n}</Link>)}</nav>
    </header>
    <Suspense fallback={<p className="pad">Wird geladen …</p>}>
      {tab === 'konsole' && m.console === 'agent' && <KvmConsole m={m} admin={admin} />}
      {tab === 'konsole' && m.console === 'proxmox' && (admin ? <VmConsole m={m} /> : <p className="pad">VM-Konsolen können nur Administratoren öffnen.</p>)}
      {tab === 'terminal' && admin && <Terminal m={m} />}
      {tab === 'installation' && <Install m={m} admin={admin} />}
      {tab === 'bearbeiten' && admin && <Edit m={m} />}
    </Suspense>
  </div>
}

function Install({ m, admin }: { m: Machine; admin: boolean }) {
  const { data } = useLive<ImageList>('/images', ['images'])
  const [img, setImg] = useState<Image | null>(null)
  const act = jobActive(m.job), usable = data?.images.filter(i => i.netboot && i.status === 'ready') ?? []
  return <div className="page">
    {m.job && <section className="job">
      <h2>{act ? jobLabel[m.job.status] : `Letzte Installation: ${jobLabel[m.job.status]}`}</h2><p>{m.job.imageName}, gestartet {fmtTime(m.job.created)}</p>
      <ol className="steps">{m.job.events.map((e, i) => <li key={i}><time>{fmtTime(e.ts)}</time>{e.text}</li>)}</ol>
      {act && admin && <div className="row"><button onClick={() => attempt(() => api('POST', `/machines/${m.id}/job/cancel`))}>Abbrechen</button>
        {m.job.status === 'installing' && <button onClick={() => attempt(() => api('POST', `/machines/${m.id}/job/done`))}>Als fertig markieren</button>}
        {m.console !== 'none' && <button className="primary" onClick={() => navigate(`/rechner/${m.id}/konsole`)}>Auf der Konsole zusehen</button>}</div>}
    </section>}
    {!act && <section><h2>Neu installieren</h2>
      <p>Der Rechner startet per Netzwerk und wird ohne weitere Fragen installiert, seine Festplatte dabei gelöscht. Live-Systeme starten nur, dort installierst du selbst.</p>
      {data && !usable.length && <p>Es gibt noch kein installierbares Image. <Link to="/images">Images öffnen</Link></p>}
      <ul className="pick">{usable.map(i => <li key={i.id}><span>{i.name}</span>{admin && <button onClick={() => setImg(i)}>Installieren</button>}</li>)}</ul>
      {!m.mac && <p className="bad">Für die Installation fehlt noch die MAC-Adresse, du kannst sie unter „Bearbeiten“ eintragen.</p>}
    </section>}
    {img && <InstallDialog m={m} img={img} close={() => setImg(null)} />}
  </div>
}

function InstallDialog({ m, img, close }: { m: Machine; img: Image; close: () => void }) {
  const [err, setErr] = useState(''), [confirm, setConfirm] = useState(''), win = img.kind === 'windows', own = img.kind === 'linux', live = img.kind === 'live'
  const desk = img.kind === 'debian' || img.kind === 'ubuntu' || img.kind === 'kickstart', eds = img.spec.editions ?? []
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault(); setErr('')
    const f = Object.fromEntries(new FormData(e.currentTarget)) as Record<string, string>
    try {
      await api('POST', `/machines/${m.id}/install`, { imageId: img.id, start: f.start === 'on', confirm, params: { hostname: f.hostname, username: f.username, password: f.password, sshKey: f.sshKey ?? '', disk: f.disk, productKey: f.productKey ?? '', edition: Number(f.edition || 1), desktop: f.desktop === 'on' } })
      close()
    } catch (x) { setErr(msg(x)) }
  }
  return <Dialog title={`${img.name} installieren`} onClose={close}><form onSubmit={submit}>
    {own && <p>Bei eigenen Images stehen diese Angaben der Vorlage zur Verfügung.</p>}
    {live && <p>Der Rechner startet das Live-System. Die Installation machst du danach auf der Konsole.</p>}
    {!live && <><label>Hostname<input name="hostname" defaultValue={win ? m.name.slice(0, 15) : m.name} required /></label>
    <label>Benutzername<input name="username" required autoComplete="off" autoCapitalize="none" placeholder="marcel" /></label>
    <label>Passwort für den neuen Rechner<input name="password" type="password" required minLength={8} autoComplete="new-password" /></label>
    {!win && <label>Öffentlicher SSH-Schlüssel, optional<input name="sshKey" placeholder="ssh-ed25519 AAAA…" autoComplete="off" /></label>}
    <label>Festplatte<input name="disk" placeholder={win ? 'leer = Datenträger 0' : 'leer = erste gefundene, sonst z. B. /dev/nvme0n1'} /></label>
    {win && <><label>Edition{eds.length ? <select name="edition" defaultValue={(eds.find(x => !x.core) ?? eds[0]).index}>{eds.map(x => <option key={x.index} value={x.index}>{x.name}{x.core ? ' (nur Befehlszeile)' : ''}</option>)}</select>
      : <input name="edition" type="number" min={1} max={20} defaultValue={1} title="Nummer im Image" />}</label>
      <label>Produktschlüssel, optional<input name="productKey" placeholder="XXXXX-XXXXX-XXXXX-XXXXX-XXXXX" autoComplete="off" /></label>
      <p className="muted">Windows startet nur unter UEFI, Windows 11 braucht dazu Secure Boot und TPM 2.0.</p></>}
    {desk && <label className="check"><input type="checkbox" name="desktop" /><span>Mit grafischer Oberfläche<small>Dauert länger und braucht mehr Speicherplatz</small></span></label>}</>}
    <label className="check"><input type="checkbox" name="start" defaultChecked /><span>Rechner jetzt neu starten<small>Sonst beginnt die Installation beim nächsten Netzwerk-Boot</small></span></label>
    <p className="warn">{live ? `Beim Installieren können Daten auf ${m.name} verloren gehen.` : `Alle Daten auf der Festplatte von ${m.name} werden gelöscht.`} Tippe zur Bestätigung den Namen des Rechners ein.</p>
    <label>Name des Rechners<input value={confirm} onChange={e => setConfirm(e.target.value)} placeholder={m.name} autoComplete="off" autoCapitalize="none" /></label>
    {err && <p className="bad" role="alert">{err}</p>}
    <footer><button type="button" onClick={close}>Abbrechen</button><button className="danger solid" disabled={confirm.toLowerCase() !== m.name.toLowerCase()}>{live ? 'Live-System starten' : 'Löschen und installieren'}</button></footer>
  </form></Dialog>
}

function Edit({ m }: { m: Machine }) {
  const [v, setV] = useState({ name: m.name, mac: m.mac, notes: m.notes }), [p, setP] = useState(m.profile), [cmd, setCmd] = useState(''), [ask, setAsk] = useState<'' | 'del' | 'enroll'>('')
  const save = (e: FormEvent) => { e.preventDefault(); attempt(() => api('PUT', `/machines/${m.id}`, { ...v, console: m.console, node: m.node, vmid: m.vmid, profile: p }), 'Gespeichert') }
  return <div className="page narrow">
    <form onSubmit={save}>
      <label>Name<input value={v.name} onChange={e => setV({ ...v, name: e.target.value })} required /></label>
      <label>MAC-Adresse<input value={v.mac} onChange={e => setV({ ...v, mac: e.target.value })} placeholder="52:54:00:12:34:56" /></label>
      <label>Notizen<textarea rows={3} value={v.notes} onChange={e => setV({ ...v, notes: e.target.value })} /></label>
      {m.console === 'agent' && <fieldset><legend>Netzwerk-Boot auslösen</legend>
        <p>So kommt dieser Rechner beim Start ins Netzwerk-Boot. Die Taste steht meist kurz auf dem Startbild.</p>
        <div className="cols">
          <label>Taste<select value={p.bootKey} onChange={e => setP({ ...p, bootKey: Number(e.target.value) })}><option value={0}>Keine, Netzwerk steht vorn</option>{keyNames.map(([k, n]) => <option key={k} value={k}>{n}</option>)}</select></label>
          <label>Beginn nach (s)<input type="number" min={0} max={60} value={p.delaySec} onChange={e => setP({ ...p, delaySec: Number(e.target.value) })} /></label>
          <label>Drücken für (s)<input type="number" min={0} max={60} value={p.repeatSec} onChange={e => setP({ ...p, repeatSec: Number(e.target.value) })} /></label>
        </div>
        <div className="then"><span>Danach im Boot-Menü:</span>{p.then.map((k, i) => <button type="button" key={i} title="Entfernen" onClick={() => setP({ ...p, then: p.then.filter((_, j) => j !== i) })}>{keyName(k)} ×</button>)}
          <select aria-label="Taste anhängen" value="" onChange={e => setP({ ...p, then: [...p.then, Number(e.target.value)] })}><option value="" disabled>Taste anhängen</option>{keyNames.map(([k, n]) => <option key={k} value={k}>{n}</option>)}</select></div>
      </fieldset>}
      <div className="row"><button className="primary">Speichern</button></div>
    </form>
    {m.console === 'agent' && !m.demo && <section><h2>KVM-Box</h2>
      <p>{m.agent ? `Verbunden, Version ${m.agent.version}, Encoder ${m.agent.encoder}` : 'Nicht verbunden'}</p>
      {cmd ? <><p>Führe diesen Befehl auf der KVM-Box aus. Der alte Zugang gilt nicht mehr.</p><Copy text={cmd} /></> : <button onClick={() => setAsk('enroll')}>Neuen Zugang erzeugen</button>}</section>}
    <section><h2>Entfernen</h2><p>Der Rechner selbst bleibt unverändert, nur sein Eintrag und der Verlauf verschwinden.</p><button className="danger" onClick={() => setAsk('del')}>{m.name} entfernen</button></section>
    {ask === 'del' && <Confirm title={`${m.name} entfernen?`} text="Eintrag, Verlauf und Zugang der KVM-Box werden gelöscht." action="Entfernen" onClose={() => setAsk('')} onOk={() => attempt(async () => { await api('DELETE', `/machines/${m.id}`); navigate('/') }, 'Entfernt')} />}
    {ask === 'enroll' && <Confirm title="Neuen Zugang erzeugen?" text="Die KVM-Box wird getrennt, bis du den neuen Befehl auf ihr ausführst." action="Zugang erzeugen" onClose={() => setAsk('')} onOk={() => attempt(async () => setCmd((await api<{ command: string }>('POST', `/machines/${m.id}/enroll`)).command))} />}
  </div>
}
