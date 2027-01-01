import type { ReactNode } from 'react'
import { Check, Copy } from 'lucide-react'
import { useCopy } from '@/shared/hooks/useCopy'
import { copyText } from '../native/channel'

export function CopyButton({
  value,
  label,
  sensitive = false,
  children,
  className = '',
}: {
  value: string
  label: string
  sensitive?: boolean
  children?: ReactNode
  className?: string
}) {
  const { copied: done, copy } = useCopy((text) => copyText(text, sensitive))
  return (
    <button
      type="button"
      className={'mCopy ' + className}
      aria-label={done ? '已复制' : label}
      disabled={!value}
      onClick={() => void copy(value)}
    >
      {children}
      {done ? <Check className="good" /> : <Copy />}
      {!children && (done ? '已复制' : label)}
    </button>
  )
}
