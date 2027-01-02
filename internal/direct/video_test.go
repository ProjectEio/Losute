package direct

import (
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"losute/pkg/tunnel"
)

const videoFPS = 60

// Shape the server's encrypted uplink, including IPv4/UDP headers. All
// candidate sockets share one clock. Limit timer catch-up to one millisecond.
type videoLink struct {
	transport.Net
	mu    sync.Mutex
	next  time.Time
	bps   int64
	bytes int64
}

type videoSocket struct {
	transport.UDPConn
	link *videoLink
}

func (l *videoLink) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	c, err := l.Net.ListenUDP(network, addr)
	if err != nil {
		return nil, err
	}
	return &videoSocket{c, l}, nil
}

func (c *videoSocket) WriteTo(b []byte, addr net.Addr) (int, error) {
	l := c.link
	l.mu.Lock()
	defer l.mu.Unlock()
	n := int64(len(b) + 28)
	now := time.Now()
	if floor := now.Add(-time.Millisecond); l.next.Before(floor) {
		l.next = floor
	}
	l.next = l.next.Add(time.Duration(n * 8 * int64(time.Second) / l.bps))
	time.Sleep(time.Until(l.next))
	l.bytes += n
	return c.UDPConn.WriteTo(b, addr)
}

func (l *videoLink) total() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bytes
}

// Encode offline so codec latency never appears in the transport measurement.
// Annex B access unit delimiters preserve variable I/P frame sizes.
func videoFrames(t *testing.T, rate, buffer string) [][]byte {
	t.Helper()
	const seconds = 6
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i",
		"testsrc2=size=1280x720:rate=60", "-t", "6", "-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency",
		"-b:v", rate, "-minrate", rate, "-maxrate", rate, "-bufsize", buffer, "-g", "60",
		"-x264-params", "aud=1:nal-hrd=cbr:scenecut=0:threads=4", "-f", "h264", "pipe:1")
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	aud := []byte{0, 0, 0, 1, 9}
	frames := make([][]byte, 0, videoFPS*seconds)
	for data := raw; len(data) > 0; {
		if !bytes.HasPrefix(data, aud) {
			t.Fatal("missing H.264 access unit delimiter")
		}
		end := len(data)
		if i := bytes.Index(data[len(aud):], aud); i >= 0 {
			end = i + len(aud)
		}
		frames = append(frames, data[:end])
		data = data[end:]
	}
	if len(frames) != videoFPS*seconds {
		t.Fatalf("got %d frames", len(frames))
	}
	t.Logf("H.264 720p60 frames=%d bytes=%d payload=%.3f Mbps", len(frames), len(raw), float64(len(raw)*8)/(seconds*1e6))
	return frames
}

func videoPeers(t *testing.T, link *videoLink) (*Session, *Session) {
	t.Helper()
	opts := Options{Name: "source", Access: Mapping, LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}, iceNet: link}
	server, err := Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	opts.Name, opts.iceNet = "player", nil
	player, err := Join(t.Context(), opts, server.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(player.Close)
	waitFor(t, func() bool {
		a, b := server.Status().Peers, player.Status().Peers
		return len(a) == 1 && len(b) == 1 && a[0].Plan.Primary != "" && b[0].Plan.Primary != ""
	})
	return server, player
}

func videoTCP(t *testing.T, server, player *Session) (*net.TCPConn, net.Conn) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dst, err := dialMember(t, player, server.Status().LAN.IP, "tcp", 8080)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dst.Close() })
	deadline := time.Now().Add(25 * time.Second)
	if err = listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	src, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = src.Close() })
	if err = src.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err = dst.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return src, dst
}

func streamVideo(src *net.TCPConn, frames [][]byte, start time.Time) error {
	for i, frame := range frames {
		time.Sleep(time.Until(start.Add(time.Duration(i) * time.Second / videoFPS)))
		if _, err := src.Write(frame); err != nil {
			return err
		}
	}
	return nil
}

// LOSUTE_VIDEO=1 go test -v -count=1 -run '^TestVideo8080$' ./internal/direct
// Latency runs from the scheduled presentation tick to the last byte received,
// including producer backpressure, but excluding encoding, decoding and display.
func TestVideo8080(t *testing.T) {
	if os.Getenv("LOSUTE_VIDEO") != "1" {
		t.Skip("requires ffmpeg with libx264 and free loopback TCP port 8080")
	}
	frames := videoFrames(t, "6M", "600k")
	for _, tc := range []struct {
		name string
		mbps int64
	}{{"headroom", 12}, {"edge", 7}, {"constrained", 5}, {"reducedSource", 5}} {
		t.Run(tc.name, func(t *testing.T) {
			video := frames
			if tc.name == "reducedSource" {
				video = videoFrames(t, "4M", "400k")
			}
			n, err := newProbeNet(false)
			if err != nil {
				t.Fatal(err)
			}
			link := &videoLink{Net: n, bps: tc.mbps * 1e6}
			server, player := videoPeers(t, link)
			src, dst := videoTCP(t, server, player)
			before := link.total()
			start := time.Now()
			done := make(chan error, 1)
			go func() { done <- streamVideo(src, video, start) }()
			var buf []byte
			delays := make([]time.Duration, 0, len(video))
			size := 0
			for i, frame := range video {
				if cap(buf) < len(frame) {
					buf = make([]byte, len(frame))
				}
				buf = buf[:len(frame)]
				if _, err := io.ReadFull(dst, buf); err != nil {
					t.Fatalf("frame %d: %v", i, err)
				}
				delays = append(delays, time.Since(start)-time.Duration(i)*time.Second/videoFPS)
				if !bytes.Equal(buf, frame) {
					t.Fatalf("frame %d corrupted", i)
				}
				size += len(frame)
			}
			elapsed := time.Since(start)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			wire := link.total() - before
			if wire < int64(size) || elapsed+10*time.Millisecond < time.Duration(wire*8*int64(time.Second)/link.bps) {
				t.Fatalf("invalid shaper measurement: wire=%d payload=%d elapsed=%v", wire, size, elapsed)
			}
			tail := delays[len(delays)-1]
			slices.Sort(delays)
			tx, rx := server.Status(), player.Status()
			if len(tx.Peers) != 1 {
				t.Fatal("source disconnected")
			}
			t.Logf("cap=%d Mbps frames=%d duration=%v payload=%.2f Mbps wire=%.2f Mbps p50=%v p95=%v p99=%v tail=%v adapter_drops=%d/%d peer_drops=%d",
				tc.mbps, len(video), elapsed, float64(size*8)/elapsed.Seconds()/1e6, float64(wire*8)/elapsed.Seconds()/1e6,
				delays[len(delays)/2], delays[len(delays)*95/100], delays[len(delays)*99/100], tail, tx.LAN.AdapterDrops, rx.LAN.AdapterDrops, tx.Peers[0].Dropped)
		})
	}
}
