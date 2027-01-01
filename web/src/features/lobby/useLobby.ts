import { useRef, useState, type FormEvent } from 'react'
import { useControls } from '@/core/dashboard/controls'
import type { RecentSession } from '@/core/model/dashboard'
import { providers } from '../invitations/providers'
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
  const [chosen, choose] = useState('')
  const servers = state.Servers ?? []
  const server = servers.includes(chosen) ? chosen : servers[0]
  const { error, report, busy, connect, submitting, recovering } = useLobbyConnection()
  const nicknameField = useRef<HTMLInputElement>(null)
  const inviteField = useRef<HTMLInputElement>(null)

  function change<T>(set: (value: T) => void) {
    return (value: T) => {
      report('')
      set(value)
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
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
    void connect(
      joining
        ? { action: 'join', nickname, code: invite }
        : { action: 'host', nickname, server: servers.length > 1 ? server : undefined },
    )
  }

  function quickReconnect() {
    if (!recent || busy) return
    dismissKeyboard()
    void connect({ action: 'reconnect', nickname: name.trim() || state.Profile.Name })
  }

  function forgetRecent() {
    if (busy) return
    report('')
    void actions.forgetRecent()
  }

  return {
    servers,
    server,
    choose,
    joining,
    join: change<boolean>(join),
    name,
    rename: change<string>(rename),
    nicknameField,
    code,
    fill: change<string>(fill),
    inviteField,
    reopen: () => {
      if (!busy && name.trim() && code.trim())
        void connect({ action: 'host', nickname: name.trim(), code: code.trim() })
    },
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
