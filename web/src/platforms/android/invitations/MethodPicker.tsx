import { useState } from 'react'
import { Check, ChevronRight, Cloud, Github, type LucideIcon } from 'lucide-react'
import type { InviteProvider } from '@/core/model/room'
import { providerOptions, providers } from '@/features/invitations/providers'
import { Dialog } from '@/shared/ui/Dialog'

const icons = { cloudflared: Cloud, devtunnel: Github }

export function MethodPicker({
  value,
  pick,
  disabled,
}: {
  value: InviteProvider
  pick: (value: InviteProvider) => void
  disabled: boolean
}) {
  const [open, show] = useState(false)
  const current = providers[value]
  const CurrentIcon: LucideIcon = icons[value]
  return (
    <>
      <button
        type="button"
        className="mField mMethod"
        aria-label={'邀请方式，' + current.label}
        aria-haspopup="dialog"
        disabled={disabled}
        onClick={() => show(true)}
      >
        <CurrentIcon />
        <span>{current.label}</span>
        <ChevronRight />
      </button>
      {open && (
        <Dialog title="邀请方式" close={() => show(false)}>
          <div className="mChoiceList">
            {providerOptions.map(({ value: id, label: title }) => {
              const Icon: LucideIcon = icons[id]
              return (
                <button
                  type="button"
                  key={id}
                  aria-pressed={value === id}
                  onClick={() => {
                    pick(id)
                    show(false)
                  }}
                >
                  <span className="mSymbol">
                    <Icon />
                  </span>
                  <span>{title}</span>
                  <span className="mRadio">{value === id && <Check />}</span>
                </button>
              )
            })}
          </div>
        </Dialog>
      )}
    </>
  )
}
