import { lazy, Suspense, useState } from 'react'
import type { Client } from '@/core/api/client'
import type { Dashboard } from '@/core/model/dashboard'
import { ControlsContext, type DashboardControls } from '@/core/dashboard/controls'
import { offlineMessage, useDashboard } from '@/core/dashboard/useDashboard'
import { ProfileDialog } from '@/features/profile/ProfileDialog'
import { StatusScreen } from './StatusScreen'

// App identity comes from the local service. A narrow desktop browser must
// retain its desktop navigation regardless of its viewport or user agent.
const DesktopApp = lazy(() => import('@/platforms/desktop/DesktopApp'))
const AndroidApp = lazy(() => import('@/platforms/android/AndroidApp'))
const loading = <StatusScreen loading message="正在启动 Losute…" />

type ConnectedProps = { state: Dashboard; controls: DashboardControls }

function Connected({ state, controls }: ConnectedProps) {
  const [editing, edit] = useState(false)
  const Shell = state.Android ? AndroidApp : DesktopApp
  return (
    <ControlsContext.Provider value={{ ...controls, state, editProfile: () => edit(true) }}>
      <Shell>{editing && <ProfileDialog close={() => edit(false)} />}</Shell>
    </ControlsContext.Provider>
  )
}

export function App({ client }: { client: Client }) {
  const { phase, state, offline, controls } = useDashboard(client)
  if (phase === 'locked') return <StatusScreen message="会话已失效，请重新打开 Losute" />
  if (phase === 'exited') return <StatusScreen message="Losute 已退出" />
  if (!state) return offline ? <StatusScreen loading message={offlineMessage} /> : loading
  return (
    <Suspense fallback={loading}>
      <Connected
        key={state.Android ? state.Room?.ID || 'lobby' : 'desktop'}
        state={state}
        controls={controls}
      />
    </Suspense>
  )
}
