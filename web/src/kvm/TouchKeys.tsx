import { useRef, useState } from 'react'

export type Mod = 'ControlLeft' | 'AltLeft' | 'MetaLeft' | 'ShiftLeft'
export const touch = matchMedia('(pointer: coarse)').matches

const row: [string, string][] = [['Esc', 'Escape'], ['Tab', 'Tab'], ['←', 'ArrowLeft'], ['↑', 'ArrowUp'], ['↓', 'ArrowDown'], ['→', 'ArrowRight'], ['Entf', 'Delete'],
  ['Pos1', 'Home'], ['Ende', 'End'], ['Bild ↑', 'PageUp'], ['Bild ↓', 'PageDown'], ...Array.from({ length: 12 }, (_, i) => [`F${i + 1}`, `F${i + 1}`] as [string, string])]
const mods: [string, Mod][] = [['Strg', 'ControlLeft'], ['Alt', 'AltLeft'], ['Win', 'MetaLeft']]
const names: Record<string, string> = { '←': 'Pfeil links', '↑': 'Pfeil hoch', '↓': 'Pfeil runter', '→': 'Pfeil rechts' }
const fill = ' '.repeat(24) // damit die Löschtaste immer etwas zu löschen hat

/** Tastenleiste für Handy und Tablet. Strg, Alt und Win gelten für die nächste Taste. */
export function TouchKeys({ onKey, onChar }: { onKey: (code: string, mods: Mod[]) => void; onChar: (c: string, mods: Mod[]) => void }) {
  const field = useRef<HTMLTextAreaElement>(null), prev = useRef(fill)
  const [on, setOn] = useState<Mod[]>([]), [open, setOpen] = useState(false)
  const key = (code: string) => { onKey(code, on); setOn([]) }
  const reset = () => { prev.current = field.current!.value = fill; field.current!.setSelectionRange(fill.length, fill.length) }
  // Der Vergleich mit dem vorigen Stand versteht auch Wischen, Diktat und Wortvorschläge.
  const input = () => {
    const a = [...prev.current], b = [...field.current!.value]
    let n = 0
    while (n < a.length && n < b.length && a[n] === b[n]) n++
    for (let i = n; i < a.length; i++) onKey('Backspace', [])
    for (const c of b.slice(n)) if (c === '\n') onKey('Enter', on); else onChar(c, on)
    setOn([])
    prev.current = b.join('')
    if (b.length < 8 || b.length > 200 || b.includes('\n')) reset()
  }
  // Der Fokus bleibt im Feld, sonst klappt die Bildschirmtastatur bei jeder Taste zu.
  const keep = (e: React.PointerEvent) => e.preventDefault()
  return <div className="touchkeys" role="toolbar" aria-label="Tasten">
    <button className={open ? 'primary' : ''} aria-pressed={open} onPointerDown={keep} onClick={() => { if (open) field.current!.blur(); else { reset(); field.current!.focus() } }}>Tastatur</button>
    {mods.map(([n, m]) => <button key={m} aria-pressed={on.includes(m)} onPointerDown={keep} onClick={() => setOn(on.includes(m) ? on.filter(x => x !== m) : [...on, m])}>{n}</button>)}
    {row.map(([n, c]) => <button key={c} aria-label={names[n]} onPointerDown={keep} onClick={() => key(c)}>{n}</button>)}
    <textarea ref={field} aria-label="Eingabe an den Zielrechner" autoCapitalize="off" autoCorrect="off" autoComplete="off" spellCheck={false} onInput={input}
      onFocus={() => setOpen(true)} onBlur={() => setOpen(false)} />
  </div>
}
