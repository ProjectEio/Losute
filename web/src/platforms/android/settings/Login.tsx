import { useEffect, useRef, useState } from 'react'
import { ExternalLink, Github } from 'lucide-react'
import { deviceLoginUrl, useLogin } from '@/features/invitations/useLogin'
import { Confirm } from '@/shared/ui/Dialog'
import { StatusLine } from '@/shared/ui/StatusLine'
import { Busy } from '../ui/Title'
import { CopyButton } from '../ui/CopyButton'

export function Login({ settings = false }: { settings?: boolean }) {
  const { login, expiry, error, busy, waiting, authenticate } = useLogin()
  const [confirm, ask] = useState(false)
  const panel = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (login.UserCode || error) panel.current?.scrollIntoView({ block: 'nearest' })
  }, [login.UserCode, error])

  return (
    <div className="mLogin" ref={panel}>
      <div className="mLoginRow">
        <span className="mSymbol">
          <Github />
        </span>
        <div>
          <b>{settings ? 'Dev Tunnels' : 'GitHub 授权'}</b>
          <small className={login.Connected ? 'good' : ''}>
            {login.Connected ? '已登录 GitHub' : login.UserCode ? '等待浏览器授权' : '未登录'}
          </small>
        </div>
        <button type="button" disabled={busy} onClick={() => (login.Connected ? ask(true) : authenticate())}>
          {waiting ? <Busy /> : login.Connected ? '退出登录' : login.UserCode ? '取消授权' : '登录'}
        </button>
      </div>
      {login.UserCode && (
        <div className="mAuth">
          <div>
            <CopyButton label="复制验证码" value={login.UserCode} sensitive>
              <code>{login.UserCode}</code>
            </CopyButton>
            <small>{expiry} 前有效</small>
          </div>
          <a href={deviceLoginUrl} rel="noreferrer" target="_blank">
            在 GitHub 输入验证码 <ExternalLink />
          </a>
        </div>
      )}
      <StatusLine message={error} />
      {confirm && (
        <Confirm title="退出 GitHub 登录？" label="退出登录" close={() => ask(false)} accept={authenticate} />
      )}
    </div>
  )
}
