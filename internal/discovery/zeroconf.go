package discovery

import (
	"context"
	"net"
	"strconv"
	"strings"

	"github.com/grandcat/zeroconf"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type ZeroconfTransport struct{}

func NewZeroconfTransport() *ZeroconfTransport { return &ZeroconfTransport{} }

func (z *ZeroconfTransport) Announce(ctx context.Context, info ServiceInfo) error {
	if err := ValidateServiceInfo(info); err != nil {
		return err
	}
	ips := append([]string(nil), info.IPs...)
	host := info.Host
	if len(ips) == 0 && host != "" {
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			ips = []string{ip.String()}
		} else {
			ips = []string{"127.0.0.1"}
		}
	}
	if host == "" && len(ips) > 0 {
		host = ips[0]
	}
	srv, err := zeroconf.RegisterProxy(info.Instance, ServiceType, "local.", info.Port, host, ips, TXTRecords(info), nil)
	if err != nil {
		return domain.Err(domain.CodeAuthorizationUnavailable)
	}
	<-ctx.Done()
	srv.Shutdown()
	return nil
}

func (z *ZeroconfTransport) Browse(ctx context.Context, service string) ([]Hint, error) {
	if service == "" {
		service = ServiceType
	}
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return nil, domain.Err(domain.CodeAuthorizationUnavailable)
	}
	entries := make(chan *zeroconf.ServiceEntry, 32)
	if err := resolver.Browse(ctx, service, "local.", entries); err != nil {
		return nil, domain.Err(domain.CodeAuthorizationUnavailable)
	}
	var hints []Hint
	for {
		select {
		case <-ctx.Done():
			return hints, nil
		case e, ok := <-entries:
			if !ok {
				return hints, nil
			}
			ips := make([]string, 0, len(e.AddrIPv4)+len(e.AddrIPv6))
			for _, ip := range e.AddrIPv4 {
				ips = append(ips, ip.String())
			}
			for _, ip := range e.AddrIPv6 {
				ips = append(ips, ip.String())
			}
			h, ok := HintFromEntry(e.Instance, e.Text, e.HostName, e.Port, ips)
			if ok {
				hints = append(hints, h)
			}
		}
	}
}

var _ = strconv.Itoa
