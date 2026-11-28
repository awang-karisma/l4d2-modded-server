package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	rconResponseVal  int32 = 0
	rconExecCommand  int32 = 2
	rconAuthResponse int32 = 2
	rconAuth         int32 = 3
)

var (
	reHostname = regexp.MustCompile(`hostname:\s*(.+)`)
	reMap      = regexp.MustCompile(`map\s*:\s*([^\s]+)`)
	rePlayers  = regexp.MustCompile(`players\s*:\s*(\d+)\s+humans?,\s*(\d+)\s+bots?\s*\((\d+)\s+max\)`)
)

type queryInfo struct {
	Map        string `json:"map"`
	Players    int    `json:"players"`
	MaxPlayers int    `json:"max_players"`
	ServerName string `json:"server_name"`
	Reachable  bool   `json:"query_reachable"`
}

func writeRCONPacket(w io.Writer, id, packetType int32, body string) error {
	size := int32(10 + len(body))
	buf := make([]byte, 4+size)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(size))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(id))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(packetType))
	copy(buf[12:], body)
	buf[len(buf)-2] = 0
	buf[len(buf)-1] = 0
	_, err := w.Write(buf)
	return err
}

func readRCONPacket(r io.Reader) (id, packetType int32, body string, err error) {
	var sizeBuf [4]byte
	if _, err := io.ReadFull(r, sizeBuf[:]); err != nil {
		return 0, 0, "", err
	}
	size := int32(binary.LittleEndian.Uint32(sizeBuf[:]))
	if size < 10 || size > 65536 {
		return 0, 0, "", errors.New("invalid rcon packet size")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, 0, "", err
	}
	id = int32(binary.LittleEndian.Uint32(data[0:4]))
	packetType = int32(binary.LittleEndian.Uint32(data[4:8]))
	bodyBytes := data[8:]
	if idx := bytes.IndexByte(bodyBytes, 0); idx >= 0 {
		body = string(bodyBytes[:idx])
	} else {
		body = string(bodyBytes)
	}
	return id, packetType, body, nil
}

func parseStatus(output string) queryInfo {
	var info queryInfo
	if m := reHostname.FindStringSubmatch(output); len(m) > 1 {
		info.ServerName = strings.TrimRight(m[1], "\r\n")
	}
	if m := reMap.FindStringSubmatch(output); len(m) > 1 {
		info.Map = m[1]
	}
	if m := rePlayers.FindStringSubmatch(output); len(m) > 3 {
		humans, _ := strconv.Atoi(m[1])
		bots, _ := strconv.Atoi(m[2])
		maxPlayers, _ := strconv.Atoi(m[3])
		info.Players = humans + bots
		info.MaxPlayers = maxPlayers
	}
	if info.ServerName != "" && info.Map != "" {
		info.Reachable = true
	}
	return info
}

func queryRCON(ctx context.Context, target, rconPassword string) queryInfo {
	if rconPassword == "" {
		return queryInfo{}
	}
	dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		return queryInfo{}
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))

	if err := writeRCONPacket(conn, 1, rconAuth, rconPassword); err != nil {
		return queryInfo{}
	}
	for {
		respID, respType, _, err := readRCONPacket(conn)
		if err != nil {
			return queryInfo{}
		}
		if respType == rconResponseVal {
			continue
		}
		if respType == rconAuthResponse {
			if respID == -1 {
				return queryInfo{}
			}
			break
		}
		return queryInfo{}
	}

	if err := writeRCONPacket(conn, 2, rconExecCommand, "status"); err != nil {
		return queryInfo{}
	}
	_, respType, body, err := readRCONPacket(conn)
	if err != nil || respType != rconResponseVal {
		return queryInfo{}
	}
	return parseStatus(body)
}

func (s *supervisor) pollQuery(ctx context.Context, target string) {
	if target == "" {
		target = "127.0.0.1:" + s.launch.port
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		status, child := s.status()
		if child != nil && status.State == "running" {
			info := queryRCON(ctx, target, s.rconPassword)
			s.mu.Lock()
			if s.child == child && s.state == "running" {
				s.query = info
				s.broadcastStatusLocked()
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
