package tunnel

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// Microsoft Dev Tunnels v2 multiplexes HTTP streams inside authenticated
// WSS. Only accept the web ingress channel for the already-bound ICE port.
// See microsoft/dev-tunnels, ts/src/connections/tunnelRelayTunnelHost.ts.
const relayProtocol = "tunnel-relay-host-v2-dev"
const frameLimit = 1 << 20
const chunkSize = 32 << 10

var errRelay = errors.New("无法识别 Dev Tunnels 托管协议")

type relay struct {
	conn net.Conn
	in   *bufio.Reader
	port uint32
	mu   sync.Mutex
}

func connectRelay(ctx context.Context, endpoint, host, token string, port int) (func() error, error) {
	headers := http.Header{}
	headers.Set("Authorization", "tunnel "+token)
	headers.Set("X-Tunnels-Host-Process-Id", host)
	ws, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: apiClient, HTTPHeader: headers, Subprotocols: []string{relayProtocol}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	if ws.Subprotocol() != relayProtocol {
		_ = ws.CloseNow()
		return nil, errRelay
	}
	conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	r := relay{conn: conn, in: bufio.NewReader(conn), port: uint32(port)}
	if err = r.register(token); err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	return func() error {
		defer func() { _ = ws.CloseNow() }()
		return r.serve(ctx)
	}, nil
}

// The SDK's WSS mode uses TLS for transport security. This is only the
// message framing inside that protected connection, never a raw SSH socket.
func (r *relay) register(token string) error {
	if _, err := io.WriteString(r.conn, "SSH-2.0-Losute_1.0\r\n"); err != nil {
		return err
	}
	line, err := r.in.ReadSlice('\n')
	if err != nil || !strings.HasPrefix(string(line), "SSH-2.0-") {
		return errRelay
	}
	type hello struct {
		Cookie                                                                                            [16]byte `sshtype:"20"`
		Kex, Keys, EncryptOut, EncryptIn, MacOut, MacIn, CompressOut, CompressIn, LanguageOut, LanguageIn string
		Follows                                                                                           bool
		Reserved                                                                                          uint32
	}
	init := hello{Kex: "none", Keys: "none", EncryptOut: "none", EncryptIn: "none", MacOut: "none", MacIn: "none", CompressOut: "none", CompressIn: "none"}
	if err = r.send(ssh.Marshal(init)); err != nil {
		return err
	}
	msg, err := r.receive()
	var remote hello
	if err != nil || ssh.Unmarshal(msg, &remote) != nil || !slices.Contains(strings.Split(remote.Kex, ","), "none") {
		return errRelay
	}
	offer := struct {
		Request string `sshtype:"80"`
		Reply   bool
		Address string
		Port    uint32
		Token   string
	}{"tcpip-forward", true, "127.0.0.1", r.port, token}
	if err = r.send(ssh.Marshal(offer)); err != nil {
		return err
	}
	for {
		msg, err = r.receive()
		if err != nil {
			return err
		}
		switch msg[0] {
		case msgIgnore, msgDebug, msgExtInfo:
			continue
		case msgRequestOK:
			return nil
		default:
			return errRelay
		}
	}
}

func (r *relay) send(payload []byte) error {
	padding := 4 + (8-(len(payload)+9)%8)%8
	b := make([]byte, len(payload)+5+padding)
	binary.BigEndian.PutUint32(b, uint32(len(b)-4))
	b[4] = byte(padding)
	copy(b[5:], payload)
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.conn.SetWriteDeadline(time.Now().Add(8 * time.Second))
	_, err := r.conn.Write(b)
	_ = r.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		_ = r.conn.Close()
	}
	return err
}

func (r *relay) receive() ([]byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r.in, header[:]); err != nil {
		return nil, err
	}
	size, pad := int(binary.BigEndian.Uint32(header[:])), int(header[4])
	if size > frameLimit || pad < 4 || size < pad+2 || (size+4)%8 != 0 {
		return nil, errRelay
	}
	b := make([]byte, size-1)
	if _, err := io.ReadFull(r.in, b); err != nil {
		return nil, err
	}
	return b[:len(b)-pad], nil
}

func (r *relay) reply(kind byte, fields ...uint32) error {
	msg := []byte{kind}
	for _, f := range fields {
		msg = binary.BigEndian.AppendUint32(msg, f)
	}
	return r.send(msg)
}
