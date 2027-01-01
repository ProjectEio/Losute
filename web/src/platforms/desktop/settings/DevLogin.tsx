import { ExternalLink } from 'lucide-react'
import { authProviderOptions } from '@/features/invitations/providers'
import { useLogin } from '@/features/invitations/useLogin'

export function DevLogin() {
  const { login, activeProvider, busy, expiry, error, signIn, signOut } = useLogin()
  const active = login.Connected || !!login.UserCode
  return (
    <>
      <div className="component">
        <span>
          Dev Tunnels{' '}
          {login.Connected && <small className="good">· {activeProvider?.label ?? '账号'}已登录</small>}
        </span>
        {active ? (
          <button type="button" disabled={busy} onClick={() => void signOut()}>
            {login.Connected ? '退出登录' : '取消授权'}
          </button>
        ) : (
          <div className="loginActions">
            {authProviderOptions.map((option) => (
              <button
                type="button"
                key={option.value}
                disabled={busy}
                onClick={() => void signIn(option.value)}
              >
                {option.short}
              </button>
            ))}
          </div>
        )}
      </div>
      {login.UserCode && activeProvider && (
        <div className="component">
          <div>
            <code>{login.UserCode}</code>
            <small> · {expiry} 前有效</small>
          </div>
          <a target="_blank" rel="noreferrer" href={activeProvider.url}>
            {activeProvider.verifyText} <ExternalLink />
          </a>
        </div>
      )}
      {error && (
        <div role="alert" className="warning">
          {error}
        </div>
      )}
    </>
  )
}
