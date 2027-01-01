import type { Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'
import { Avatar } from '@/features/profile/Avatar'
import { Flower } from '@/shared/ui/Mascot'
import { pathName, rttText } from '../format'
import type { Step } from './lanes'

export function RouteTrace({ room, hops, compact }: { room: Room; hops: Step[]; compact: boolean }) {
  function stop(member?: Peer) {
    const name = member?.Name ?? room.Name
    const ip = member?.IP ?? room.LAN.IP
    return (
      <span className="routeStop" title={name + ' · ' + ip}>
        <span className="stopFace">
          <Avatar peer={member} name={name} />
          {(!member || member === hops.at(-1)?.member) && <Flower />}
        </span>
        <b>{name}</b>
        <code>{ip}</code>
      </span>
    )
  }

  return (
    <div className={'traceLayout' + (hops.length > 4 ? ' long' : '') + (compact ? ' compact' : '')}>
      <ol className="routeTrace" aria-label="中转顺序">
        <li>{stop()}</li>
        {hops.map(({ member, Network, RTT }) => (
          <li key={member.ID}>
            <span className={'edgeInfo ' + Network.slice(0, 3)}>
              <span>{pathName(Network)}</span>
              <i aria-hidden />
              <strong>{rttText(RTT)}</strong>
            </span>
            {stop(member)}
          </li>
        ))}
      </ol>
    </div>
  )
}
