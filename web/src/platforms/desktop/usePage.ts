import { useEffect, useState } from 'react'
import { useControls } from '@/core/dashboard/controls'

const currentPage = () => (location.hash === '#settings' ? 'settings' : 'room')
export function usePage() {
  const [page, setPage] = useState(currentPage)
  const { clearError, refresh } = useControls()
  useEffect(() => {
    function change() {
      setPage(currentPage())
      clearError()
      void refresh()
    }
    window.addEventListener('hashchange', change)
    return () => window.removeEventListener('hashchange', change)
  }, [clearError, refresh])
  return page
}
