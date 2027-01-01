import { useEffect, useId, useRef, useState } from 'react'
import { Check, ChevronDown } from 'lucide-react'

type SelectOption<T extends string> = { value: T; label: string; disabled?: boolean }

type Props<T extends string> = {
  value: T
  options: readonly SelectOption<T>[]
  onChange: (value: T) => void
  disabled?: boolean
  label?: string
  leading?: React.ReactNode
}

export function Select<T extends string>({ value, options, onChange, disabled, label, leading }: Props<T>) {
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const root = useRef<HTMLDivElement>(null)
  const listId = useId()
  const selectedIndex = Math.max(
    0,
    options.findIndex((o) => o.value === value),
  )
  const current = options[selectedIndex]

  useEffect(() => {
    if (!open) return
    function onPointer(e: PointerEvent) {
      if (!root.current?.contains(e.target as Node)) setOpen(false)
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
      }
    }
    document.addEventListener('pointerdown', onPointer)
    document.addEventListener('keydown', onKey, true)
    return () => {
      document.removeEventListener('pointerdown', onPointer)
      document.removeEventListener('keydown', onKey, true)
    }
  }, [open])

  function openMenu() {
    setActive(selectedIndex)
    setOpen(true)
  }

  function choose(opt: SelectOption<T>) {
    if (opt.disabled) return
    setOpen(false)
    if (opt.value !== value) onChange(opt.value)
  }

  function onKeyDown(e: React.KeyboardEvent) {
    if (disabled) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      if (!open) {
        openMenu()
        return
      }
      const delta = e.key === 'ArrowDown' ? 1 : -1
      setActive((i) => (i + delta + options.length) % options.length)
    } else if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      if (!open) openMenu()
      else if (options[active]) choose(options[active])
    } else if (e.key === 'Tab') {
      setOpen(false)
    }
  }

  return (
    <div ref={root} className="selectBox">
      <button
        type="button"
        className="selectTrigger"
        role="combobox"
        aria-expanded={open}
        aria-haspopup="listbox"
        aria-controls={open ? listId : undefined}
        aria-activedescendant={open && options[active] ? listId + '-' + active : undefined}
        aria-label={label}
        disabled={disabled}
        onClick={() => (open ? setOpen(false) : openMenu())}
        onKeyDown={onKeyDown}
      >
        {leading}
        <span className="selectValue">{current?.label ?? value}</span>
        <ChevronDown className={'selectChevron' + (open ? ' open' : '')} />
      </button>
      {open && (
        <ul id={listId} className="selectMenu" role="listbox" aria-label={label}>
          {options.map((opt, idx) => {
            const isSelected = opt.value === value
            const isActive = idx === active
            return (
              <li
                key={opt.value}
                id={listId + '-' + idx}
                role="option"
                aria-selected={isSelected}
                aria-disabled={opt.disabled || undefined}
                className={
                  'selectOption' +
                  (isSelected ? ' selected' : '') +
                  (isActive ? ' active' : '') +
                  (opt.disabled ? ' disabled' : '')
                }
                onPointerEnter={() => !opt.disabled && setActive(idx)}
                onClick={() => choose(opt)}
              >
                <span>{opt.label}</span>
                {isSelected && <Check />}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
