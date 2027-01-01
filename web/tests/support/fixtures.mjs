export const invite = 'https://losute-demo-8080.devtunnels.ms#' + '1234'.repeat(11)
export function member(index) {
  return {
    ID: String(index),
    IP: '10.0.255.' + index,
    Name: 'Android',
    MAC: '',
    Plan: { Primary: 'udp4' },
    Paths: [],
    ICE: [],
    Hops: [],
    Backup: [],
  }
}
export function message(ID) {
  return { ID, Time: 1000, From: 'Android', FromIP: '10.0.255.2', Text: '消息 ' + ID, Mine: false }
}
export function network() {
  const noData = { Pattern: '', Samples: 0, Replies: 0, Changes: 0, Exits: 0 }
  const unavailable = { Available: false, DefaultRoute: false, Gateways: 0, DHCPServers: 0 }
  return {
    ID: 'test',
    Name: 'Android',
    Access: 'mapping',
    Provider: 'devtunnel',
    LAN: {
      IP: '10.0.255.1',
      Subnet: '10.0.255.0/24',
      Adapter: 'test',
      AdapterDrops: 0,
      Unicast: 0,
      Unknown: 0,
      Broadcasts: 0,
      Received: 0,
      Suppressed: 0,
      Copies: 0,
      Saved: 0,
      Fanout: 0,
      Unchanged: 0,
      Polls: 1,
      Letters: 0,
    },
    Network: {
      Known: false,
      RoutesKnown: false,
      IPv4: { ...unavailable },
      IPv6: { ...unavailable },
      DHCPGateways: 0,
      UDP4: { Pattern: 'stable', Samples: 2, Replies: 2, Exits: 1, Changes: 0 },
      UDP6: { ...noData },
      TCP4: { ...noData },
      TCP6: { ...noData },
    },
    Forwarded: 0,
    ForwardDrops: 0,
    ForwardBytes: 0,
    ActiveServices: 0,
    Code: '',
    PublicSignal: '',
    InviteError: '',
    Warning: '',
    Peers: [member(2), member(3)],
    Messages: [],
  }
}

export function withDiscovery() {
  const room = network()
  room.Network = {
    ...room.Network,
    Known: true,
    RoutesKnown: true,
    IPv4: { Available: true, DefaultRoute: true, Gateways: 1, DHCPServers: 1 },
    IPv6: { Available: true, DefaultRoute: false, Gateways: 0, DHCPServers: 0 },
    DHCPGateways: 1,
    UDP4: { Pattern: 'multi-exit', Samples: 3, Replies: 4, Exits: 2, Changes: 3 },
    TCP4: {
      Pattern: 'difference',
      Samples: 2,
      Delta: -2,
      Replies: 2,
      Exits: 1,
      Changes: 0,
    },
  }
  return room
}
