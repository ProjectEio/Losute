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

function useDropdown() {
  const [open, setOpen] = useState(false)
  const root = useRef<HTMLDivElement>(null)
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

  return { root, open, setOpen }
}

function nextOption<T extends string>(options: readonly SelectOption<T>[], from: number, delta: number) {
  for (let step = 1; step <= options.length; step++) {
    const index = (from + step * delta + options.length) % options.length
    const option = options[index]
    if (option && !option.disabled) return option.value
  }
  return undefined
}

export function Select<T extends string>({ value, options, onChange, disabled, label, leading }: Props<T>) {
  const { root, open, setOpen } = useDropdown()
  const listId = useId()
  // A member can disappear or move while the user is navigating the list.
  const [activeValue, setActive] = useState<T>()
  const active = options.findIndex((option) => option.value === activeValue)
  const current = options.find((option) => option.value === value) ?? options[0]

  function openMenu() {
    setActive(current?.value)
    setOpen(true)
  }

  function choose(opt: SelectOption<T>) {
    if (opt.disabled) return
    setOpen(false)
    if (opt.value !== value) onChange(opt.value)
  }

  function onKeyDown(e: React.KeyboardEvent) {
    if (e.key === 'Tab') return setOpen(false)
    if (!['ArrowDown', 'ArrowUp', 'Enter', ' '].includes(e.key)) return
    e.preventDefault()
    if (!open) return openMenu()
    if (e.key === 'Enter' || e.key === ' ') {
      if (options[active]) choose(options[active])
      return
    }
    const delta = e.key === 'ArrowDown' ? 1 : -1
    const start = active < 0 && delta < 0 ? 0 : active
    setActive(nextOption(options, start, delta))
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
                onPointerEnter={() => !opt.disabled && setActive(opt.value)}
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
