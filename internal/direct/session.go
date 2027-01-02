package direct

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ProjectEio/LosuteServer/channel"
	"github.com/pion/ice/v4"

	"losute/internal/direct/directory"
	"losute/internal/profile"
	"losute/pkg/route"
	"losute/pkg/tunnel"
)

type Session struct {
	book                    *directory.Book
	stopInvite              context.CancelFunc
	clock                   uint64
	seat                    directory.Record
	inviteMu                sync.Mutex
	publishMu               sync.Mutex
	profileRevision         uint64
	photoRevision           uint64
	lan                     switchboard
	routes                  routeCache
	relayFrames             relayBuffers
	batch                   route.Batch
	signal                  signalState
	lastPressure, lastRoute time.Time
	guard                   route.UplinkGuard
	backpressure            route.RelayBackpressure
	private                 *ecdh.PrivateKey
	advertSeq               uint64
	forwarded, forwardDrops int
	forwardBytes            int64
	mu                      sync.Mutex
	ctx                     context.Context
	cancel                  context.CancelFunc
	opts                    Options
	id                      string
	networkState
	invite                    Invitation
	inviteCtx                 context.Context
	publicSignal, inviteError string
	signalHTTP                int
	pendingHost               *channel.Host
	vacant                    bool
	entry                     entryRole
	entryChange               notice
	entryRetry                notice
	peers                     map[string]*peer
	messages                  []Message
	warning                   string
	wake                      notice
	fastUntil                 time.Time
	lastSignal, repairAt      time.Time
	bootstrapSpare            string
	punchSem                  chan struct{}
	workers                   sync.WaitGroup
}

func newSession(parent context.Context, o Options) (*Session, error) {
	o.Name = strings.TrimSpace(o.Name)
	if o.LoopbackOnly && len(o.Networks) == 0 {
		o.Networks = []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeTCP4}
	}
	if len(o.Avatar) > 0 && !profile.Valid(o.Avatar) {
		return nil, errors.New("头像格式无效")
	}
	if !profile.ValidName(o.Name) {
		return nil, errors.New("昵称需 1 到 24 个字符")
	}
	if o.Access != "" && o.Access != System && o.Access != Mapping {
		return nil, errors.New("无效的网络接入配置")
	}
	if len(o.Networks) == 0 {
		o.Networks = []ice.NetworkType{ice.NetworkTypeUDP6, ice.NetworkTypeUDP4, ice.NetworkTypeTCP6, ice.NetworkTypeTCP4}
	}
	s := &Session{
		profileRevision: 1, opts: o, peers: map[string]*peer{},
		wake: make(notice, 1), entryChange: make(notice, 1), entryRetry: make(notice, 1),
		punchSem: make(chan struct{}, punchConcurrency),
	}
	if err := s.configureNetwork(o); err != nil {
		return nil, err
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	s.private = key
	if s.opts.Identity == [32]byte{} {
		rand.Read(s.opts.Identity[:])
	}
	digest := sha256.Sum256(key.PublicKey().Bytes())
	s.id = hex.EncodeToString(digest[:8])
	s.ctx, s.cancel = context.WithCancel(parent)
	s.initNetwork()
	return s, nil
}

func Host(ctx context.Context, o Options, provider tunnel.Provider) (*Session, error) {
	publish := provider.Public()
	if !publish && provider != tunnel.ProviderLocal {
		return nil, errors.New("请选择可用的邀请方式")
	}
	if publish && o.LoopbackOnly {
		return nil, errors.New("本机测试模式不开放公网邀请")
	}
	if publish && o.Reopen != "" {
		i, err := ParseInvitation(o.Reopen, false, o.Servers...)
		if err != nil {
			return nil, err
		}
		return i.Join(ctx, o)
	}
	s, err := newSession(ctx, o)
	if err != nil {
		return nil, err
	}
	s.invite, err = newInvitation(o.Access == System && o.OpenDevice == nil)
	if publish && len(o.Servers) > 0 {
		s.invite.server = o.Servers[0]
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	s.book = directory.New(s.id, s.wake)
	s.invite.provider = provider
	if !publish {
		err = s.openDirectory(provider)
	}
	if err == nil {
		err = s.start()
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	s.runSession()
	return s, nil
}

func (s *Session) runSession() {
	if s.invite.provider.Public() {
		if err := s.openChannel(); err != nil {
			s.inviteError = err.Error()
		}
	}
	s.workers.Go(s.run)
}

func (i Invitation) Join(ctx context.Context, o Options) (*Session, error) {
	if i.aead == nil || (i.provider.Public() && !i.server.Valid()) {
		return nil, errors.New("请粘贴完整邀请码")
	}
	s, err := newSession(ctx, o)
	if err != nil {
		return nil, err
	}
	s.invite = i
	if err = s.start(); err != nil {
		s.Close()
		return nil, err
	}
	s.runSession()
	return s, nil
}

func (s *Session) Close() {
	// Cancel first so a pending invitation or ICE gather can finish.
	s.cancel()
	s.inviteMu.Lock()
	defer s.inviteMu.Unlock()
	s.workers.Wait()
	if s.pendingHost != nil {
		s.pendingHost.Close()
	}
}
