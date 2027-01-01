import type { Room } from '@/core/model/room'
import { observationRows } from './localNetwork'

export function Observations({ room }: { room: Room }) {
  const rows = observationRows(room.Network)
  if (!rows.length) return null
  return (
    <section className="stunReadings">
      <h2>STUN 观测</h2>
      <dl>
        {rows.map(({ transport, label, details }) => (
          <div key={transport}>
            <dt>{transport}</dt>
            <dd>
              <span>{label}</span>
              {details.length > 0 && (
                <small>
                  {details.map((item) => (
                    <span key={item}>{item}</span>
                  ))}
                </small>
              )}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  )
}
