package portmap

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const wanIP = "urn:schemas-upnp-org:service:WANIPConnection:2"

type soapReply struct {
	XMLName     xml.Name
	IP          string `xml:"NewExternalIPAddress"`
	Port        uint16 `xml:"NewReservedPort"`
	Client      string `xml:"NewInternalClient"`
	Internal    uint16 `xml:"NewInternalPort"`
	Description string `xml:"NewPortMappingDescription"`
}

func (l *Lease) soap(ctx context.Context, action, args string) (soapReply, error) {
	var envelope struct {
		Body struct {
			Result soapReply `xml:",any"`
		}
	}
	// Only fixed action names, numeric addresses and ports are interpolated.
	payload := fmt.Sprintf(`<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body></s:Envelope>`, action, wanIP, args, action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.control, strings.NewReader(payload))
	if err != nil {
		return soapReply{}, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+wanIP+"#"+action+`"`)
	// The URL is an explicit private IP. Do not proxy or follow redirects.
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: l.internal.Addr().AsSlice()}}
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true, MaxResponseHeaderBytes: 8192},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return soapReply{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || xml.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&envelope) != nil {
		return soapReply{}, errResponse
	}
	r := envelope.Body.Result
	if r.XMLName.Local != action+"Response" || r.XMLName.Space != wanIP {
		return soapReply{}, errResponse
	}
	return r, nil
}

// IGD v2 lets the gateway assign a free port. Never request a permanent
// mapping. Re-check ownership before renewal or deletion after a reboot.
func (l *Lease) upnp(ctx context.Context, lifetime uint32) error {
	proto := "UDP"
	if l.proto == 6 {
		proto = "TCP"
	}
	port := l.External.Port()
	args := fmt.Sprintf("<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>%s</NewProtocol>", port, proto)
	description := fmt.Sprintf("Losute-%x", l.nonce[:6])
	if port != 0 {
		r, err := l.soap(ctx, "GetSpecificPortMappingEntry", args)
		if err != nil || r.Client != l.internal.Addr().String() || r.Internal != l.internal.Port() || r.Description != description {
			return errResponse
		}
	}
	if lifetime == 0 {
		if port == 0 {
			return errResponse
		}
		_, err := l.soap(ctx, "DeletePortMapping", args)
		if err == nil {
			l.Lifetime = 0
		}
		return err
	}
	r, err := l.soap(ctx, "GetExternalIPAddress", "")
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(r.IP)
	if err != nil || !publicIPv4(ip) {
		return errResponse
	}
	action := "AddPortMapping"
	if port == 0 {
		action = "AddAnyPortMapping"
	}
	args += fmt.Sprintf("<NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>%s</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration>", l.internal.Port(), l.internal.Addr(), description, lifetime)
	grant, err := l.soap(ctx, action, args)
	if err != nil {
		return err
	}
	if port == 0 {
		port = grant.Port
		if port == 0 {
			return errResponse
		}
	}
	l.External = netip.AddrPortFrom(ip, port)
	l.Lifetime = time.Duration(lifetime) * time.Second
	return nil
}
