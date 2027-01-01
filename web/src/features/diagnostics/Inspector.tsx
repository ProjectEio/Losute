import type { Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'
import { PathMap } from './paths/PathMap'
import { TransportDetails } from './TransportDetails'
import { IceDetails } from './IceDetails'

export function Inspector({ peer, room }: { peer: Peer; room: Room }) {
  return (
    <div className="inspector">
      <PathMap peer={peer} room={room} />
      {!peer.OnDemand && (
        <>
          <TransportDetails peer={peer} />
          <IceDetails peer={peer} />
        </>
      )}
    </div>
  )
}
