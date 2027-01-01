// The launch key belongs to this tab. Strip it before React starts or a
// route changes. Reloads in the same tab still have their original session.
export function takeLaunchKey() {
  const [page, key] = location.hash.slice(1).split('?')
  if (key) {
    history.replaceState(null, '', '#' + page)
    sessionStorage.setItem('losute', key)
  }
  return sessionStorage.getItem('losute') ?? ''
}
