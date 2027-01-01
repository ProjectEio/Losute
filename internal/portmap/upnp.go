package portmap

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"net"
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
	// The URL is a validated private gateway IP. Do not proxy or follow redirects.
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: l.internal.Addr().AsSlice()}}
	client := http.Client{
		Timeout: time.Second,
		Transport: &http.Transport{
			DialContext:            dialer.DialContext,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 8192,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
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
	proto := "UDP"
	if l.proto == 6 {
		proto = "TCP"
	}
	port := l.External.Port()
	description := fmt.Sprintf("Losute-%x", l.nonce[:6])
	entryArgs := func(extPort uint16) string {
		return fmt.Sprintf("<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>%s</NewProtocol>", extPort, proto)
	}
	if port != 0 {
		r, err := l.soap(ctx, "GetSpecificPortMappingEntry", entryArgs(port))
		if err != nil || r.Client != l.internal.Addr().String() || r.Internal != l.internal.Port() || r.Description != description {
			return errResponse
		}
	}
	if lifetime == 0 {
		if port == 0 {
			return errResponse
		}
		_, err := l.soap(ctx, "DeletePortMapping", entryArgs(port))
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
	addMapping := func(action string, extPort uint16) (soapReply, error) {
		args := entryArgs(extPort) + fmt.Sprintf(
			"<NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>%s</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration>",
			l.internal.Port(), l.internal.Addr(), description, lifetime,
		)
		return l.soap(ctx, action, args)
	}

	if port != 0 {
		if _, err := addMapping("AddPortMapping", port); err != nil {
			return err
		}
	} else {
		var granted uint16
		if l.serviceType() == wanIP2 {
			if grant, err := addMapping("AddAnyPortMapping", 0); err == nil && grant.Port >= 1024 {
				granted = grant.Port
			}
		}
		if granted == 0 {
			candidates := []uint16{l.internal.Port(), randomHighPort(), randomHighPort()}
			for _, candidate := range candidates {
				if candidate < 1024 {
					continue
				}
				if _, err := addMapping("AddPortMapping", candidate); err == nil {
					granted = candidate
					break
				}
			}
		}
		if granted == 0 {
			return errResponse
		}
		port = granted
	}
	l.External = netip.AddrPortFrom(ip, port)
	l.Lifetime = time.Duration(lifetime) * time.Second
	return nil
}
