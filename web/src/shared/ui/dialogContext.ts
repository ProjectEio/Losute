import { createContext } from 'react'

// Platforms can enhance a native dialog without coupling common UI to a WebView.
export type MountDialog = (dialog: HTMLDialogElement, title: HTMLDivElement) => () => void
export const DialogMountContext = createContext<MountDialog | null>(null)
