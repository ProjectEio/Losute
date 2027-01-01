import { X } from 'lucide-react'

export function StatusLine({ message, clear }: { message: string; clear?: () => void }) {
  if (!message) return null
  return (
    <div className="warning" role="alert">
      {message}
      {clear && (
        <button type="button" className="icon" aria-label="关闭提示" onClick={clear}>
          <X />
        </button>
      )}
    </div>
  )
}
