import { createContext, useContext } from 'react'
import type { Dashboard } from '../model/dashboard'
import type { useDashboard } from './useDashboard'

export type DashboardControls = ReturnType<typeof useDashboard>['controls']

type Controls = DashboardControls & {
  state: Dashboard
  editProfile: () => void
}

export const ControlsContext = createContext<Controls | null>(null)

export function useControls() {
  const controls = useContext(ControlsContext)
  if (!controls) throw Error('Missing dashboard controls')
  return controls
}
