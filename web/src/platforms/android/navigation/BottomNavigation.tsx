import { ChartNoAxesCombined, MessageCircle, Network, Settings } from 'lucide-react'

const destinations = [
  ['home', '组网', Network],
  ['messages', '消息', MessageCircle],
  ['stats', '统计', ChartNoAxesCombined],
  ['settings', '设置', Settings],
] as const

export type Page = (typeof destinations)[number][0]

type Props = { page: Page; joined: boolean; unread: number; jump: (page: Page) => void }
export function BottomNavigation({ page, joined, unread, jump }: Props) {
  return (
    <nav className="mNavigation" aria-label="主导航">
      {destinations.map(([key, label, Icon]) => {
        if (!joined && (key === 'messages' || key === 'stats')) return null
        return (
          <button key={key} aria-current={page === key ? 'page' : undefined} onClick={() => jump(key)}>
            <span>
              <Icon />
              {key === 'messages' && page !== key && unread > 0 && (
                <i aria-label={unread + ' 条未读消息'}>{unread}</i>
              )}
            </span>
            {label}
          </button>
        )
      })}
    </nav>
  )
}
