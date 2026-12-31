package service

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Proxies are the addresses whose X-Forwarded headers are believed.
type Proxies []netip.Prefix

// ParseProxies reads a comma-separated list of addresses and networks.
func ParseProxies(list string) (p Proxies, err error) {
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		network, err := netip.ParsePrefix(item)
		if err != nil {
			addr, err := netip.ParseAddr(item)
			if err != nil {
				return nil, fmt.Errorf("%q is not an IP address or a network such as 172.18.0.0/16", item)
			}
			network = netip.PrefixFrom(addr, addr.BitLen())
		}
		p = append(p, network)
	}
	return p, nil
}

func (p Proxies) trusted(addr netip.Addr) bool {
	for _, network := range p {
		if network.Contains(addr) {
			return true
		}
	}
	return false
}

func peer(r *http.Request) netip.Addr {
	addr, _ := netip.ParseAddrPort(r.RemoteAddr)
	return addr.Addr().Unmap().WithZone("")
}

// client is the nearest address that isn't a trusted proxy. What is further left in the header can be made up.
func (p Proxies) client(r *http.Request) netip.Addr {
	addr := peer(r)
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && p.trusted(addr); i-- {
		next, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		addr = next.Unmap().WithZone("")
	}
	return addr
}

func (p Proxies) https(r *http.Request) bool {
	protos := strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ",")
	return p.trusted(peer(r)) && strings.EqualFold(strings.TrimSpace(protos[len(protos)-1]), "https")
}

const (
	maxWrong   = 5
	pause      = 5 * time.Minute
	maxClients = 1000
)

// attempts counts each client's wrong codes and passwords in a row.
type attempts struct {
	now     func() time.Time
	mu      sync.Mutex
	clients map[netip.Prefix]wrongAttempts
}

type wrongAttempts struct {
	count int
	until time.Time // when they are forgotten
}

// entry finds a client's counter. The caller holds the lock.
func (a *attempts) entry(addr netip.Addr) (netip.Prefix, wrongAttempts) {
	bits := 32
	if addr.Is6() {
		bits = 64 // one home or device can use every address in such a network
	}
	key, _ := addr.Prefix(bits)
	if _, known := a.clients[key]; !known && len(a.clients) >= maxClients {
		for k, c := range a.clients {
			if !a.now().Before(c.until) {
				delete(a.clients, k)
			}
		}
		if len(a.clients) >= maxClients {
			key = netip.Prefix{} // everyone else shares one counter, so more addresses give no more attempts
		}
	}
	c := a.clients[key]
	if !a.now().Before(c.until) {
		c = wrongAttempts{}
	}
	return key, c
}

// take counts an attempt as wrong, or returns false if the client has to wait.
func (a *attempts) take(addr netip.Addr) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key, c := a.entry(addr)
	if c.count >= maxWrong {
		return false
	}
	a.clients[key] = wrongAttempts{c.count + 1, a.now().Add(pause)}
	return true
}

func (a *attempts) paused(addr netip.Addr) (until time.Time, paused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, c := a.entry(addr)
	return c.until, c.count >= maxWrong
}

// forget is for a right answer.
func (a *attempts) forget(addr netip.Addr) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key, _ := a.entry(addr)
	delete(a.clients, key)
}

func (a *attempts) forgetAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.clients)
}
