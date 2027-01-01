import { Component, type ReactNode } from 'react'

export function StatusScreen({ message, loading = false }: { message: string; loading?: boolean }) {
  return (
    <div className="exitScreen" role={loading ? 'status' : undefined}>
      <img src="/losute.png" width="42" alt="" />
      {message}
    </div>
  )
}

export class ErrorBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  render() {
    return this.state.failed ? <StatusScreen message="页面渲染异常，请刷新重试" /> : this.props.children
  }
}
