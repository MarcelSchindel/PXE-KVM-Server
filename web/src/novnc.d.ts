declare module '@novnc/novnc' {
  export default class RFB extends EventTarget {
    constructor(target: HTMLElement, url: string, options?: { credentials?: { username: string; password: string; target: string }; wsProtocols?: string[] })
    scaleViewport: boolean; background: string; qualityLevel: number; compressionLevel: number; focusOnClick: boolean
    focus(): void; disconnect(): void; sendCtrlAltDel(): void
    sendKey(keysym: number, code: string | null, down?: boolean): void
  }
}
