import { type FormEvent, useRef, useState } from 'react'
import { api, attempt, type CatalogEntry, fmtSize, type Image, type ImageList, msg, toast, useLive } from '../api'
import { Confirm, Dialog } from '../ui'

const kinds: Record<Image['kind'], string> = { debian: 'Debian, Installation per Netzwerk', ubuntu: 'Ubuntu, Installation per Netzwerk', kickstart: 'Installation per Netzwerk', cachyos: 'CachyOS, Installation per Netzwerk', live: 'Live-System, Installation auf der Konsole', windows: 'Windows, Installation per Netzwerk', linux: 'Eigenes Linux, Netzwerk-Boot', iso: 'ISO, nur als virtuelles Laufwerk' }

export function Images({ admin }: { admin: boolean }) {
  const { data, error } = useLive<ImageList>('/images', ['images'])
  const [dlg, setDlg] = useState<'' | 'url' | 'linux'>(''), [del, setDel] = useState<Image | null>(null), [up, setUp] = useState<number | null>(null)
  const file = useRef<HTMLInputElement>(null)
  const upload = (f: File) => {
    const x = new XMLHttpRequest()
    x.open('PUT', '/api/images/upload?name=' + encodeURIComponent(f.name.replace(/\.iso$/i, '')))
    x.upload.onprogress = e => setUp(e.loaded / e.total)
    x.onloadend = () => {
      setUp(null)
      if (x.status !== 200) { let t = 'Upload abgebrochen'; try { t = JSON.parse(x.responseText).error } catch { /* leer */ } toast(t, true) }
    }
    setUp(0); x.send(f)
  }
  return <div className="page">
    <header><h1>Images</h1>{admin && <><button onClick={() => setDlg('url')}>Von Adresse laden</button><button className="primary" disabled={up !== null} onClick={() => file.current?.click()}>{up === null ? 'ISO hochladen' : `Lädt hoch, ${Math.round(up * 100)} %`}</button></>}
      <input ref={file} type="file" accept=".iso,.img" hidden onChange={e => { const f = e.target.files?.[0]; if (f) upload(f); e.target.value = '' }} /></header>
    {error && <p className="bad">{error}</p>}
    {data && !data.images.length && <p>Noch keine Images. Lade unten eine fertige Vorlage oder ein eigenes ISO hoch.</p>}
    {!!data?.images.length && <table className="list cards"><thead><tr><th>Name</th><th>Verwendung</th><th>Größe</th><th /></tr></thead><tbody>
      {data.images.map(i => <tr key={i.id}><td>{i.name}</td>
        <td>{i.status === 'ready' ? kinds[i.kind] : i.status === 'error' ? <span className="bad">{i.error}</span> : i.status === 'preparing' ? 'Wird vorbereitet …' : <><progress value={i.progress} /> {Math.round(i.progress * 100)} %</>}</td>
        <td className="num">{i.size ? fmtSize(i.size) : ''}</td><td>{admin && (i.status === 'ready' || i.status === 'error') && <button onClick={() => setDel(i)}>Löschen</button>}</td></tr>)}</tbody></table>}
    {data && <p className="muted">{fmtSize(data.free)} frei auf dem Server</p>}
    {admin && data && <section><h2>Fertige Vorlagen</h2><p>Der Server lädt die Dateien direkt beim Hersteller. Bei Linux prüft er die Prüfsummen.</p>
      {groups.map(([g, title, text]) => <Group key={g} title={title} text={text} list={data.catalog.filter(c => c.group === g)} images={data.images} />)}
      <button className="link" onClick={() => setDlg('linux')}>Eigenen Linux-Kernel einrichten</button></section>}
    {dlg === 'url' && <FromUrl close={() => setDlg('')} />}
    {dlg === 'linux' && <OwnLinux close={() => setDlg('')} />}
    {del && <Confirm title={`${del.name} löschen?`} text="Die Dateien werden vom Server entfernt." action="Löschen" onClose={() => setDel(null)} onOk={() => attempt(() => api('DELETE', `/images/${del.id}`), 'Gelöscht')} />}
  </div>
}

