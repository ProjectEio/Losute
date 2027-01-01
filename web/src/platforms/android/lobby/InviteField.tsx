import type { RefObject } from 'react'
import { ClipboardPaste, KeyRound, X } from 'lucide-react'
import { pasteInvite } from '../native/channel'

type Props = {
  input: RefObject<HTMLInputElement | null>
  code: string
  change: (value: string) => void
  report: (message: string) => void
}
export function InviteField({ input, code, change, report }: Props) {
  async function paste() {
    try {
      const text = await pasteInvite()
      if (text) change(text)
      else report('剪贴板中没有完整的 Losute 邀请码')
    } catch {
      input.current?.focus()
      report('请长按输入框粘贴邀请码')
    }
  }
  return (
    <div className="mFormRow">
      <label htmlFor="mInvite">邀请码</label>
      <div className="mField">
        <KeyRound />
        <input
          ref={input}
          id="mInvite"
          type="text"
          inputMode="text"
          required
          autoComplete="off"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          enterKeyHint="go"
          value={code}
          onChange={(e) => change(e.target.value)}
          placeholder="粘贴邀请码"
        />
        {code ? (
          <button
            type="button"
            className="icon"
            aria-label="清空邀请码"
            onClick={() => {
              change('')
              input.current?.focus()
            }}
          >
            <X />
          </button>
        ) : (
          <button type="button" className="bare" onClick={() => void paste()}>
            <ClipboardPaste />
            粘贴
          </button>
        )}
      </div>
    </div>
  )
}
