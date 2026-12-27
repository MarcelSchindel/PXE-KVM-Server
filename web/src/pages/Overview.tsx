import { type FormEvent, useEffect, useState } from 'react'
import { machineDot, machineState } from '../App'
import { api, attempt, fmtTime, type Found, type Machine, msg, useLive } from '../api'
import { Copy, Dialog, Dot, Link, navigate } from '../ui'
import { InstallDialog } from './Machine'

export function Overview({ machines, admin, error }: { machines: Machine[] | null; admin: boolean; error: string }) {
  const { data: found } = useLive<Found[]>('/discovered', ['discovered', 'machines'])
  const [add, setAdd] = useState<Partial<Machine> | null>(null), [inst, setInst] = useState<Found | null>(null)
  useEffect(() => {
    const f = () => { if (location.search === '?neu') { setAdd({}); history.replaceState(null, '', '/') } }
    f(); addEventListener('popstate', f)
    return () => removeEventListener('popstate', f)
  }, [])
  const demo = () => attempt(async () => {
    const r = await api<{ id: number }>('POST', '/machines', { name: 'demo-rechner', console: 'agent', demo: true, profile: { bootKey: 0x45, delaySec: 1, repeatSec: 2, then: [] } })
    navigate(`/rechner/${r.id}`)
  })
  return <div className="page">
    <header><h1>Rechner</h1>{admin && <button className="primary" onClick={() => setAdd({})}>Rechner hinzufügen</button>}</header>
    {error && <p className="bad">{error}</p>}
    {machines && !machines.length && <section className="empty">
      <h2>Noch kein Rechner angelegt</h2>
      <p>Mit dem simulierten Rechner kannst du die Konsole sofort ausprobieren, ganz ohne KVM-Box.</p>
      {admin && <button onClick={demo}>Simulierten Rechner anlegen</button>}
    </section>}
    {!!machines?.length && <table className="list cards machines-list"><thead><tr><th>Name</th><th>Zustand</th><th>MAC-Adresse</th><th>Zuletzt per Netzwerk gestartet</th></tr></thead>
      <tbody>{machines.map(m => <tr key={m.id}><td><Link to={`/rechner/${m.id}`}><Dot kind={machineDot(m)} />{m.name}</Link></td><td>{machineState(m)}</td>
        <td className="num">{m.mac || 'nicht hinterlegt'}</td><td className="num">{m.lastSeen ? `${fmtTime(m.lastSeen)}, ${m.ip}` : 'noch nie'}</td></tr>)}</tbody></table>}
    {admin && !!machines?.length && !machines.some(m => m.demo) && <p><button className="link" onClick={demo}>Simulierten Rechner zum Ausprobieren anlegen</button></p>}
    {!!found?.length && <section><h2>Im Netzwerk entdeckt</h2>
      <p>Diese Rechner haben per Netzwerk gestartet, sind aber noch nicht angelegt. Ohne Freigabe starten sie normal von ihrer Festplatte. Mit der Taste W wartet ein Rechner beim Netzwerk-Start auf deine Freigabe.</p>
      <table className="list cards"><thead><tr><th>MAC-Adresse</th><th>Gerät</th><th>Adresse</th><th>Gesehen</th><th /></tr></thead>
        <tbody>{found.map(f => <tr key={f.mac}><td className="num">{f.mac}</td><td>{[f.vendor, f.product].filter(Boolean).join(' ') || 'unbekannt'}</td><td className="num">{f.ip}</td><td className="num">{f.waiting ? <strong className="wait">wartet auf Freigabe</strong> : fmtTime(f.seen)}</td>
          <td>{admin && <div className="row"><button className={f.waiting ? 'primary' : ''} onClick={() => setInst(f)}>Installieren</button><button onClick={() => setAdd({ mac: f.mac })}>Anlegen</button></div>}</td></tr>)}</tbody></table></section>}
    {inst && <InstallDialog found={inst} close={() => setInst(null)} />}
    {add && <AddMachine init={add} close={() => setAdd(null)} />}
  </div>
}

