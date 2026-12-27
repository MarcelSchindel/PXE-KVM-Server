import { useCallback, useEffect, useRef, useState } from 'react'
import { api, attempt, type ImageList, type Machine, toast, useLive } from '../api'
import { Confirm, Dialog, Menu } from '../ui'
import { HID, type Layout, strokes } from './keymap'
import { TouchKeys, touch } from './TouchKeys'
import { KvmLink, type LinkState, type Stats } from './link'

const combos: [string, number[]][] = [
  ['Strg + Alt + Entf', [0xe0, 0xe2, 0x4c]], ['Windows-Taste', [0xe3]], ['Alt + Tab', [0xe2, 0x2b]], ['Alt + F4', [0xe2, 0x3d]],
  ['Strg + Alt + F1', [0xe0, 0xe2, 0x3a]], ['Strg + Alt + F2', [0xe0, 0xe2, 0x3b]], ['Druck', [0x46]],
  ['Magic SysRq: Neustart (Alt + Druck + B)', [0xe2, 0x46, 0x05]],
]
const biosKeys: [string, number][] = [['Entf', 0x4c], ['F2', 0x3b], ['F10', 0x43], ['F11', 0x44], ['F12', 0x45], ['Esc', 0x29]]

type KeyboardLock = { lock?: () => Promise<void>; unlock?: () => void }
const kbd = () => (navigator as unknown as { keyboard?: KeyboardLock }).keyboard

