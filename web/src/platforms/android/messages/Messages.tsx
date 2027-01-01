import { ArrowDown, Send } from 'lucide-react'
import type { Room } from '@/core/model/room'
import { useComposer } from '@/features/messages/useComposer'
import { Title, Busy } from '../ui/Title'
import { useMessageHistory } from './useMessageHistory'
import { MessageList } from './MessageList'
import { RecipientPicker } from './RecipientPicker'

type Props = {
  room: Room
  visible: boolean
  id: string
  select: (id: string) => void
  unread: number
  read: (id: number) => void
}
export function Messages({ room, visible, id, select, unread, read }: Props) {
  const peers = room.Peers
  const { history, follow, goToBottom, onScroll } = useMessageHistory(room.Messages, visible, read)
  const { target, text, setText, submit, sending, canSend } = useComposer(room, id, follow)
  return (
    <section className="mChat" hidden={!visible}>
      <Title title="消息" />
      <RecipientPicker peers={peers} id={id} target={target} select={select} />
      <div className="mHistory" ref={history} role="log" aria-label="消息记录" onScroll={onScroll}>
        <MessageList messages={room.Messages} />
      </div>
      {unread > 0 && (
        <button className="mToBottom" onClick={goToBottom}>
          <ArrowDown />
          {unread} 条新消息
        </button>
      )}
      <form className="mComposer" onSubmit={(event) => void submit(event)}>
        <input
          aria-label="输入消息"
          enterKeyHint="send"
          maxLength={350}
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={target ? '发给 ' + target.Name : id ? '请选择成员' : '发送给所有成员'}
        />
        <button
          className="primary"
          disabled={!canSend}
          aria-label="发送"
          onPointerDown={(e) => e.preventDefault()}
        >
          {sending ? <Busy /> : <Send />}
        </button>
      </form>
    </section>
  )
}
