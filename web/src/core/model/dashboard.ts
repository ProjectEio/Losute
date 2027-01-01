import type { InviteProvider, Room } from './room'

export type AuthProvider = 'microsoft' | 'github'
type LoginStatus = {
  Connected: boolean
  Provider?: AuthProvider | ''
  UserCode: string
  Error: string
  ExpiresAt: number
}
export type Profile = { Name: string; WindowsName: string; Custom: boolean; Hidden: boolean; Version: number }
export type RecentSession = {
  Subnet: string
  Access: 'system' | 'mapping'
  Active: boolean
  UpdatedAt: number
} & ({ Action: 'host'; Provider: InviteProvider } | { Action: 'join' })
export type Dashboard = {
  Update?: { Current: string; Latest: string; Checking: boolean; Offline: boolean }
  Profile: Profile
  Login: LoginStatus
  AutoOpen: boolean
  Wintun: boolean
  Android: boolean
  SettingsWarning: string
  Room: Room | null
  Recent?: RecentSession
}