export function KvmConsole({ m, admin }: { m: Machine; admin: boolean }) {
  const video = useRef<HTMLVideoElement>(null), stage = useRef<HTMLDivElement>(null), link = useRef<KvmLink | null>(null)
  const [state, setState] = useState<LinkState>('connecting')
  const [err, setErr] = useState('')
  const [stats, setStats] = useState<Stats | null>(null)
  const [focus, setFocus] = useState(false)
  const [rel, setRel] = useState(false)
  const [showStats, setShowStats] = useState(() => read('stats') === '1')
  const [cursor, setCursor] = useState(() => read('cursor') !== '0')
  const [dialog, setDialog] = useState<'' | 'paste' | 'media' | 'off' | 'reset'>('')
  const queue = useRef<Promise<unknown>>(Promise.resolve())
  const online = !!m.agent, a = m.agent
  const closeDialog = () => { setDialog(''); setTimeout(() => stage.current?.focus()) }

  // Verbindung halten und nach einem Abbruch neu aufbauen.
  useEffect(() => {
    if (!online) { setState('lost'); setErr('Die KVM-Box ist nicht verbunden'); return }
    let stop = false, retry = 0
    const open = () => {
      if (stop) return
      link.current = new KvmLink(m.id, video.current!, (s, e) => {
        if (stop) return
        setState(s); setErr(e ?? '')
        if (s === 'lost') retry = window.setTimeout(open, 2500)
      }, setStats)
    }
    open()
    return () => { stop = true; clearTimeout(retry); link.current?.close(); link.current = null }
  }, [m.id, online])

  /** Lage im Bild (0..1), ohne die schwarzen Ränder. */
  const where = useCallback((e: { clientX: number; clientY: number }) => {
    const v = video.current!, r = v.getBoundingClientRect()
    const vw = v.videoWidth || 16, vh = v.videoHeight || 9, k = Math.min(r.width / vw, r.height / vh), w = vw * k, h = vh * k
    return [(e.clientX - r.left - (r.width - w) / 2) / w, (e.clientY - r.top - (r.height - h) / 2) / h] as const
  }, [])

  // Eingaben laufen an React vorbei, damit keine Darstellung dazwischenkommt.
  useEffect(() => {
    const el = stage.current!
    if (!admin) return
    const held = new Set<string>()
    let ctrlAt = 0, lastMove = 0, pending = 0, wheel = 0, rx = 0, ry = 0
    let latest: PointerEvent | null = null
    const locked = () => document.pointerLockElement === el
    const release = () => { held.clear(); link.current?.releaseAll() }
    const flush = () => {
      pending = 0; lastMove = performance.now()
      if (locked()) {
        const x = Math.trunc(rx), y = Math.trunc(ry)
        rx -= x; ry -= y
        if (x || y) link.current?.moveBy(x, y)
      } else if (latest) link.current?.move(...where(latest))
    }
    const move = (e: PointerEvent) => {
      if (locked()) { rx += e.movementX; ry += e.movementY } else latest = e
      if (pending) return
      const wait = 4 - (performance.now() - lastMove) // höchstens 250 Bewegungen je Sekunde
      if (wait <= 0) flush(); else pending = window.setTimeout(flush, wait)
    }
    const mask = (b: number) => (b & 1) | (b & 2) | (b & 4) | (b & 8) | (b & 16)
    // Finger: tippen = Klick, halten = Rechtsklick, ziehen = mit gedrückter Taste ziehen, zwei Finger = scrollen.
    const fingers = new Map<number, { x: number; y: number }>()
    let mode: '' | 'wait' | 'drag' | 'scroll' | 'done' = '', hold = 0, from = { clientX: 0, clientY: 0 }, scrolled = 0
    const click = (b: number, at: { clientX: number; clientY: number }) => { link.current?.buttons(b, ...where(at)); link.current?.buttons(0, ...where(at)) }
    const finger = (e: PointerEvent) => {
      e.preventDefault()
      const old = fingers.get(e.pointerId)
      if (e.type === 'pointerdown') {
        el.setPointerCapture(e.pointerId)
        fingers.set(e.pointerId, { x: e.clientX, y: e.clientY })
        clearTimeout(hold)
        if (fingers.size > 1) { if (mode === 'drag') link.current?.buttons(0, ...where(e)); mode = 'scroll'; scrolled = 0; return }
        mode = 'wait'; from = { clientX: e.clientX, clientY: e.clientY }
        link.current?.move(...where(e))
        hold = window.setTimeout(() => { if (mode === 'wait') { mode = 'done'; click(2, from) } }, 550)
      } else if (e.type === 'pointermove') {
        if (!old) return
        fingers.set(e.pointerId, { x: e.clientX, y: e.clientY })
        if (mode === 'scroll') {
          scrolled += (e.clientY - old.y) / fingers.size
          const n = Math.trunc(scrolled / 24)
          if (n) { scrolled -= n * 24; link.current?.wheel(n) }
          return
        }
        if (mode === 'wait' && Math.hypot(e.clientX - from.clientX, e.clientY - from.clientY) > 10) { clearTimeout(hold); mode = 'drag'; link.current?.buttons(1, ...where(from)) }
        if (mode === 'drag') move(e)
      } else if (old) {
        fingers.delete(e.pointerId); clearTimeout(hold)
        if (mode === 'wait' && e.type === 'pointerup') click(1, from)
        if (mode === 'drag') link.current?.buttons(0, ...where(e))
        if (mode !== 'scroll' || !fingers.size) mode = fingers.size ? 'done' : ''
      }
    }
    const button = (e: PointerEvent) => {
      if ((e.target as HTMLElement).closest('button')) return // Bedienelemente über dem Bild
      if (e.pointerType === 'touch') { finger(e); return }
      e.preventDefault()
      if (e.type === 'pointerdown') { el.focus({ preventScroll: true }); if (!locked()) el.setPointerCapture(e.pointerId) }
      if (locked()) { flush(); link.current?.buttonsRel(mask(e.buttons)) } else link.current?.buttons(mask(e.buttons), ...where(e))
    }
    const onMove = (e: PointerEvent) => {
      // Weitere Maustasten meldet der Browser als Bewegung mit button >= 0.
      if (e.button >= 0) button(e); else move(e)
    }
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      wheel += e.deltaMode === 1 ? e.deltaY * 40 : e.deltaY
      const n = Math.trunc(wheel / 80)
      if (n) { wheel -= n * 80; link.current?.wheel(-n) }
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.isComposing) return
      const u = HID[e.code]
      e.preventDefault()
      if (!u || e.repeat) return
      const down = e.type === 'keydown'
      if (down && e.code === 'ControlLeft') ctrlAt = e.timeStamp
      if (down && e.code === 'AltRight' && e.key === 'AltGraph' && held.has('ControlLeft') && e.timeStamp - ctrlAt < 20) {
        // Windows meldet AltGr als Strg+Alt. Das künstliche Strg wieder lösen.
        held.delete('ControlLeft'); link.current?.key(HID.ControlLeft, false)
      }
      if (down) held.add(e.code)
      else {
        if (!held.delete(e.code)) return
        if (e.code.startsWith('Meta')) { release(); return } // macOS verschluckt sonst keyup-Ereignisse
      }
      link.current?.key(u, down)
    }
    const onFocus = () => setFocus(true), onBlur = () => { setFocus(false); release() }
    const onLock = () => { setRel(locked()); if (!locked()) release() }
    const noMenu = (e: Event) => e.preventDefault()
    const hidden = () => { if (document.hidden) release() }
    const moveEvt = 'onpointerrawupdate' in window ? 'pointerrawupdate' : 'pointermove'
    const raw = (e: Event) => { if ((e as PointerEvent).pointerType !== 'touch') move(e as PointerEvent) }
    if (moveEvt === 'pointerrawupdate') el.addEventListener('pointerrawupdate', raw)
    const chorded = (e: PointerEvent) => { if (e.pointerType === 'touch') finger(e); else if (moveEvt === 'pointermove') onMove(e); else if (e.button >= 0) button(e) }
    el.addEventListener('pointermove', chorded)
    el.addEventListener('pointerdown', button)
    el.addEventListener('pointerup', button)
    el.addEventListener('pointercancel', button)
    el.addEventListener('wheel', onWheel, { passive: false })
    el.addEventListener('keydown', onKey)
    el.addEventListener('keyup', onKey)
    el.addEventListener('focus', onFocus)
    el.addEventListener('blur', onBlur)
    el.addEventListener('contextmenu', noMenu)
    document.addEventListener('pointerlockchange', onLock)
    document.addEventListener('visibilitychange', hidden)
    return () => {
      clearTimeout(pending); clearTimeout(hold)
      el.removeEventListener('pointerrawupdate', raw)
      el.removeEventListener('pointermove', chorded)
      el.removeEventListener('pointerdown', button)
      el.removeEventListener('pointerup', button)
      el.removeEventListener('pointercancel', button)
      el.removeEventListener('wheel', onWheel)
      el.removeEventListener('keydown', onKey)
      el.removeEventListener('keyup', onKey)
      el.removeEventListener('focus', onFocus)
      el.removeEventListener('blur', onBlur)
      el.removeEventListener('contextmenu', noMenu)
      document.removeEventListener('pointerlockchange', onLock)
      document.removeEventListener('visibilitychange', hidden)
    }
  }, [admin, where])

  const send = (k: number[]) => { queue.current = queue.current.then(() => link.current?.tap(k)); if (!touch) stage.current?.focus() }
  const type = (c: string, mods: string[]) => strokes(c, (read('layout') as Layout) || 'de').out.forEach(s => send([...mods.map(x => HID[x]), ...s.mods, s.key]))
  const power = (action: string, text: string) => attempt(() => api('POST', `/machines/${m.id}/power`, { action }), text)
  const full = async () => {
    if (document.fullscreenElement) { kbd()?.unlock?.(); await document.exitFullscreen(); return }
    try {
      await stage.current!.requestFullscreen()
      await kbd()?.lock?.() // auch Alt+Tab und Windows-Taste gehen an den Zielrechner
    } catch { toast('Vollbild wird von diesem Browser nicht unterstützt', true) }
    stage.current?.focus()
  }
  const capture = async () => {
    const el = stage.current!
    el.focus()
    try { await (el.requestPointerLock as (o?: object) => Promise<void>)({ unadjustedMovement: true }) } catch { try { await el.requestPointerLock() } catch { toast('Die Maus lässt sich hier nicht einfangen', true) } }
  }

  const noSignal = state === 'live' && a && !a.signal
  const off = a?.power === 'off'
  return (
    <div className="console">
      <div className="tools" role="toolbar" aria-label="Konsole">
        {admin && <>
          <Menu label="Power" disabled={!a?.hasAtx} title={a?.hasAtx ? '' : 'Keine Power-Steuerung angeschlossen'}>
            <button onClick={() => power('on', 'Eingeschaltet')} disabled={a?.power === 'on'}>Einschalten</button>
            <button onClick={() => power('press', 'Power-Taste gedrückt')} disabled={off}>Herunterfahren (kurz drücken)</button>
            <button onClick={() => setDialog('reset')} disabled={off}>Reset</button>
            <button className="danger" onClick={() => setDialog('off')} disabled={off}>Hart ausschalten</button>
          </Menu>
          <Menu label="Tasten">
            <div className="keyrow">{biosKeys.map(([n, k]) => <button key={n} onClick={() => send([k])}>{n}</button>)}</div>
            {combos.map(([n, k]) => <button key={n} onClick={() => send(k)}>{n}</button>)}
          </Menu>
          <button onClick={() => setDialog('paste')} disabled={state !== 'live'}>Text eintippen</button>
          <button onClick={() => setDialog('media')} disabled={!online}>{a?.media ? 'Laufwerk: ' + a.media : 'Laufwerk'}</button>
          <Menu label="Maus">
            <button onClick={capture}>Maus einfangen (relativ, Esc beendet)</button>
            <button onClick={() => { setCursor(!cursor); save('cursor', cursor ? '0' : '1') }}>{cursor ? 'Lokalen Zeiger ausblenden' : 'Lokalen Zeiger einblenden'}</button>
          </Menu>
        </>}
        <span className="grow" />
        <button aria-pressed={showStats} onClick={() => { setShowStats(!showStats); save('stats', showStats ? '0' : '1') }}>Messwerte</button>
        {document.fullscreenEnabled && <button className="primary" onClick={full}>Vollbild</button>}
      </div>
      <div ref={stage} className={'stage' + (focus ? ' active' : '') + (cursor ? '' : ' nocursor')} tabIndex={0} aria-label={`Bildschirm von ${m.name}`} data-state={state}>
        <video ref={video} muted autoPlay playsInline disablePictureInPicture />
        {state !== 'live' && <div className="cover"><p>{state === 'connecting' ? 'Verbindung wird aufgebaut …' : err || 'Verbindung unterbrochen'}</p></div>}
        {noSignal && <div className="cover"><p>{off ? 'Der Rechner ist aus' : 'Kein Bildsignal am HDMI-Eingang'}</p>
          {admin && a.hasAtx && off && <button className="primary" onClick={() => power('on', 'Eingeschaltet')}>Einschalten</button>}</div>}
        {showStats && stats && state === 'live' && <dl className="stats">
          <div><dt>Eingabe hin und zurück</dt><dd>{stats.rtt.toFixed(1)} ms</dd></div>
          <div><dt>Bildpuffer</dt><dd>{stats.buffer.toFixed(1)} ms</dd></div>
          <div><dt>Dekodieren</dt><dd>{stats.decode.toFixed(1)} ms</dd></div>
          <div><dt>Bilder</dt><dd>{stats.fps}/s</dd></div>
          <div><dt>Auflösung</dt><dd>{stats.width} × {stats.height}</dd></div>
          <div><dt>Datenrate</dt><dd>{stats.mbit.toFixed(1)} Mbit/s</dd></div>
          <div><dt>Verlorene Pakete</dt><dd>{stats.lost}</dd></div>
        </dl>}
      </div>
      {touch && admin && <TouchKeys onKey={(c, mods) => send([...mods.map(x => HID[x]), HID[c]])} onChar={type} />}
      <p className="hint">
        {!admin ? 'Nur ansehen: Dein Konto darf keine Eingaben machen.' : rel ? 'Die Maus ist eingefangen. Esc gibt sie frei.' : focus ? 'Tastatur und Maus gehen an den Zielrechner.' : touch ? 'Tippen klickt, halten ist Rechtsklick, zwei Finger scrollen.' : 'Ins Bild klicken, um Tastatur und Maus zu übernehmen.'}
        {a && !a.usb && !off && ' Der Zielrechner hat die USB-Eingabe noch nicht erkannt.'}
        {a?.error && <span className="bad"> {a.error}</span>}
      </p>
      {dialog === 'paste' && <Paste link={link} close={closeDialog} />}
      {dialog === 'media' && <Media m={m} close={closeDialog} />}
      {dialog === 'off' && <Confirm title={`${m.name} hart ausschalten?`} text="Nicht gespeicherte Daten gehen verloren." action="Hart ausschalten" onClose={closeDialog} onOk={() => power('off', 'Ausgeschaltet')} />}
      {dialog === 'reset' && <Confirm title={`${m.name} zurücksetzen?`} text="Der Rechner startet sofort neu. Nicht gespeicherte Daten gehen verloren." action="Reset auslösen" onClose={closeDialog} onOk={() => power('reset', 'Reset ausgelöst')} />}
    </div>
  )
}

