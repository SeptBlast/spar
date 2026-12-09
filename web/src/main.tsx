import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { AppShell } from '@/app/AppShell'
import { SparProvider } from '@/app/SparContext'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createDockStore } from '@/features/dock/dockStore'
import { usePortForwards } from '@/features/portforward/portForwardStore'
import { useAppSettings } from '@/features/settings/appSettings'
import { startWorkspacePersistence } from '@/state/workspace'
import { defaultTransport } from '@/transport'
import './styles.css'

const { transport, desktop } = defaultTransport()
const clusters = createClusterStore(transport)
void clusters.getState().start()
usePortForwards.getState().start(transport)
const dock = createDockStore(transport, clusters)
// Restore the saved layout before the first render; sessions never auto-reconnect.
startWorkspacePersistence(dock)
// Log buffer size and metrics interval; defaults stay if this fails.
transport.call('GetSettings').then((s) => useAppSettings.getState().apply(s), () => {})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <SparProvider transport={transport} clusters={clusters} dock={dock}>
      <AppShell clusters={clusters} desktop={desktop} />
    </SparProvider>
  </StrictMode>,
)

// Configure the bundled Monaco off the startup path (no CDN).
void import('@/lib/monaco')
