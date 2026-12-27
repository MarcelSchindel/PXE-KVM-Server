import '@fontsource-variable/archivo/index.css'
import './style.css'
import { createRoot } from 'react-dom/client'
import { App } from './App'

createRoot(document.getElementById('root')!).render(<App />)

// iOS verkleinert die Seite nicht, wenn die Bildschirmtastatur aufgeht. So bleibt die Konsole trotzdem sichtbar.
const vv = window.visualViewport
if (vv) {
  const fit = () => { document.documentElement.style.setProperty('--vh', `${vv.height}px`); if (vv.scale === 1) scrollTo(0, 0) }
  vv.addEventListener('resize', fit); fit()
}
