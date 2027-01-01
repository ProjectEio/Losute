import { useEffect, useRef, useState } from 'react'
import { ExternalLink, Github, KeyRound, UserRound } from 'lucide-react'
import { authProviderOptions } from '@/features/invitations/providers'
import { useLogin } from '@/features/invitations/useLogin'
import { Confirm } from '@/shared/ui/Dialog'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Busy } from '../ui/Title'
import { CopyButton } from '../ui/CopyButton'

const authIcons = { microsoft: UserRound, github: Github }

export function Login({ settings = false }: { settings?: boolean }) {
  const { login, activeProvider, expiry, error, busy, waiting, signIn, signOut } = useLogin()
  const [confirm, ask] = useState(false)
  const panel = useRef<HTMLDivElement>(null)
  const active = login.Connected || !!login.UserCode
  useEffect(() => {
    if (login.UserCode || error) panel.current?.scrollIntoView({ block: 'nearest' })
  }, [login.UserCode, error])

  const SymbolIcon = activeProvider ? authIcons[activeProvider.value] : KeyRound
  const statusText = login.Connected
    ? `已登录${activeProvider?.label ?? '账号'}`
    : login.UserCode
      ? `等待${activeProvider?.label ?? ''}浏览器授权`
      : '支持微软账号或 GitHub'

  return (
    <div className="mLogin" ref={panel}>
      <div className="mLoginRow">
        <span className="mSymbol">
          <SymbolIcon />
        </span>
        <div>
          <b>{settings ? 'Dev Tunnels' : 'Dev Tunnels 授权'}</b>
          <small className={login.Connected ? 'good' : ''}>{statusText}</small>
        </div>
        {active && (
          <button type="button" disabled={busy} onClick={() => (login.Connected ? ask(true) : signOut())}>
            {waiting ? <Busy /> : login.Connected ? '退出登录' : '取消授权'}
          </button>
        )}
      </div>
      {!active && (
        <div className="mAuthChoices">
          {authProviderOptions.map((option) => {
            const Icon = authIcons[option.value]
            return (
              <button type="button" key={option.value} disabled={busy} onClick={() => signIn(option.value)}>
                {waiting ? <Busy /> : <Icon />}
                {option.short}
              </button>
            )
          })}
        </div>
      )}
      {login.UserCode && activeProvider && (
        <div className="mAuth">
          <div>
            <CopyButton label="复制验证码" value={login.UserCode} sensitive>
              <code>{login.UserCode}</code>
            </CopyButton>
            <small>{expiry} 前有效</small>
          </div>
          <a href={activeProvider.url} rel="noreferrer" target="_blank">
            {activeProvider.verifyText} <ExternalLink />
          </a>
        </div>
      )}
      <StatusLine message={error} />
      {confirm && (
        <Confirm
          title={`退出${activeProvider?.label ?? ''}登录？`}
          label="退出登录"
          close={() => ask(false)}
          accept={signOut}
        />
      )}
    </div>
  )
}
