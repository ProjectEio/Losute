import type { MappingPattern, Peer } from './network'

export type InviteProvider = 'server'

export type MappingObservation = {
  Pattern: MappingPattern | 'pending' | ''
  Samples: number
  Replies: number
  Exits: number
  Changes: number
  Delta?: number
}

export type StackCapabilities = {
  Available: boolean
  DefaultRoute: boolean
  Gateways: number
  DHCPServers: number
}

export type LocalNetwork = {
  Known: boolean
  RoutesKnown: boolean
  IPv4: StackCapabilities
  IPv6: StackCapabilities
  DHCPGateways: number
  UDP4: MappingObservation
  UDP6: MappingObservation
  TCP4: MappingObservation
  TCP6: MappingObservation
}

export type Message = {
  ID: number
  From: string
  FromIP: string
  Target: string
  Text: string
  Time: number
  Mine: boolean
}
export type PortProtocol = 'both' | 'tcp' | 'udp'
export type PortShare = {
  PeerID: string
  ListenPort: number
  TargetPort: number
  Protocol: PortProtocol
}

export type Room = {
  Shares?: PortShare[]
  LocalIPs?: string[]
  LAN: {
    Adapter: string
    AdapterError: string
    AdapterDrops: number
    Subnet: string
    IP: string
    MAC: string
    Broadcast: string
    Polls: number
    Unchanged: number
    Letters: number
    Unicast: number
    Unknown: number
    Broadcasts: number
    Copies: number
    Saved: number
    Suppressed: number
    Fanout: number
    Received: number
  }
  Network: LocalNetwork
  UplinkGuard: boolean
  Forwarded: number
  ForwardDrops: number
  ForwardBytes: number
  ID: string
  Name: string
  Code: string
  ServingInvite: boolean
  Provider: InviteProvider
  Warning: string
  InviteError: string
  PublicSignal:
    | ''
    | 'opening'
    | 'retrying'
    | 'checking'
    | 'ready'
    | 'dns'
    | 'timeout'
    | 'unreachable'
    | 'http-error'
    | 'protocol'
    | 'invalid'
  SignalHTTP?: number
  Access: 'system' | 'mapping'
  ActiveServices: number
  Peers: Peer[]
  Messages: Message[]
}
