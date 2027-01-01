import { createRoot } from 'react-dom/client'
import { App } from './app/App'
import { ErrorBoundary } from './app/StatusScreen'
import { createClient } from './core/api/client'
import { takeLaunchKey } from './core/api/session'
import { listenForAndroid } from './platforms/android/native/channel'
import './app/styles.css'

const client = createClient(takeLaunchKey())
const detach = listenForAndroid()
if (import.meta.hot) import.meta.hot.dispose(detach)

createRoot(document.getElementById('root')!).render(
  <ErrorBoundary>
    <App client={client} />
  </ErrorBoundary>,
)
