import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { AppShell } from '@/app/AppShell'
import { SparProvider } from '@/app/SparContext'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createDockStore } from '@/features/dock/dockStore'
import { defaultTransport } from '@/transport'
import './styles.css'

const { transport, desktop } = defaultTransport()
const clusters = createClusterStore(transport)
void clusters.getState().start()
const dock = createDockStore(transport, clusters)

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <SparProvider transport={transport} clusters={clusters} dock={dock}>
      <AppShell clusters={clusters} desktop={desktop} />
    </SparProvider>
  </StrictMode>,
)

// Configure the bundled Monaco off the startup path (no CDN).
void import('@/lib/monaco')
