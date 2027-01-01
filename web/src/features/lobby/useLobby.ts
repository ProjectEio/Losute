import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { RecentSession } from '@/core/model/dashboard'
import type { InviteProvider } from '@/core/model/room'
import { providers, requiresLogin } from '../invitations/providers'
import { nicknameForSettings } from '../profile/profile'

function recentSummary(recent: RecentSession, android: boolean) {
  const mode = recent.Access === 'mapping' ? '反向代理' : android ? '网络隧道' : '虚拟网卡'
  const title = recent.Action === 'join' ? '上次加入' : '上次创建'
  const detail = [
    recent.Action === 'host' ? (providers[recent.Provider]?.short ?? providers.devtunnel.short) : '',
    mode,
  ]
    .filter(Boolean)
    .join(' · ')
  return { title, detail }
}

export function useLobby() {
  const { actions, state } = useControls()
  const recent = state.Recent
  const [joining, join] = useState(false)
  const [name, rename] = useState(state.Profile.Name)
  const [syncedName, setSyncedName] = useState(state.Profile.Name)
  if (syncedName !== state.Profile.Name) {
    setSyncedName(state.Profile.Name)
    rename(state.Profile.Name)
  }
  const provider: InviteProvider = 'devtunnel'
  const [code, fill] = useState('')
  const { error, report, pending, busy, connect } = useLobbyConnection(code, provider)
  const nicknameField = useRef<HTMLInputElement>(null)
  const inviteField = useRef<HTMLInputElement>(null)
  const login = !joining && requiresLogin(provider, state.Login.Connected)

  function change<T>(set: (value: T) => void) {
    return (value: T) => {
      report('')
      set(value)
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (login || busy) return
    const nickname = name.trim()
    if (!nickname) {
      nicknameField.current?.focus()
      return report('请输入昵称')
    }
    if (joining && !code.trim()) {
      inviteField.current?.focus()
      return report('请粘贴邀请码')
    }
    void connect(joining ? 'join' : 'host', nickname)
  }

  function quickReconnect() {
    if (!recent || busy) return
    if (recent.Action === 'host' && requiresLogin(provider, state.Login.Connected)) {
      join(false)
      report('')
      return
    }
    void connect('reconnect', name.trim() || state.Profile.Name)
  }

  function forgetRecent() {
    if (busy) return
    report('')
    void actions.forgetRecent()
  }

  return {
    joining,
    join: change<boolean>(join),
    name,
    rename: change<string>(rename),
    nicknameField,
    code,
    fill: change<string>(fill),
    inviteField,
    login,
    summary: recent && recentSummary(recent, state.Android),
    recovering: pending === 'recover',
    quickReconnect,
    forgetRecent,
    busy,
    submitting: pending === 'enter',
    submit,
    error,
    report,
  }
}

function useLobbyConnection(code: string, provider: InviteProvider) {
  const { actions, state, busy: dashboardBusy } = useControls()
  const recent = state.Recent
  const [error, report] = useState('')
  const [pending, setPending] = useState<'enter' | 'recover' | null>(null)
  const busy = dashboardBusy || pending !== null
  const attempted = useRef<number | null>(null)

  // Only one automatic attempt per saved session, even if polling repeats it.
  useEffect(() => {
    if (!recent?.Active || busy || attempted.current === recent.UpdatedAt) return
    let active = true
    void Promise.resolve().then(() => {
      if (!active) return
      attempted.current = recent.UpdatedAt
      setPending('recover')
      report('')
      return actions.reconnect(state.Profile.Name, report).finally(() => setPending(null))
    })
    return () => {
      active = false
    }
  }, [actions, busy, recent, state.Profile.Name])

  async function connect(action: 'host' | 'join' | 'reconnect', nickname: string) {
    if (document.activeElement instanceof HTMLInputElement) document.activeElement.blur()
    report('')
    setPending(action === 'reconnect' ? 'recover' : 'enter')
    try {
      if (nickname !== state.Profile.Name) {
        const saved = await actions.saveProfile(
          { nickname: nicknameForSettings(state.Profile, nickname) },
          report,
        )
        if (!saved) return
      }
      if (action === 'reconnect') await actions.reconnect(nickname, report)
      else if (action === 'join') await actions.join(nickname, code.trim(), report)
      else await actions.host(nickname, provider, report)
    } finally {
      setPending(null)
    }
  }

  return { error, report, pending, busy, connect }
}