type VM = { vmid: number; name: string; node: string; status: string }

function AddMachine({ init, close }: { init: Partial<Machine>; close: () => void }) {
  const [kind, setKind] = useState<Machine['console']>('agent')
  const [name, setName] = useState(''), [mac, setMac] = useState(init.mac ?? ''), [vm, setVm] = useState<VM | null>(null)
  const [vms, setVms] = useState<VM[] | null>(null), [err, setErr] = useState(''), [cmd, setCmd] = useState(''), [id, setId] = useState(0)
  useEffect(() => {
    if (kind !== 'proxmox' || vms) return
    api<VM[]>('GET', '/proxmox/vms').then(setVms, e => setErr(msg(e)))
  }, [kind, vms])
  const pick = async (v: VM | undefined) => {
    if (!v) return
    setVm(v); setName(v.name.replace(/[^a-zA-Z0-9-]/g, '-'))
    try { setMac((await api<{ mac: string }>('GET', `/proxmox/vms/${v.node}/${v.vmid}/mac`)).mac) } catch (e) { setErr(msg(e)) }
  }
  const save = async (e: FormEvent) => {
    e.preventDefault(); setErr('')
    try {
      const r = await api<{ id: number; command?: string }>('POST', '/machines', { name, mac, console: kind, node: vm?.node ?? '', vmid: vm?.vmid ?? 0, profile: { bootKey: kind === 'agent' ? 0x45 : 0, delaySec: 1, repeatSec: 15, then: [] } })
      if (r.command) { setCmd(r.command); setId(r.id) } else { close(); navigate(`/rechner/${r.id}`) }
    } catch (x) { setErr(msg(x)) }
  }
  const done = () => { close(); navigate(`/rechner/${id}`) }
  if (cmd) return <Dialog title="KVM-Box verbinden" onClose={done} wide>
    <p>Führe diesen Befehl auf der KVM-Box aus. Er enthält ihren Zugang und wird nur jetzt angezeigt. Später kannst du beim Rechner einen neuen erzeugen.</p>
    <Copy text={cmd} /><footer><button className="primary" onClick={done}>Zum Rechner</button></footer></Dialog>
  return <Dialog title="Rechner hinzufügen" onClose={close}>
    <form onSubmit={save}>
      <fieldset><legend>Konsole</legend>
        <label className="check"><input type="radio" checked={kind === 'agent'} onChange={() => { setKind('agent'); setErr('') }} /><span>KVM-Box<small>Eigene Hardware an HDMI und USB, Zugriff ab dem BIOS</small></span></label>
        <label className="check"><input type="radio" checked={kind === 'proxmox'} onChange={() => { setKind('proxmox'); setErr('') }} /><span>Proxmox-VM<small>Bildschirm der virtuellen Maschine</small></span></label>
        <label className="check"><input type="radio" checked={kind === 'none'} onChange={() => { setKind('none'); setErr('') }} /><span>Keine<small>Nur Netzwerk-Installation, SSH und Wake-on-LAN</small></span></label>
      </fieldset>
      {kind === 'proxmox' && vms && <label>Virtuelle Maschine<select required value={vm?.vmid ?? ''} onChange={e => pick(vms.find(v => v.vmid === Number(e.target.value)))}><option value="" disabled>Auswählen</option>{vms.map(v => <option key={v.vmid} value={v.vmid}>{v.vmid} {v.name} ({v.node})</option>)}</select></label>}
      <label>Name, zugleich Hostname<input value={name} onChange={e => setName(e.target.value)} required pattern="[a-zA-Z0-9]([a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?" title="Buchstaben, Ziffern und Bindestriche" autoFocus /></label>
      <label>MAC-Adresse<input value={mac} onChange={e => setMac(e.target.value)} placeholder="52:54:00:12:34:56" /><small>Für die Netzwerk-Installation nötig, lässt sich später nachtragen.</small></label>
      {err && <p className="bad" role="alert">{err}</p>}
      <footer><button type="button" onClick={close}>Abbrechen</button><button className="primary">Hinzufügen</button></footer>
    </form>
  </Dialog>
}
