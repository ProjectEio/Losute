package settings

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func BenchmarkPreferenceToggle(b *testing.B) {
	p := Defaults()
	update := []byte(`{"AutoOpen":false}`)
	b.ReportAllocs()
	for b.Loop() {
		next := p
		if err := json.Unmarshal(update, &next); err != nil {
			b.Fatal(err)
		}
		if err := next.validate(); err != nil {
			b.Fatal(err)
		}
		data, err := json.Marshal(next)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(len(data)), "bytes/settings")
	}
}

func TestEditPreservesSnapshot(t *testing.T) {
	p := Defaults()
	p.Nickname = "alpha"
	p.Photo = []byte{2, 3}
	for _, input := range []string{`{"STUN":[],"Port":0}`, `{"Photo":"Zg=="}`} {
		got, err := p.Edit(strings.NewReader(input))
		if err == nil || got.ProfileChanged(p) || len(got.STUN) == 0 || !bytes.Equal(p.Photo, []byte{2, 3}) {
			t.Fatal("failed edit mutated previous settings")
		}
	}
	next, err := p.Edit(strings.NewReader(`{"Nickname":"  beta ","STUN":[]}`))
	if err != nil || !p.ProfileChanged(next) || next.Nickname != "beta" || len(next.TCPServers()) != 0 || p.Nickname != "alpha" || !p.STUN.IsZero() {
		t.Fatal("edit leaked into previous settings", err)
	}
}