function read(k: string) { try { return localStorage.getItem('kvm.' + k) } catch { return null } }
function save(k: string, v: string) { try { localStorage.setItem('kvm.' + k, v) } catch { /* privat */ } }

function Paste({ link, close }: { link: React.RefObject<KvmLink | null>; close: () => void }) {
  const [text, setText] = useState(''), [layout, setLayout] = useState<Layout>(() => (read('layout') as Layout) || 'de'), [busy, setBusy] = useState(0)
  const stop = useRef(false)
  useEffect(() => () => { stop.current = true }, [])
  const { out, missing } = strokes(text, layout)
  const go = async () => {
    save('layout', layout)
    for (let i = 0; i < out.length && !stop.current && link.current && !link.current.closed; i++) {
      await link.current.tap([...out[i].mods, out[i].key], 12)
      if (i % 10 === 0) setBusy((i + 1) / out.length)
    }
    if (!stop.current) close()
  }
  return <Dialog title="Text eintippen" onClose={close}>
    <p>Der Text wird Taste für Taste gesendet und funktioniert deshalb auch im BIOS und in der Textkonsole.</p>
    <label>Text<textarea rows={6} value={text} onChange={e => setText(e.target.value)} autoFocus spellCheck={false} /></label>
    <label>Tastaturbelegung am Zielrechner<select value={layout} onChange={e => setLayout(e.target.value as Layout)}><option value="de">Deutsch</option><option value="us">Englisch (US), meist im BIOS</option></select></label>
    {missing.length > 0 && <p className="bad">Diese Zeichen gibt es auf der Tastatur nicht, sie werden ausgelassen: {missing.join(' ')}</p>}
    <footer><button onClick={close}>Abbrechen</button><button className="primary" disabled={!out.length || busy > 0} onClick={go}>{busy ? `${Math.round(busy * 100)} %` : 'Eintippen'}</button></footer>
  </Dialog>
}

