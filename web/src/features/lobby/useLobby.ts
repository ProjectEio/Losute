import { useRef, useState, type FormEvent } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { RecentSession } from '@/core/model/dashboard'
import { defaultProvider, providers, requiresLogin } from '../invitations/providers'
import { useLobbyConnection } from './useLobbyConnection'

function recentSummary(recent: RecentSession, android: boolean) {
  const mode = recent.Access === 'mapping' ? '反向代理' : android ? '网络隧道' : '虚拟网卡'
  const title = recent.Action === 'join' ? '上次加入' : '上次创建'
  const detail = recent.Action === 'host' ? providers[recent.Provider].short + ' · ' + mode : mode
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
  const [code, fill] = useState('')
  const { error, report, busy, connect, submitting, recovering } = useLobbyConnection()
  const nicknameField = useRef<HTMLInputElement>(null)
  const inviteField = useRef<HTMLInputElement>(null)
  const hostNeedsLogin = requiresLogin(defaultProvider, state.Login.Connected)
  const login = !joining && hostNeedsLogin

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
    const invite = code.trim()
    if (joining && !invite) {
      inviteField.current?.focus()
      return report('请粘贴邀请码')
    }
    dismissKeyboard()
    void connect(joining ? { action: 'join', nickname, code: invite } : { action: 'host', nickname })
  }

  function quickReconnect() {
    if (!recent || busy) return
    if (recent.Action === 'host' && hostNeedsLogin) {
      join(false)
      report('')
      return
    }
    dismissKeyboard()
    void connect({ action: 'reconnect', nickname: name.trim() || state.Profile.Name })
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
    recovering,
    quickReconnect,
    forgetRecent,
    busy,
    submitting,
    submit,
    error,
    report,
  }
}

function dismissKeyboard() {
  if (document.activeElement instanceof HTMLInputElement) document.activeElement.blur()
}
