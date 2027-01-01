import { useState } from 'react'
import { Send } from 'lucide-react'
import type { Room } from '@/core/model/room'
import { useComposer } from '@/features/messages/useComposer'
import { Select } from '../ui/Select'

export function Messages({ room: r }: { room: Room }) {
  const [id, select] = useState('')
  const peers = r.Peers
  const { text, setText, missing, submit, available } = useComposer(r, id)
  return (
    <section className="messages">
      <div className="chat">
        {!r.Messages.length ? (
          <div className="empty">暂无消息</div>
        ) : (
          r.Messages.slice()
            .reverse()
            .map((m) => (
              <div key={m.ID}>
                <small>
                  {m.From} · {m.Target ? '单播 → ' + m.Target : '全体'} ·{' '}
                  {new Date(m.Time).toLocaleTimeString()}
                </small>
                <p>{m.Text}</p>
              </div>
            ))
        )}
      </div>

      <form className="inline" onSubmit={(event) => void submit(event)}>
        <Select
          label="发送目标"
          value={id}
          onChange={select}
          options={[
            { value: '', label: '全员广播' },
            ...(missing ? [{ value: id, label: '目标已离开', disabled: true }] : []),
            ...peers.filter((p) => p.IP).map((p) => ({ value: p.ID, label: `${p.Name} · ${p.IP}` })),
          ]}
        />
        <input
          value={text}
          placeholder="输入消息"
          aria-label="输入消息"
          maxLength={350}
          onChange={(e) => setText(e.target.value)}
          required
        />
        <button className="primary" disabled={!available}>
          <Send />
          发送
        </button>
      </form>
    </section>
  )
}