const groups: [CatalogEntry['group'], string, string][] = [
  ['auto', 'Linux, vollautomatisch', 'Installiert ohne Fragen. Eine grafische Oberfläche lässt sich beim Installieren dazuwählen.'],
  ['live', 'Linux, von Hand', 'Startet ein Live-System. Die Installation machst du auf der Konsole.'],
  ['windows', 'Windows, Testversionen', 'Die kostenlosen Testversionen von Microsoft, installiert ohne Fragen. Mit dem Laden stimmst du den Bedingungen von Microsoft zu.'],
]

function Group({ title, text, list, images }: { title: string; text: string; list: CatalogEntry[]; images: Image[] }) {
  const [lang, setLang] = useState('de')
  const langs = list.some(c => c.langs)
  const has = (c: CatalogEntry) => images.some(i => i.spec.key === c.key + (c.langs ? '-' + lang : '') || i.name === c.name)
  return <div className="group"><h3>{title}</h3><p>{text}</p>
    {langs && <label>Sprache<select value={lang} onChange={e => setLang(e.target.value)}><option value="de">Deutsch</option><option value="en">Englisch</option></select></label>}
    <ul className="pick">{list.map(c => <li key={c.key}><span>{c.name}{c.note && <small>{c.langs ? `${c.note} Testzeit` : c.note}{c.page && <>, <a href={c.page} target="_blank" rel="noreferrer">Bedingungen</a></>}</small>}</span>
      {has(c) ? <span className="muted">Vorhanden</span> : <button onClick={() => attempt(() => api('POST', '/images/catalog', { key: c.key, lang }))}>Laden</button>}</li>)}</ul>
    {langs && <p className="muted">Windows 11 Home und Pro bietet Microsoft nur mit Links an, die nach kurzer Zeit ablaufen. Lade dieses ISO bei <a href="https://www.microsoft.com/de-de/software-download/windows11" target="_blank" rel="noreferrer">Microsoft</a> und dann hier hoch.</p>}
  </div>
}

function useForm(path: string, close: () => void) {
  const [err, setErr] = useState('')
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    try { await api('POST', path, Object.fromEntries(new FormData(e.currentTarget))); close() } catch (x) { setErr(msg(x)) }
  }
  return { err, submit }
}

function FromUrl({ close }: { close: () => void }) {
  const { err, submit } = useForm('/images/url', close)
  return <Dialog title="ISO von Adresse laden" onClose={close}><form onSubmit={submit}>
    <label>Name<input name="name" required autoFocus /></label><label>Adresse<input name="url" type="url" required placeholder="https://…/image.iso" /></label>
    <label>SHA-256-Prüfsumme, empfohlen<input name="sha256" pattern="[0-9a-fA-F]{64}" spellCheck={false} /></label>{err && <p className="bad" role="alert">{err}</p>}
    <footer><button type="button" onClick={close}>Abbrechen</button><button className="primary">Laden</button></footer></form></Dialog>
}

function OwnLinux({ close }: { close: () => void }) {
  const { err, submit } = useForm('/images/linux', close)
  return <Dialog title="Eigenen Linux-Kernel einrichten" onClose={close} wide><form onSubmit={submit}>
    <label>Name<input name="name" required autoFocus /></label><label>Kernel<input name="kernel" type="url" required placeholder="https://…/vmlinuz" /></label><label>Initrd<input name="initrd" type="url" required placeholder="https://…/initrd.img" /></label>
    <label>Kernel-Parameter<input name="cmdline" spellCheck={false} placeholder="ip=dhcp inst.ks={{.Boot}}/answer" /></label>
    <label>Antwortdatei, optional<textarea name="answer" rows={7} spellCheck={false} /><small>{'Platzhalter: {{.P.Hostname}}, {{.P.Username}}, {{.P.Hash}}, {{.P.SSHKey}}, {{.P.Disk}}. Am Ende {{.Boot}}/done aufrufen, damit der Auftrag als fertig gilt.'}</small></label>
    {err && <p className="bad" role="alert">{err}</p>}<footer><button type="button" onClick={close}>Abbrechen</button><button className="primary">Einrichten</button></footer></form></Dialog>
}
