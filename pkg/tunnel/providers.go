// Package tunnel identifies the invitation mode. Only test runs bind a local listener.
package tunnel

type Provider string

const (
	ProviderLocal  Provider = "local"
	ProviderServer Provider = "server"
)

func (p Provider) Public() bool { return p == ProviderServer }
