import { useId } from 'react'

export function Chart({ values, color = '#4b9fe9' }: { values: number[]; color?: string }) {
  const id = useId()
  const max = Math.max(...values.filter(Number.isFinite), 1)
  const high = max * 1.1
  const w = 100
  const h = 34
  const x = (i: number) => (i * w) / Math.max(1, values.length - 1)
  const y = (v: number) => h - 2 - (v * (h - 6)) / high
  const pts = values.map((v, i) => [x(i), y(v)] as const)
  const path = pts
    .map(([px, py], i) => {
      const previous = pts[i - 1]
      if (!previous) return 'M' + px + ',' + py
      const [prevX, prevY] = previous
      const center = (prevX + px) / 2
      return 'C' + center + ',' + prevY + ' ' + center + ',' + py + ' ' + px + ',' + py
    })
    .join(' ')
  const first = pts[0]
  const last = pts.at(-1)
  return (
    <div className="spark" style={{ color }}>
      <svg viewBox={'0 0 ' + w + ' ' + h} preserveAspectRatio="none">
        <defs>
          <linearGradient id={id} x2="0" y2="1">
            <stop stopColor={color} stopOpacity=".22" />
            <stop offset="1" stopColor={color} stopOpacity=".015" />
          </linearGradient>
        </defs>
        {[0, 0.5, 1].map((n) => (
          <line
            key={n}
            x1="0"
            x2={w}
            y1={n * h}
            y2={n * h}
            stroke="#dfd9e4"
            vectorEffect="non-scaling-stroke"
            strokeDasharray="4 4"
          />
        ))}
        {first && last && (
          <>
            <path
              d={path + 'L' + last[0] + ',' + h + 'L' + first[0] + ',' + h + 'Z'}
              fill={'url(#' + id + ')'}
            />
            <path
              d={path}
              stroke={color}
              strokeWidth={1.8}
              strokeLinejoin="round"
              strokeLinecap="round"
              fill="none"
              vectorEffect="non-scaling-stroke"
            />
          </>
        )}
      </svg>
    </div>
  )
}
