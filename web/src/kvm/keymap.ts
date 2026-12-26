// KeyboardEvent.code → USB-HID-Usage. Es zählt die Position der Taste, die
// Belegung bestimmt der Zielrechner.
export const HID: Record<string, number> = {
  Digit0: 0x27, Enter: 0x28, Escape: 0x29, Backspace: 0x2a, Tab: 0x2b, Space: 0x2c, Minus: 0x2d, Equal: 0x2e,
  BracketLeft: 0x2f, BracketRight: 0x30, Backslash: 0x31, IntlHash: 0x32, Semicolon: 0x33, Quote: 0x34, Backquote: 0x35,
  Comma: 0x36, Period: 0x37, Slash: 0x38, CapsLock: 0x39, PrintScreen: 0x46, ScrollLock: 0x47, Pause: 0x48, Insert: 0x49,
  Home: 0x4a, PageUp: 0x4b, Delete: 0x4c, End: 0x4d, PageDown: 0x4e, ArrowRight: 0x4f, ArrowLeft: 0x50, ArrowDown: 0x51,
  ArrowUp: 0x52, NumLock: 0x53, NumpadDivide: 0x54, NumpadMultiply: 0x55, NumpadSubtract: 0x56, NumpadAdd: 0x57,
  NumpadEnter: 0x58, Numpad0: 0x62, NumpadDecimal: 0x63, IntlBackslash: 0x64, ContextMenu: 0x65, NumpadEqual: 0x67,
  IntlRo: 0x87, KanaMode: 0x88, IntlYen: 0x89, Convert: 0x8a, NonConvert: 0x8b,
  ControlLeft: 0xe0, ShiftLeft: 0xe1, AltLeft: 0xe2, MetaLeft: 0xe3, ControlRight: 0xe4, ShiftRight: 0xe5, AltRight: 0xe6, MetaRight: 0xe7,
}
for (let i = 0; i < 26; i++) HID['Key' + String.fromCharCode(65 + i)] = 0x04 + i
for (let i = 1; i <= 9; i++) { HID['Digit' + i] = 0x1d + i; HID['Numpad' + i] = 0x58 + i }
for (let i = 1; i <= 12; i++) { HID['F' + i] = 0x39 + i; HID['F' + (i + 12)] = 0x67 + i }

export const keyNames: [number, string][] = [
  [0x45, 'F12'], [0x44, 'F11'], [0x43, 'F10'], [0x42, 'F9'], [0x41, 'F8'], [0x40, 'F7'], [0x3f, 'F6'], [0x3e, 'F5'],
  [0x3d, 'F4'], [0x3c, 'F3'], [0x3b, 'F2'], [0x3a, 'F1'], [0x29, 'Esc'], [0x4c, 'Entf'], [0x28, 'Enter'],
  [0x51, 'Pfeil runter'], [0x52, 'Pfeil hoch'], [0x50, 'Pfeil links'], [0x4f, 'Pfeil rechts'], [0x2b, 'Tab'], [0x2c, 'Leertaste'], [0x4e, 'Bild runter'],
]
export const keyName = (k: number) => keyNames.find(x => x[0] === k)?.[1] ?? '0x' + k.toString(16)

const SHIFT = 0xe1, ALTGR = 0xe6
type Stroke = { mods: number[]; key: number; dead?: boolean }

const digits = [0x1e, 0x1f, 0x20, 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27]
const de = { keys: [0x35, ...digits, 0x2d, 0x2e, 0x2f, 0x30, 0x33, 0x34, 0x32, 0x64, 0x36, 0x37, 0x38],
  plain: '^1234567890ß´ü+öä#<,.-', shift: '°!"§$%&/()=?`Ü*ÖÄ\'>;:_', dead: '^´`' }
const us = { keys: [0x35, ...digits, 0x2d, 0x2e, 0x2f, 0x30, 0x31, 0x33, 0x34, 0x36, 0x37, 0x38],
  plain: '`1234567890-=[]\\;\',./', shift: '~!@#$%^&*()_+{}|:"<>?', dead: '' }
const deAltGr: Record<string, number> = { '²': 0x1f, '³': 0x20, '{': 0x24, '[': 0x25, ']': 0x26, '}': 0x27, '\\': 0x2d, '@': 0x14, '€': 0x08, '~': 0x30, '|': 0x64, 'µ': 0x10 }

export type Layout = 'de' | 'us'

function table(l: Layout) {
  const t = new Map<string, Stroke>([[' ', { mods: [], key: 0x2c }], ['\n', { mods: [], key: 0x28 }], ['\t', { mods: [], key: 0x2b }]])
  const d = l === 'de' ? de : us
  ;[...d.plain].forEach((c, i) => t.set(c, { mods: [], key: d.keys[i], dead: d.dead.includes(c) }))
  ;[...d.shift].forEach((c, i) => t.set(c, { mods: [SHIFT], key: d.keys[i], dead: d.dead.includes(c) }))
  for (let i = 0; i < 26; i++) {
    let c = String.fromCharCode(97 + i)
    const key = 0x04 + i
    if (l === 'de') c = c === 'y' ? 'z' : c === 'z' ? 'y' : c
    t.set(c, { mods: [], key }); t.set(c.toUpperCase(), { mods: [SHIFT], key })
  }
  if (l === 'de') for (const [c, key] of Object.entries(deAltGr)) t.set(c, { mods: [ALTGR], key })
  return t
}

/** Zerlegt Text in Tastendrücke. Zeichen ohne Taste landen in `missing`. */
export function strokes(text: string, l: Layout) {
  const t = table(l), out: Stroke[] = [], missing = new Set<string>()
  for (const c of text.replace(/\r\n?/g, '\n')) {
    const s = t.get(c)
    if (!s) { missing.add(c); continue }
    out.push(s)
    if (s.dead) out.push({ mods: [], key: 0x2c }) // Akzenttaste mit Leerzeichen abschließen
  }
  return { out, missing: [...missing] }
}
