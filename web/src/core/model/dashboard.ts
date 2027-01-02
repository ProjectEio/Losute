import type { InviteProvider, Room } from './room'

export type Profile = { Name: string; WindowsName: string; Custom: boolean; Hidden: boolean; Version: number }
export type RecentSession = {
  Subnet: string
  Access: 'system' | 'mapping'
  Active: boolean
  UpdatedAt: number
} & ({ Action: 'host'; Provider: InviteProvider } | { Action: 'join' })
export type Dashboard = {
  Servers?: string[] | null
  Update?: { Current: string; Latest: string; Checking: boolean; Offline: boolean }
  Profile: Profile
  AutoOpen: boolean
  AutoStart: boolean
  Recovering: boolean
  RecoveryError: string
  Wintun: boolean
  Android: boolean
  SettingsWarning: string
  Room: Room | null
  Recent?: RecentSession
}
