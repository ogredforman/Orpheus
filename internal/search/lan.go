package search

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
)

// cgnat is carrier-grade NAT space (Tailscale, some clouds), internal but not covered by IsPrivate.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// checkPublic refuses URLs whose host is, or resolves to, a private, CGNAT, loopback, link-local,
// or unspecified address, so guild members can't make yt-dlp probe the host's own network.
// shortcut: yt-dlp re-resolves DNS and follows redirects, so rebinding or a redirect gets past
// this; accepted for a self-hosted bot, upgrade if it serves untrusted guilds.
func (s *Searcher) checkPublic(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	host := u.Hostname()
	addrs := []netip.Addr{}
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, a)
	} else if addrs, err = s.lookupHost(ctx, host); err != nil {
		return err
	}
	if len(addrs) == 0 {
		return fmt.Errorf("%s has no address", host)
	}
	for _, a := range addrs {
		a = a.Unmap()
		if a.IsPrivate() || cgnat.Contains(a) || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsUnspecified() {
			return fmt.Errorf("%s is a local network address", host)
		}
	}
	return nil
}

func (s *Searcher) lookupHost(ctx context.Context, host string) ([]netip.Addr, error) {
	if s.LookupHost != nil {
		return s.LookupHost(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}
