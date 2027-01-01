export function Toggle({ on, label, toggle }: { on: boolean; label: string; toggle: () => void }) {
  return (
    <button type="button" className="toggle" role="switch" aria-checked={on} onClick={toggle}>
      {label}
      <span />
    </button>
  )
}
