import { MessageCircle } from 'lucide-react'
import type { Message } from '@/core/model/room'
import { shortTime } from '@/shared/time'

export function MessageList({ messages }: { messages: Message[] }) {
  return (
    <>
      {messages.length ? (
        messages.map((m) => (
          <div key={m.ID} className={m.Mine ? 'mBubble own' : 'mBubble'}>
            <small>
              <b>{m.Mine ? '我' : m.From}</b>
              {!m.Mine && m.FromIP && <code>{m.FromIP}</code>}
              {m.Target ? (m.Mine ? '发给 ' + m.Target : '发给我') : '全员'}
              <time>{shortTime(m.Time)}</time>
            </small>
            <p>{m.Text}</p>
          </div>
        ))
      ) : (
        <div className="mChatEmpty">
          <MessageCircle />
          <b>暂无消息</b>
        </div>
      )}
    </>
  )
}
