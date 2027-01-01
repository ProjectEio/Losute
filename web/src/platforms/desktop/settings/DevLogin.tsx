import { ExternalLink } from 'lucide-react'
import { deviceLoginUrl, useLogin } from '@/features/invitations/useLogin'

export function DevLogin() {
  const { login, busy, expiry, error, authenticate } = useLogin()
  return (
    <>
      <div className="component">
        <span>Dev Tunnels {login.Connected && <small className="good">· GitHub 已登录</small>}</span>
        <button type="button" disabled={busy} onClick={authenticate}>
          {login.Connected ? '退出登录' : login.UserCode ? '取消授权' : 'GitHub 登录'}
        </button>
      </div>
      {login.UserCode && (
        <div className="component">
          <div>
            <code>{login.UserCode}</code>
            <small> · {expiry} 前有效</small>
          </div>
          <a target="_blank" rel="noreferrer" href={deviceLoginUrl}>
            在 GitHub 输入验证码 <ExternalLink />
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