function Media({ m, close }: { m: Machine; close: () => void }) {
  const { data } = useLive<ImageList>('/images', ['images'])
  const [cd, setCd] = useState(true)
  const usable = data?.images.filter(i => i.spec.disk && i.status === 'ready') ?? []
  const load = m.agent?.mediaLoad ?? 0
  return <Dialog title="Virtuelles Laufwerk" onClose={close}>
    <p>{m.agent?.media ? `Eingelegt: ${m.agent.media}` : load > 0 ? `Das Image wird auf die KVM-Box kopiert, ${Math.round(load * 100)} %` : 'Es ist nichts eingelegt.'}</p>
    <label className="check"><input type="checkbox" checked={cd} onChange={e => setCd(e.target.checked)} /> Als CD-ROM einlegen (sonst als USB-Stick)</label>
    <ul className="pick">{usable.map(i => <li key={i.id}><span>{i.name}</span>
      <button disabled={load > 0} onClick={() => attempt(() => api('POST', `/machines/${m.id}/media`, { imageId: i.id, cdrom: cd }))}>Einlegen</button></li>)}</ul>
    {data && !usable.length && <p>Noch kein ISO vorhanden. Unter „Images“ kannst du eins hochladen.</p>}
    <footer>{m.agent?.media && <button onClick={() => attempt(() => api('DELETE', `/machines/${m.id}/media`), 'Ausgeworfen')}>Auswerfen</button>}<button className="primary" onClick={close}>Schließen</button></footer>
  </Dialog>
}
