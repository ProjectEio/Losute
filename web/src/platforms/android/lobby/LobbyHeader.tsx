import { Pencil } from 'lucide-react'
import { useControls } from '@/core/dashboard/controls'
import { Avatar } from '@/features/profile/Avatar'

export function LobbyHeader() {
  const { state, editProfile } = useControls()
  return (
    <div className="mLobbyHead">
      <span className="mWordmark">
        <img className="mBrandMascot" alt="" aria-hidden src="/losute.png" fetchPriority="high" />
        Losute
      </span>
      <button type="button" className="mAvatarButton" onClick={editProfile} aria-label="编辑个人资料">
        <Avatar name={state.Profile.Name} />
        <Pencil />
      </button>
    </div>
  )
}
