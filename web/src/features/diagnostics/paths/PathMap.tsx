import { useEffect, useMemo, useState } from 'react'
import type { Peer } from '@/core/model/network'
import type { Room } from '@/core/model/room'
import { lanes } from './lanes'
import { PathDiagram } from './PathDiagram'
import { RouteTrace } from './RouteTrace'
import { PathMetrics } from './PathMetrics'

export function PathMap({ peer, room }: { peer: Peer; room: Room }) {
  const [chosen, choose] = useState('')
  const paths = useMemo(() => lanes(peer, room), [peer, room])
  const [history, update] = useState<Record<string, number[]>>({})
  useEffect(() => {
    update((last) => {
      const next: Record<string, number[]> = {}
      for (const { id, delay } of paths) {
        if (delay) next[id] = [...(last[id] || []).slice(-59), delay]
      }
      return next
    })
  }, [paths])
  const selected =
    paths.find((p) => p.id === chosen) || paths.find((p) => p.kind === 'main' || p.kind === 'via') || paths[0]

  return (
    <>
      {(!selected.hops || paths.length > 1) && (
        <PathDiagram
          paths={paths}
          selected={selected}
          room={room}
          peer={peer}
          onSelect={(id) => choose(chosen === id ? '' : id)}
        />
      )}
      {selected.hops && <RouteTrace room={room} hops={selected.hops} compact={paths.length > 1} />}
      <PathMetrics selected={selected} points={history[selected.id] || []} peer={peer} />
    </>
  )
}
