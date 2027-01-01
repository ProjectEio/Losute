import { useMemo } from 'react'
import type { AuthProvider } from '../model/dashboard'
import type { InviteProvider, PortShare } from '../model/room'
import type { PreferenceChange, Requests } from '../api/requests'

type Report = (message: string) => void
type ProfileChange = { nickname: string; hidden?: boolean; photo?: string }
export type Submit = <K extends Exclude<keyof Requests, 'quit'>>(
  path: K,
  body: Requests[K],
  onError?: Report,
) => Promise<boolean>

// Views use named operations. Only this module assembles the Go action
// payloads, including the explicit empty member ID for a broadcast.
export function useActions(submit: Submit, setPreference: (change: PreferenceChange) => Promise<boolean>) {
  return useMemo(
    () => ({
      saveProfile: ({ nickname, hidden, photo }: ProfileChange, report?: Report) =>
        submit('settings', { Nickname: nickname, HideAvatar: hidden, Photo: photo }, report),
      setSystemAccess: (enabled: boolean) => setPreference({ Wintun: enabled }),
      setAutoOpen: (enabled: boolean) => setPreference({ AutoOpen: enabled }),
      login: (provider: AuthProvider, report?: Report) => submit('login', { Provider: provider }, report),
      logout: (report?: Report) => submit('logout', {}, report),
      host: (name: string, provider: InviteProvider, report?: Report) =>
        submit('room', { Action: 'host', Name: name, Provider: provider }, report),
      join: (name: string, code: string, report?: Report) =>
        submit('room', { Action: 'join', Name: name, Code: code }, report),
      reconnect: (name?: string, report?: Report) =>
        submit('room', { Action: 'reconnect', Name: name }, report),
      forgetRecent: () => submit('room', { Action: 'forget' }),
      invite: (provider: InviteProvider, report?: Report) =>
        submit('room', { Action: 'invite', Provider: provider }, report),
      closeInvite: (report?: Report) => submit('room', { Action: 'close_invite' }, report),
      leave: () => submit('room', { Action: 'leave' }),
      openPort: (share: PortShare, report: Report) =>
        submit('room', { Action: 'open_port', ...share }, report),
      closePort: (share: PortShare, report: Report) =>
        submit('room', { Action: 'close_port', PeerID: share.PeerID, ListenPort: share.ListenPort }, report),
      send: (text: string, id: string) => submit('room', { Action: 'send', Text: text, PeerID: id }),
    }),
    [submit, setPreference],
  )
}
