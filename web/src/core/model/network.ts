export type Plan = {
  Primary: string
  Secondary: string
  K: number
  M: number
  Duplicate: boolean
  Cautious: boolean
}
export type Path = {
  Rate: number
  Delivery: number
  Queue: number
  Reordered: number
  Name: string
  Up: boolean
  Stalled: boolean
  RTT: number
  Loss: number
  Jitter: number
}
export type Hop = { ID: string; Network: string; RTT: number }

type IceStatus = {
  Network: string
  State: string
  Generation: number
  Migrations: number
  Local: number
  Remote: number
  LocalType: string
  RemoteType: string
  Complete: boolean
  SetupMS: number
  SentFrames: number
  ReceivedFrames: number
  PathMTU?: number
  ShardBytes?: number
  Gateway: string
  LocalMode?: NatMode
  LocalPattern?: MappingPattern
  RemoteMode?: NatMode
  LocalDelta?: number
  RemoteDelta?: number
  Strategy?: 'endpoint' | 'scan' | 'spray' | 'seq-asc' | 'seq-desc'
  PunchError?: 'sock-error' | 'stun-error' | 'local-invalid' | 'wait-peer-timeout'
}
export type MappingPattern =
  | 'stable'
  | 'single'
  | 'multi-exit'
  | 'unobserved'
  | 'incomplete'
  | 'sequential'
  | 'difference'
  | 'alternating'
  | 'irregular'
export type NatMode = 'stable' | 'variable' | 'multi-exit' | 'single'
export type Peer = {
  Plan: Plan
  Sent: number
  Received: number
  Recovered: number
  Switches: number
  HasAvatar: boolean
  AvatarVersion: number
  IP: string
  MAC: string
  OnDemand: boolean
  ICE: IceStatus[]
  Hops: Hop[]
  Backup: Hop[]
  BackupRTT: number
  ViaID: string
  ViaRTT: number
  RelayedSent: number
  RelayedReceived: number
  ID: string
  Name: string
  Paths: Path[]
  Dropped: number
}
