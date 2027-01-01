import './hero.css'

type Props = {
  name: string
  joining: boolean
  tunnel: boolean
  android: boolean
}

export function MeshHero({ name, joining, tunnel, android }: Props) {
  const mode = tunnel ? (android ? '网络隧道' : '虚拟网卡') : '反向代理'
  const route = tunnel ? '10.0.x.0/24' : '127.0.0.1'
  return (
    <div className="meshHero" aria-hidden>
      <div className="heroPill">
        <i className="heroDot" />
        <b>{name || '本机'}</b>
        <span className="heroDiv" />
        <span>{mode}</span>
        <code>{route}</code>
      </div>
      <h1 className="heroTitle">
        {joining ? (
          <>
            输入邀请码
            <span className="heroAccent pink">即时入网</span>
          </>
        ) : (
          <>
            一键建立
            <span className="heroAccent sky">直连网络</span>
          </>
        )}
      </h1>
    </div>
  )
}
