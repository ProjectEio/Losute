package portmap

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const (
	wanIP2  = "urn:schemas-upnp-org:service:WANIPConnection:2"
	wanIP1  = "urn:schemas-upnp-org:service:WANIPConnection:1"
	wanPPP1 = "urn:schemas-upnp-org:service:WANPPPConnection:1"
)

func upnpServiceRank(serviceType string) int {
	switch serviceType {
	case wanIP2:
		return 1
	case wanIP1:
		return 2
	case wanPPP1:
		return 3
	default:
		return 0
	}
}

func upnpMethodName(serviceType string) string {
	switch serviceType {
	case wanIP2:
		return "UPnP IGD2"
	case wanIP1:
		return "UPnP IGD1"
	case wanPPP1:
		return "UPnP PPP"
	default:
		return "UPnP"
	}
}

type soapReply struct {
	XMLName     xml.Name
	IP          string `xml:"NewExternalIPAddress"`
	Port        uint16 `xml:"NewReservedPort"`
	Client      string `xml:"NewInternalClient"`
	Internal    uint16 `xml:"NewInternalPort"`
	Description string `xml:"NewPortMappingDescription"`
}

func (l *Lease) serviceType() string {
	if l.service != "" {
		return l.service
	}
	return wanIP2
}

func (l *Lease) soap(ctx context.Context, action, args string) (soapReply, error) {
	var envelope struct {
		Body struct {
			Result soapReply `xml:",any"`
		}
	}
	svc := l.serviceType()
	// Only fixed action names, numeric addresses and ports are interpolated.
	payload := fmt.Sprintf(`<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body></s:Envelope>`, action, svc, args, action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.control, strings.NewReader(payload))
	if err != nil {
		return soapReply{}, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+svc+"#"+action+`"`)
	res, err := gatewayClient(l.internal.Addr(), time.Second).Do(req)
	if err != nil {
		return soapReply{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || xml.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&envelope) != nil {
		return soapReply{}, errResponse
	}
	r := envelope.Body.Result
	if r.XMLName.Local != action+"Response" || (r.XMLName.Space != "" && r.XMLName.Space != svc) {
		return soapReply{}, errResponse
	}
	return r, nil
}

func randomHighPort() uint16 {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return 20000 + binary.BigEndian.Uint16(b[:])%40000
}

// Never request a permanent mapping. Re-check ownership before renewal or
// deletion after a reboot. Supports IGD v2 (with fallback to AddPortMapping),
// IGD v1, and WANPPPConnection:1.
func (l *Lease) upnp(ctx context.Context, lifetime uint32) error {
	port := l.External.Port()
	description := fmt.Sprintf("Losute-%x", l.nonce[:6])
	if port != 0 {
		r, err := l.soap(ctx, "GetSpecificPortMappingEntry", l.upnpEntry(port))
		if err != nil || r.Client != l.internal.Addr().String() || r.Internal != l.internal.Port() || r.Description != description {
			return errResponse
		}
	}
	if lifetime == 0 {
		if port == 0 {
			return errResponse
		}
		_, err := l.soap(ctx, "DeletePortMapping", l.upnpEntry(port))
		if err == nil {
			l.Lifetime = 0
		}
		return err
	}
	r, err := l.soap(ctx, "GetExternalIPAddress", "")
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(r.IP))
	if err != nil || !publicIPv4(ip) {
		return errResponse
	}
	port, err = l.reserveUPnPPort(ctx, port, description, lifetime)
	if err != nil {
		return err
	}
	l.External = netip.AddrPortFrom(ip, port)
	l.Lifetime = time.Duration(lifetime) * time.Second
	return nil
}

func (l *Lease) upnpEntry(port uint16) string {
	proto := "UDP"
	if l.proto == 6 {
		proto = "TCP"
	}
	return fmt.Sprintf("<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>%s</NewProtocol>", port, proto)
}

// Renew the exact port we verified. Only a new lease may ask IGD v2 to
// choose a port or try the fixed-port fallback supported by older routers.
func (l *Lease) reserveUPnPPort(ctx context.Context, port uint16, description string, lifetime uint32) (uint16, error) {
	details := fmt.Sprintf(
		"<NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient>"+
			"<NewEnabled>1</NewEnabled><NewPortMappingDescription>%s</NewPortMappingDescription>"+
			"<NewLeaseDuration>%d</NewLeaseDuration>",
		l.internal.Port(), l.internal.Addr(), description, lifetime,
	)
	add := func(action string, candidate uint16) (soapReply, error) {
		return l.soap(ctx, action, l.upnpEntry(candidate)+details)
	}
	if port != 0 {
		_, err := add("AddPortMapping", port)
		return port, err
	}
	if l.serviceType() == wanIP2 {
		if grant, err := add("AddAnyPortMapping", 0); err == nil && grant.Port >= 1024 {
			return grant.Port, nil
		}
	}
	for _, candidate := range []uint16{l.internal.Port(), randomHighPort(), randomHighPort()} {
		if candidate < 1024 {
			continue
		}
		if _, err := add("AddPortMapping", candidate); err == nil {
			return candidate, nil
		}
	}
	return 0, errResponse
}
