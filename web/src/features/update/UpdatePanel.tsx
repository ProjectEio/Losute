import { useState } from 'react'
import { Download, RefreshCw, X } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import type { Dashboard } from '@/core/model/dashboard'

type Props = { notice?: boolean; hidden?: boolean; saveUpdate?: () => Promise<string> }

export function UpdatePanel(props: Props) {
  const { state } = useControls()
  const [hidden, dismiss] = useState(() => sessionStorage.getItem('losute-update-dismissed'))
  const info = state.Update
  if (props.hidden || !info || (props.notice && (!info.Latest || hidden === info.Latest))) return null
  function hide() {
    const version = info?.Latest ?? ''
    sessionStorage.setItem('losute-update-dismissed', version)
    dismiss(version)
  }
  return <Panel {...props} info={info} hide={hide} />
}

type Details = NonNullable<Dashboard['Update']>

function description(info: Details, pending: boolean, message: string) {
  if (info.Checking) return '正在检查更新…'
  if (pending) return '正在处理…'
  if (message) return message
  if (info.Offline) return '暂时无法连接更新服务'
  return info.Latest ? '当前版本 v' + info.Current : '已是最新版本'
}

function Panel({ notice, saveUpdate, info, hide }: Props & { info: Details; hide: () => void }) {
  const { update, refresh } = useControls()
  const [pending, setPending] = useState(false)
  const [message, setMessage] = useState('')
  const { Current: current, Latest: latest, Checking: checking } = info

  async function run(download: boolean) {
    setMessage('')
    setPending(true)
    try {
      await update(download ? 'download' : 'check')
      if (download) {
        if (saveUpdate) await saveUpdate()
        setMessage(saveUpdate ? 'APK 校验通过，请选择保存位置' : '校验通过，已交给浏览器下载')
      } else await refresh()
    } catch (error) {
      setMessage(error instanceof Error ? error.message : '更新失败，请重试')
    } finally {
      setPending(false)
    }
  }

  const summary = latest ? '可更新至 v' + latest : 'Losute v' + current
  const action = latest ? '下载并校验' : '检查更新'
  const busy = pending || checking
  return (
    <div className={notice ? 'updatePanel updateNotice' : 'updatePanel'}>
      <div role="status">
        <b>{summary}</b>
        <small>{description(info, pending, message)}</small>
      </div>
      <button type="button" disabled={busy} onClick={() => void run(!!latest)}>
        {latest ? <Download /> : <RefreshCw />}
        {action}
      </button>
      {notice && (
        <button type="button" className="icon" aria-label="稍后提醒" disabled={busy} onClick={hide}>
          <X />
        </button>
      )}
    </div>
  )
}
