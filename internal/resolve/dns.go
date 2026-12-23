// Copyright (C) 2026 LongLanky
// SPDX-License-Identifier: GPL-3.0-or-later

// Package resolve looks up A/AAAA records via user-specified DNS servers
// or the system resolver.
package resolve

import (
	"context"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

const timeout = 3 * time.Second

var port uint16 = 53 // replaced by tests

// maxCNAMEChase is how many CNAME hops to follow when a server returns
// only a CNAME without glue records.
const maxCNAMEChase = 8

// Domain resolves domain to a de-duplicated, sorted set of addresses.
// With resolvers, each server is queried directly (no /etc/hosts or search
// domains); otherwise the system resolver is used.
func Domain(domain string, resolvers []netip.Addr, wantA, wantAAAA bool) []netip.Addr {
	drs := DomainDetailed(domain, resolvers, wantA, wantAAAA)
	out := make([]netip.Addr, 0, len(drs))
	for _, r := range drs {
		out = append(out, r.Addr)
	}
	return out
}

// Result is one resolved address plus the resolver that produced it
// (zero = system resolver).
type Result struct {
	Addr     netip.Addr
	Resolver netip.Addr
}

// DomainDetailed is like Domain but also reports, for each address, which
// resolver returned it. In resolvers a zero address is the system resolver,
// and so is an empty list. When several resolvers return the same address,
// the one listed first wins.
func DomainDetailed(domain string, resolvers []netip.Addr, wantA, wantAAAA bool) []Result {
	type lookup struct {
		resolver netip.Addr
		qtype    uint16
		addrs    []netip.Addr
	}
	var lookups []lookup
	for _, r := range orSystem(resolvers) {
		if wantA {
			lookups = append(lookups, lookup{resolver: r, qtype: dns.TypeA})
		}
		if wantAAAA {
			lookups = append(lookups, lookup{resolver: r, qtype: dns.TypeAAAA})
		}
	}
	var wg sync.WaitGroup
	for i := range lookups {
		wg.Go(func() {
			l := &lookups[i]
			if l.resolver.IsValid() {
				l.addrs = query(domain, l.resolver, l.qtype)
			} else {
				l.addrs = querySystem(domain, l.qtype)
			}
		})
	}
	wg.Wait()
	seen := map[netip.Addr]bool{}
	out := []Result{}
	for _, l := range lookups {
		for _, a := range l.addrs {
			if !seen[a] {
				seen[a] = true
				out = append(out, Result{Addr: a, Resolver: l.resolver})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Addr.Less(out[j].Addr) })
	return out
}

// orSystem makes the default explicit: no resolvers means the system one,
// which is the zero address.
func orSystem(resolvers []netip.Addr) []netip.Addr {
	if len(resolvers) == 0 {
		return []netip.Addr{{}}
	}
	return resolvers
}

func querySystem(domain string, qtype uint16) []netip.Addr {
	network := "ip4"
	if qtype == dns.TypeAAAA {
		network = "ip6"
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	addrs, _ := net.DefaultResolver.LookupNetIP(ctx, network, domain)
	for i, a := range addrs {
		addrs[i] = a.Unmap()
	}
	return addrs
}

// Hostname is one reverse-DNS name plus the resolver that produced it (zero
// = system resolver).
type Hostname struct {
	Name     string
	Resolver netip.Addr
}

// PTR looks up reverse DNS (PTR) hostnames for addr with trailing dots
// stripped, sorted by name. Servers are queried directly (chasing CNAMEs for
// RFC 2317 delegations); as in DomainDetailed, no resolvers means the system
// resolver and the one listed first wins.
func PTR(addr netip.Addr, resolvers []netip.Addr) []Hostname {
	clean := addr.Unmap().WithZone("")
	if !clean.IsValid() {
		return nil
	}
	arpa, err := dns.ReverseAddr(clean.String())
	if err != nil {
		return nil
	}
	resolvers = orSystem(resolvers)
	names := make([][]string, len(resolvers))
	var wg sync.WaitGroup
	for i, r := range resolvers {
		wg.Go(func() {
			if r.IsValid() {
				names[i] = queryPTR(arpa, r)
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			names[i], _ = net.DefaultResolver.LookupAddr(ctx, clean.String())
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	var out []Hostname
	for i, r := range resolvers {
		for _, name := range names[i] {
			name = strings.TrimRight(strings.TrimSpace(name), ".")
			if key := strings.ToLower(name); name != "" && !seen[key] {
				seen[key] = true
				out = append(out, Hostname{Name: name, Resolver: r})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func query(domain string, server netip.Addr, qtype uint16) []netip.Addr {
	var out []netip.Addr
	exchange(domain, server, qtype, func(rr dns.RR) bool {
		switch v := rr.(type) {
		case *dns.A:
			if qtype == dns.TypeA {
				if a, ok := netip.AddrFromSlice(v.A); ok {
					out = append(out, a.Unmap())
					return true
				}
			}
		case *dns.AAAA:
			if qtype == dns.TypeAAAA {
				if a, ok := netip.AddrFromSlice(v.AAAA); ok {
					out = append(out, a)
					return true
				}
			}
		}
		return false
	})
	return out
}

func queryPTR(arpa string, server netip.Addr) []string {
	var out []string
	exchange(arpa, server, dns.TypePTR, func(rr dns.RR) bool {
		if v, ok := rr.(*dns.PTR); ok {
			out = append(out, v.Ptr)
			return true
		}
		return false
	})
	return out
}

func exchange(fqdn string, server netip.Addr, qtype uint16, collect func(dns.RR) bool) {
	addr := netip.AddrPortFrom(server.WithZone(""), port).String()
	exchangeAddr(fqdn, addr, qtype, collect)
}

func exchangeAddr(fqdn, addr string, qtype uint16, collect func(dns.RR) bool) {
	c := &dns.Client{Timeout: timeout}
	name := dns.Fqdn(fqdn)
	for chase := 0; chase <= maxCNAMEChase; chase++ {
		m := new(dns.Msg)
		m.SetQuestion(name, qtype)
		resp, _, err := c.Exchange(m, addr)
		if err == nil && resp.Truncated {
			c.Net = "tcp"
			resp, _, err = c.Exchange(m, addr)
		}
		if err != nil || resp == nil || resp.Rcode != dns.RcodeSuccess {
			return
		}
		var cname string
		got := false
		for _, rr := range resp.Answer {
			if collect(rr) {
				got = true
				continue
			}
			if v, ok := rr.(*dns.CNAME); ok && cname == "" {
				cname = v.Target
			}
		}
		if got || cname == "" || strings.EqualFold(cname, name) {
			return
		}
		// Server gave only a CNAME: follow it on the same server.
		name = cname
		c.Net = ""
	}
}
