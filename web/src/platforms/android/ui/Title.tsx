import type { ReactNode } from 'react'
import { ArrowLeft, LoaderCircle } from 'lucide-react'
import { Flower } from '@/shared/ui/Mascot'

export function Title({ title, back, children }: { title: string; back?: () => void; children?: ReactNode }) {
  return (
    <div className="mTitle">
      {back ? (
        <button className="icon" onClick={back} aria-label="返回">
          <ArrowLeft />
        </button>
      ) : (
        <Flower />
      )}
      <h1>{title}</h1>
      {children}
    </div>
  )
}

export function Busy() {
  return <LoaderCircle className="mBusy" aria-hidden />
}
