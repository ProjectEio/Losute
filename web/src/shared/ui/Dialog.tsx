import { useContext, useEffect, useRef, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { DialogMountContext } from './dialogContext'

export function Dialog({
  title,
  close,
  children,
}: {
  title: string
  close: () => void
  children: ReactNode
}) {
  const mount = useContext(DialogMountContext)
  const ref = useRef<HTMLDialogElement>(null)
  const titleRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    const detach = mount?.(dialog, titleRef.current!)
    return () => {
      detach?.()
      dialog.close()
    }
  }, [mount])
  return (
    <dialog
      ref={ref}
      aria-label={title}
      onCancel={(e) => {
        // React bubbles a nested dialog's cancel event to its parent.
        e.stopPropagation()
        close()
      }}
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) close()
      }}
    >
      <div className="dialogContent">
        <div ref={titleRef} className="panelTitle">
          <h2>{title}</h2>
          <button type="button" aria-label="关闭" className="icon" onClick={close}>
            <X />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  )
}

export function Confirm({
  title,
  close,
  accept,
  label = '确认',
}: {
  title: string
  close: () => void
  accept: () => Promise<unknown>
  label?: string
}) {
  return (
    <Dialog title={title} close={close}>
      <footer>
        <button onClick={close}>取消</button>
        <button
          className="danger"
          onClick={() => {
            close()
            void accept()
          }}
        >
          {label}
        </button>
      </footer>
    </Dialog>
  )
}
