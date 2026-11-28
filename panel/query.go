package main

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"strconv"
	"time"
)

type queryInfo struct {
	Map        string `json:"map"`
	Players    int    `json:"players"`
	MaxPlayers int    `json:"max_players"`
	ServerName string `json:"server_name"`
	Reachable  bool   `json:"query_reachable"`
}

func queryTarget(bind, port string) string {
	addr, err := netip.ParseAddr(bind)
	p, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || p == 0 {
		return ""
	}
	addr = addr.Unmap()
	if addr == netip.IPv4Unspecified() {
		addr = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	} else if addr == netip.IPv6Unspecified() {
		addr = netip.IPv6Loopback()
	}
	return netip.AddrPortFrom(addr, uint16(p)).String()
}

func queryServer(ctx context.Context, target string) queryInfo {
	const request = "\xff\xff\xff\xffTSource Engine Query\x00"
	var reply [4096]byte
	var challenge [len(request) + 4]byte
	deadline := time.Now().Add(750 * time.Millisecond)
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(ctx, "udp", target)
	if err != nil {
		return queryInfo{}
	}
	defer conn.Close()
	if conn.SetDeadline(deadline) != nil {
		return queryInfo{}
	}
	if _, err = conn.Write([]byte(request)); err != nil {
		return queryInfo{}
	}
	for attempt := range 2 {
		n, err := conn.Read(reply[:])
		if err != nil || n == len(reply) || n < 5 || !bytes.Equal(reply[:4], []byte("\xff\xff\xff\xff")) {
			return queryInfo{}
		}
		if reply[4] != 'A' {
			return parseInfo(reply[4:n])
		}
		if n != 9 || attempt != 0 {
			return queryInfo{}
		}
		copy(challenge[:], request)
		copy(challenge[len(request):], reply[5:n])
		if _, err := conn.Write(challenge[:]); err != nil {
			return queryInfo{}
		}
	}
	return queryInfo{}
}

func parseInfo(payload []byte) queryInfo {
	if len(payload) < 2 || payload[0] != 'I' {
		return queryInfo{}
	}
	var fields [4][]byte
	payload = payload[2:]
	for i := range fields {
		var ok bool
		fields[i], payload, ok = bytes.Cut(payload, []byte{0})
		if !ok {
			return queryInfo{}
		}
	}
	// App ID, players, capacity, bots, server type, OS, visibility, and VAC.
	if len(payload) < 10 || bytes.IndexByte(payload[9:], 0) < 0 {
		return queryInfo{}
	}
	return queryInfo{Map: string(fields[1]), Players: int(payload[2]), MaxPlayers: int(payload[3]), ServerName: string(fields[0]), Reachable: true}
}

func (s *supervisor) pollQuery(ctx context.Context, target string) {
	if target == "" {
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		status, child := s.status()
		if child != nil && status.State == "running" {
			info := queryServer(ctx, target)
			s.mu.Lock()
			if s.child == child && s.state == "running" {
				s.query = info
			}
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
