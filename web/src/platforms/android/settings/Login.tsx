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
  const session = useLogin()
  const { login, activeProvider, expiry, error, busy, waiting, signIn, signOut } = session
  const [confirm, ask] = useState(false)
  const panel = useRef<HTMLDivElement>(null)
  const active = login.Connected || !!login.UserCode
  useEffect(() => {
    if (login.UserCode || error) panel.current?.scrollIntoView({ block: 'nearest' })
  }, [login.UserCode, error])

  return (
    <div className="mLogin" ref={panel}>
      <LoginRow session={session} settings={settings} confirm={() => ask(true)} />
      {!active && (
        <div className="mAuthChoices">
          {authProviderOptions.map((option) => {
            const Icon = authIcons[option.value]
            return (
              <button
                type="button"
                key={option.value}
                disabled={busy}
                onClick={() => void signIn(option.value)}
              >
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

type Session = ReturnType<typeof useLogin>

function loginStatus({ login, activeProvider }: Session) {
  if (login.Connected) return `已登录${activeProvider?.label ?? '账号'}`
  if (login.UserCode) return `等待${activeProvider?.label ?? ''}浏览器授权`
  return '支持微软账号或 GitHub'
}

function LoginRow({
  session,
  settings,
  confirm,
}: {
  session: Session
  settings: boolean
  confirm: () => void
}) {
  const { login, activeProvider, busy, waiting, signOut } = session
  const SymbolIcon = activeProvider ? authIcons[activeProvider.value] : KeyRound
  return (
    <div className="mLoginRow">
      <span className="mSymbol">
        <SymbolIcon />
      </span>
      <div>
        <b>{settings ? 'Dev Tunnels' : 'Dev Tunnels 授权'}</b>
        <small className={login.Connected ? 'good' : ''}>{loginStatus(session)}</small>
      </div>
      {(login.Connected || login.UserCode) && (
        <button type="button" disabled={busy} onClick={() => (login.Connected ? confirm() : void signOut())}>
          {waiting ? <Busy /> : login.Connected ? '退出登录' : '取消授权'}
        </button>
      )}
    </div>
  )
}
