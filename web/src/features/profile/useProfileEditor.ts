import { useState, type ChangeEvent, type FormEvent } from 'react'
import { useControls } from '@/core/dashboard/controls'
import { thumbnail } from './thumbnail'
import { nicknameForSettings } from './profile'

export function useProfileEditor(close: () => void) {
  const {
    state: { Profile: profile },
    actions,
    busy,
  } = useControls()
  const [name, setName] = useState(profile.Name)
  const [hidden, hide] = useState(profile.Hidden)
  const [photo, preview] = useState<string>()
  const [error, report] = useState('')
  const [reading, read] = useState(false)

  const disabled = busy || reading
  const restore = () => {
    setName(profile.WindowsName)
    preview('')
    hide(false)
    report('')
  }

  async function choosePhoto(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    if (!file) return
    e.target.value = ''
    report('')
    read(true)
    try {
      preview(await thumbnail(file))
      hide(false)
    } catch (err) {
      report(err instanceof DOMException ? '无法读取图片' : String((err as Error).message))
    } finally {
      read(false)
    }
  }
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (disabled) return
    const nickname = name.trim()
    if (!nickname) return report('请输入昵称')
    // Untouched, reset and replaced have distinct meanings to the service.
    const picture = photo === undefined ? undefined : photo.split(',')[1] || ''
    if (
      await actions.saveProfile(
        { nickname: nicknameForSettings(profile, nickname), hidden, photo: picture },
        report,
      )
    )
      close()
  }
  return {
    name,
    setName,
    hidden,
    hide,
    photo,
    error,
    disabled,
    restore,
    choosePhoto,
    submit,
    useDefault: photo === '' || (profile.Hidden && !profile.Custom),
  }
}
