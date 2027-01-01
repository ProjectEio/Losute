import { useEffect, useRef, useState } from 'react'
import { UserRound } from 'lucide-react'
import type { Peer } from '@/core/model/network'
import { useControls } from '@/core/dashboard/controls'

type Props = { peer?: Peer; name?: string; windows?: boolean; hidden?: boolean }

function portraitId({ peer, windows, hidden }: Props) {
  if (hidden) return ''
  if (peer) return peer.HasAvatar ? peer.ID : ''
  return windows ? 'windows' : 'self'
}

function avatarInitial(label: string) {
  return Array.from(label.trim())[0]?.toUpperCase() || <UserRound />
}

export function Avatar({ peer, name, windows, hidden }: Props) {
  const label = peer?.Name || name || ''
  const {
    avatar,
    state: {
      Profile: { Version: localVersion },
    },
  } = useControls()
  const version = peer?.AvatarVersion ?? localVersion
  const id = portraitId({ peer, windows, hidden })
  const key = id + '-' + version
  const el = useRef<HTMLSpanElement>(null)
  const [picture, setPicture] = useState<{ id: string; url: string }>()
  useEffect(() => {
    if (!id || !el.current) return
    const controller = new AbortController()
    let url = ''
    // A large room needs only the portraits visible in the member list.
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (!entry?.isIntersecting) return
        observer.disconnect()
        avatar(id, controller.signal)
          .then((image) => {
            if (!image || controller.signal.aborted) return
            url = URL.createObjectURL(image)
            setPicture({ id: key, url })
          })
          .catch(() => {})
      },
      { rootMargin: '80px' },
    )
    observer.observe(el.current)
    return () => {
      observer.disconnect()
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [avatar, id, key])
  return (
    <span ref={el} aria-hidden className={'avatar tint' + (peer ? parseInt(peer.ID.slice(-2), 16) % 4 : 0)}>
      {picture?.id === key ? (
        <img src={picture.url} alt="" onError={() => setPicture(undefined)} />
      ) : (
        avatarInitial(label)
      )}
    </span>
  )
}
