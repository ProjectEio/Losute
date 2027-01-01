import type { AuthProvider } from '../model/dashboard'
import type { InviteProvider } from '../model/room'

type ProfileUpdate = { Nickname: string; HideAvatar?: boolean; Photo?: string }
export type PreferenceChange = { Wintun: boolean } | { AutoOpen: boolean }

// A chat recipient is a stable member ID. The empty ID means broadcast.
type RoomRequest =
  | { Action: 'host'; Name: string; Provider: InviteProvider }
  | { Action: 'join'; Name: string; Code: string }
  | { Action: 'reconnect'; Name?: string }
  | { Action: 'send'; Text: string; PeerID: string }
  | { Action: 'invite'; Provider: InviteProvider }
  | { Action: 'leave' | 'close_invite' | 'forget' }

export type Requests = {
  room: RoomRequest
  settings: ProfileUpdate | PreferenceChange
  login: { Provider: AuthProvider }
  logout: Record<string, never>
  quit: Record<string, never>
}
