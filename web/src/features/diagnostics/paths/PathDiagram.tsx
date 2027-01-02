import { useId } from 'react'
import type { Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'
import { Avatar } from '@/features/profile/Avatar'
import { Flower } from '@/shared/ui/Mascot'
import { rttText } from '../format'
import { labels, type Lane } from './lanes'

// Let a narrow diagram wrap the address between octets at large text sizes.
function EndpointIP({ ip }: { ip: string }) {
  const cut = ip.indexOf('.', ip.indexOf('.') + 1) + 1
  return (
    <code>
      {ip.slice(0, cut)}
      <wbr />
      {ip.slice(cut)}
    </code>
  )
}

export function PathDiagram({
  paths,
  room,
  peer,
  selected,
  onSelect,
}: {
  paths: Lane[]
  room: Room
  peer: Peer
  selected: Lane
  onSelect: (id: string) => void
}) {
  const prefix = useId()
  const height = Math.max(264, paths.length * 62 + 46)
  const curves = paths.map((path, index) => {
    const y = height / 2 + (index - (paths.length - 1) / 2) * (paths.length === 2 ? 116 : 62)
    const control = (4 * y - height / 2) / 3
    return {
      ...path,
      y,
      d: 'M 10 ' + height / 2 + ' C 30 ' + control + ', 70 ' + control + ', 90 ' + height / 2,
    }
  })

  return (
    <div className="pathMap" style={{ height }} aria-label="连接路径">
      <svg viewBox={'0 0 100 ' + height} preserveAspectRatio="none" aria-hidden>
        {curves.map(({ id, d, kind }, i) => (
          <g key={id} className={'curve ' + kind + (id === selected.id ? ' focus' : '')}>
            <defs>
              <linearGradient id={prefix + i} gradientUnits="userSpaceOnUse" x1="10" x2="90">
                <stop stopColor="var(--start)" />
                <stop offset="1" stopColor="var(--end)" />
              </linearGradient>
            </defs>
            <path className="halo" d={d} />
            <path d={d} stroke={'url(#' + prefix + i + ')'} />
            {(kind === 'main' || kind === 'second' || kind === 'active' || kind === 'via') && (
              <path d={d} className="trace" />
            )}
          </g>
        ))}
      </svg>
      <div className="endpoint self">
        <div className="medal">
          <Avatar name={room.Name} />
          <Flower />
        </div>
        <b title={room.Name}>{room.Name}</b>
        <EndpointIP ip={room.LAN.IP} />
      </div>
      <div className="endpoint other">
        <div className="medal">
          <Avatar peer={peer} />
          <Flower />
        </div>
        <b title={peer.Name}>{peer.Name}</b>
        <EndpointIP ip={peer.IP} />
      </div>
      {curves.map(({ id, kind, y, title, delay, path, hops }) => (
        <button
          key={id}
          className={'lane ' + kind}
          style={{ top: y }}
          aria-pressed={selected.id === id}
          onClick={() => onSelect(id)}
          title={
            hops
              ? labels[kind] +
                ' · ' +
                hops
                  .slice(0, -1)
                  .map((h) => h.member.Name)
                  .join(' → ')
              : (path ? labels[kind] + ' · ' : '') + title
          }
        >
          {hops ? <Avatar peer={hops[0].member} /> : <i />}
          {kind !== 'off' && <em>{labels[kind]}</em>}
          <b>{title}</b>
          {path && kind === 'off' && <span>暂停</span>}
          {delay !== undefined && <span>{rttText(delay)}</span>}
        </button>
      ))}
    </div>
  )
}
