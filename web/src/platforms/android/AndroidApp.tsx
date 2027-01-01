import type { ReactNode } from 'react'
import { useControls } from '@/core/dashboard/controls'
import { DialogMountContext } from '@/shared/ui/dialogContext'
import { StatusLine } from '@/shared/ui/StatusLine'
import { mountSheet } from './native/sheet'
import { saveUpdate } from './native/channel'
import { UpdatePanel } from '@/features/update/UpdatePanel'
import { BottomNavigation } from './navigation/BottomNavigation'
import { useNavigation } from './navigation/useNavigation'
import { Lobby } from './lobby/Lobby'
import { Preferences } from './settings/Preferences'
import { NetworkHome } from './network/NetworkHome'
import { NetworkStats } from './network/NetworkStats'
import { PeerDetails } from './network/PeerDetails'
import { Messages } from './messages/Messages'
import './index.css'

export default function AndroidApp({ children }: { children: ReactNode }) {
  const {
    state: { Room: room },
    clearError,
    warning,
    dismissWarning,
  } = useControls()
  const { stage, page, jump, inspect, peer, target, select, unread, read } = useNavigation(room, clearError)
  const homeVisible = page === 'home' && !peer
  // Keep lobby and chat mounted across tabs so their forms and scroll
  // positions survive. App remounts the whole shell on room changes.
  return (
    <DialogMountContext.Provider value={mountSheet}>
      <div className="androidApp">
        <UpdatePanel notice hidden={page === 'settings'} saveUpdate={saveUpdate} />
        <StatusLine message={warning} clear={dismissWarning} />
        <div ref={stage} className="mStage">
          <section className="mScroll mHome" hidden={!homeVisible} aria-label="组网">
            {room ? <NetworkHome room={room} inspect={inspect} visible={homeVisible} /> : <Lobby />}
          </section>
          {peer && room && (
            <PeerDetails
              room={room}
              peer={peer}
              back={() => inspect('')}
              send={() => {
                select(peer.ID)
                jump('messages')
              }}
            />
          )}
          {room && (
            <Messages
              room={room}
              visible={page === 'messages'}
              id={target}
              select={select}
              unread={unread}
              read={read}
            />
          )}
          {room && page === 'stats' && <NetworkStats room={room} />}
          {page === 'settings' && <Preferences />}
        </div>

        {!peer && <BottomNavigation page={page} joined={!!room} unread={unread} jump={jump} />}
        {children}
      </div>
    </DialogMountContext.Provider>
  )
}
