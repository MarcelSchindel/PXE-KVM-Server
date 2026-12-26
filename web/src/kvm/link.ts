import { api } from '../api'

export type Stats = { rtt: number; fps: number; decode: number; buffer: number; mbit: number; lost: number; width: number; height: number }
export type LinkState = 'connecting' | 'live' | 'lost'

/** Direkte WebRTC-Verbindung vom Browser zur KVM-Box. Der Server vermittelt nur den Aufbau. */
export class KvmLink {
  private pc: RTCPeerConnection
  private hid: RTCDataChannel
  private mouse: RTCDataChannel
  private seq = 0
  private timer = 0
  private rtt = 0
  private last = { bytes: 0, frames: 0, decode: 0, jb: 0, jbn: 0, t: 0 }
  closed = false

  constructor(private machine: number, video: HTMLVideoElement, private onState: (s: LinkState, err?: string) => void, private onStats: (s: Stats) => void) {
    this.pc = new RTCPeerConnection()
    const tr = this.pc.addTransceiver('video', { direction: 'recvonly' })
    // Kein Vorpuffern: jedes Bild sofort zeigen.
    const rx = tr.receiver as RTCRtpReceiver & { jitterBufferTarget?: number | null; playoutDelayHint?: number }
    if ('jitterBufferTarget' in rx) rx.jitterBufferTarget = 0
    if ('playoutDelayHint' in rx) rx.playoutDelayHint = 0
    this.pc.ontrack = e => {
      e.track.contentHint = 'motion'
      video.srcObject = new MediaStream([e.track])
      video.play().catch(() => {})
    }
    // Tasten und Klicks kommen sicher und in Reihenfolge an, Bewegungen dürfen ausfallen.
    this.hid = this.pc.createDataChannel('hid', { ordered: true })
    this.mouse = this.pc.createDataChannel('mouse', { ordered: false, maxRetransmits: 0 })
    this.hid.binaryType = this.mouse.binaryType = 'arraybuffer'
    this.mouse.onmessage = e => {
      const v = new DataView(e.data as ArrayBuffer)
      if (v.getUint8(0) === 8) {
        const d = performance.now() - v.getFloat64(1)
        this.rtt = this.rtt ? this.rtt * 0.7 + d * 0.3 : d
      }
    }
    this.pc.onconnectionstatechange = () => {
      if (this.closed) return
      const s = this.pc.connectionState
      if (s === 'connected') this.onState('live')
      if (s === 'failed' || s === 'disconnected' || s === 'closed') { this.close(); this.onState('lost', 'Verbindung unterbrochen') }
    }
    this.start()
  }

  private async start() {
    this.onState('connecting')
    try {
      await this.pc.setLocalDescription(await this.pc.createOffer())
      await new Promise<void>(ok => {
        if (this.pc.iceGatheringState === 'complete') return ok()
        const t = setTimeout(ok, 800)
        this.pc.onicegatheringstatechange = () => { if (this.pc.iceGatheringState === 'complete') { clearTimeout(t); ok() } }
      })
      const a = await api<{ sdp: string }>('POST', `/machines/${this.machine}/offer`, { sdp: this.pc.localDescription!.sdp })
      if (this.closed) return
      await this.pc.setRemoteDescription({ type: 'answer', sdp: a.sdp })
      this.timer = window.setInterval(() => this.poll(), 1000)
      setTimeout(() => {
        if (!this.closed && this.pc.connectionState !== 'connected') {
          this.close(); this.onState('lost', 'Keine direkte Verbindung zur KVM-Box. Ist ihr UDP-Port aus diesem Netz erreichbar?')
        }
      }, 12000)
    } catch (e) {
      if (!this.closed) { this.close(); this.onState('lost', e instanceof Error ? e.message : String(e)) }
    }
  }

  private async poll() {
    if (this.mouse.readyState === 'open') {
      const b = new DataView(new ArrayBuffer(9))
      b.setUint8(0, 8); b.setFloat64(1, performance.now())
      this.mouse.send(b.buffer)
    }
    const l = this.last
    for (const s of (await this.pc.getStats()).values()) {
      if (s.type !== 'inbound-rtp' || s.kind !== 'video') continue
      const dt = (s.timestamp - l.t) / 1000, df = (s.framesDecoded ?? 0) - l.frames, dn = (s.jitterBufferEmittedCount ?? 0) - l.jbn
      if (l.t && dt > 0) {
        this.onStats({
          rtt: this.rtt, fps: Math.round(df / dt), decode: df ? ((s.totalDecodeTime - l.decode) / df) * 1000 : 0,
          buffer: dn ? ((s.jitterBufferDelay - l.jb) / dn) * 1000 : 0, mbit: ((s.bytesReceived - l.bytes) * 8) / dt / 1e6,
          lost: s.packetsLost ?? 0, width: s.frameWidth ?? 0, height: s.frameHeight ?? 0,
        })
      }
      this.last = { t: s.timestamp, bytes: s.bytesReceived, frames: s.framesDecoded ?? 0, decode: s.totalDecodeTime ?? 0, jb: s.jitterBufferDelay ?? 0, jbn: s.jitterBufferEmittedCount ?? 0 }
    }
  }

  private send(ch: RTCDataChannel, b: number[]) {
    if (ch.readyState === 'open' && !(ch === this.mouse && ch.bufferedAmount > 4096)) ch.send(new Uint8Array(b))
  }
  private pos(x: number, y: number) {
    const X = Math.round(Math.max(0, Math.min(1, x)) * 32767), Y = Math.round(Math.max(0, Math.min(1, y)) * 32767)
    return [X >> 8, X & 255, Y >> 8, Y & 255]
  }
  private next() { const n = ++this.seq; return [(n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255] }

  key(usage: number, down: boolean) { this.send(this.hid, [1, usage, down ? 1 : 0]) }
  move(x: number, y: number) { this.send(this.mouse, [2, ...this.next(), ...this.pos(x, y)]) }
  buttons(mask: number, x: number, y: number) { this.send(this.hid, [3, ...this.next(), mask, ...this.pos(x, y)]) }
  wheel(d: number) { this.send(this.hid, [5, Math.max(-127, Math.min(127, d)) & 255]) }
  releaseAll() { this.send(this.hid, [6]) }
  moveBy(dx: number, dy: number) { this.send(this.mouse, [7, (dx >> 8) & 255, dx & 255, (dy >> 8) & 255, dy & 255]) }
  buttonsRel(mask: number) { this.send(this.hid, [9, mask]) }

  async tap(keys: number[], hold = 30) {
    keys.forEach(k => this.key(k, true))
    await new Promise(r => setTimeout(r, hold))
    ;[...keys].reverse().forEach(k => this.key(k, false))
    await new Promise(r => setTimeout(r, 12))
  }

  close() {
    if (this.closed) return
    this.releaseAll()
    this.closed = true
    clearInterval(this.timer)
    this.pc.close()
  }
}
