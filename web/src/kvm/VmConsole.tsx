import RFB from '@novnc/novnc'
import { useEffect, useRef, useState } from 'react'
import { api, attempt, type Machine, msg } from '../api'
import { Confirm, Menu } from '../ui'
import { type Mod, TouchKeys, touch } from './TouchKeys'

const sym: Record<string, number> = { Backspace: 0xff08, Tab: 0xff09, Enter: 0xff0d, Escape: 0xff1b, Delete: 0xffff, Home: 0xff50, ArrowLeft: 0xff51, ArrowUp: 0xff52,
  ArrowRight: 0xff53, ArrowDown: 0xff54, PageUp: 0xff55, PageDown: 0xff56, End: 0xff57, ShiftLeft: 0xffe1, ControlLeft: 0xffe3, AltLeft: 0xffe9, MetaLeft: 0xffeb }
for (let i = 1; i <= 12; i++) sym['F' + i] = 0xffbd + i

export default function VmConsole({ m }: { m: Machine }) {
  const box = useRef<HTMLDivElement>(null), rfb = useRef<RFB | null>(null)
  const [state, setState] = useState('Verbindung wird aufgebaut …'), [n, setN] = useState(0), [ask, setAsk] = useState<'' | 'stop' | 'reset'>('')
  useEffect(() => {
    let stop = false
    setState('Verbindung wird aufgebaut …')
    api<{ id: string; password: string }>('POST', `/machines/${m.id}/vnc`).then(t => {
      if (stop) return
      const r = new RFB(box.current!, `wss://${location.host}/api/vnc/${t.id}`, { credentials: { password: t.password, username: '', target: '' }, wsProtocols: ['binary'] })
      r.scaleViewport = true; r.background = '#000'; r.qualityLevel = 8; r.compressionLevel = 0; r.focusOnClick = true
      r.addEventListener('connect', () => { setState(''); r.focus() })
      r.addEventListener('disconnect', () => { if (!stop) setState('Die Verbindung zur VM wurde beendet') })
      r.addEventListener('securityfailure', () => setState('Proxmox hat die Anmeldung an der Konsole abgelehnt'))
      rfb.current = r
    }, e => { if (!stop) setState(msg(e)) })
    return () => { stop = true; rfb.current?.disconnect(); rfb.current = null }
  }, [m.id, n])
  const tap = (mods: Mod[], key: number, code: string | null) => {
    const r = rfb.current
    mods.forEach(x => r?.sendKey(sym[x], x, true)); r?.sendKey(key, code); [...mods].reverse().forEach(x => r?.sendKey(sym[x], x, false))
  }
  const char = (c: string, mods: Mod[]) => { const p = c.codePointAt(0)!; tap(mods, p < 0x100 ? p : 0x01000000 | p, null) }
  const power = (a: string, t: string) => attempt(() => api('POST', `/machines/${m.id}/power`, { action: a }), t)
  return <div className="console">
    <div className="tools" role="toolbar" aria-label="Konsole">
      <Menu label="Power"><button onClick={() => power('on', 'VM gestartet')}>Einschalten</button><button onClick={() => power('press', 'Herunterfahren gesendet')}>Herunterfahren oder starten</button>
        <button onClick={() => setAsk('reset')}>Reset</button><button className="danger" onClick={() => setAsk('stop')}>Hart ausschalten</button></Menu>
      <button onClick={() => { rfb.current?.sendCtrlAltDel(); rfb.current?.focus() }}>Strg + Alt + Entf</button>
      <span className="grow" /><button onClick={() => setN(n + 1)}>Neu verbinden</button>
      {document.fullscreenEnabled && <button className="primary" onClick={() => { box.current?.requestFullscreen(); rfb.current?.focus() }}>Vollbild</button>}
    </div>
    <div className="stage vm"><div ref={box} className="vnc" />{state && <div className="cover"><p>{state}</p></div>}</div>
    {touch && <TouchKeys onKey={(c, mods) => tap(mods, sym[c], c)} onChar={char} />}
    {ask && <Confirm title={ask === 'stop' ? `${m.name} hart ausschalten?` : `${m.name} zurücksetzen?`} text="Nicht gespeicherte Daten gehen verloren." action={ask === 'stop' ? 'Hart ausschalten' : 'Reset auslösen'} onClose={() => setAsk('')} onOk={() => power(ask === 'stop' ? 'off' : 'reset', 'Gesendet')} />}
  </div>
}
