package panel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const configPrefix = "[L4D2CFG/1]"

const (
	bridgeReplyTimeout        = 1200 * time.Millisecond
	bridgeStartupReplyTimeout = 30 * time.Second
	bridgeLateReplyGrace      = time.Minute
)

func validConfigValue(v string) bool {
	if len(v) > 127 || !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

type configReply struct{ name, status, value string }
type configBridge struct {
	mu                 sync.Mutex
	op                 sync.Mutex
	pending            map[string]chan configReply
	lateStartupReplies map[string]time.Time
	ready              bool
	runtimeReady       bool
	phase              configBridgePhase
	applying           int
	live               map[string]string
	lastError          string
	queued             map[string]bool
	workerRunning      bool
	passwordApplied    bool
	passwordValue      string
}

type configBridgePhase uint8

const (
	configBridgeStartup configBridgePhase = iota
	configBridgeRuntime
)

type bridgeFrameStatus uint8

const (
	bridgeFrameAccepted bridgeFrameStatus = iota
	bridgeFrameInvalid
	bridgeFrameUnknown
	bridgeFrameLateStartup
)

func (s bridgeFrameStatus) diagnostic() string {
	switch s {
	case bridgeFrameInvalid:
		return "invalid reply metadata"
	case bridgeFrameUnknown:
		return "unknown reply metadata"
	case bridgeFrameLateStartup:
		return "late startup reply"
	default:
		return ""
	}
}

func (b *configBridge) receive(line string, s *supervisor, child *gameProcess) bridgeFrameStatus {
	switch line {
	case configPrefix + " ready startup":
		b.mu.Lock()
		b.ready = true
		b.runtimeReady = false
		b.phase = configBridgeStartup
		b.applying++
		b.live = nil
		b.lastError = ""
		b.mu.Unlock()
		go s.applyConfig(child)
		return bridgeFrameAccepted
	case configPrefix + " ready runtime", configPrefix + " ready":
		b.mu.Lock()
		b.ready = true
		b.runtimeReady = true
		if b.applying == 0 {
			b.phase = configBridgeRuntime
		}
		b.mu.Unlock()
		s.kickConfigQueue(child)
		return bridgeFrameAccepted
	}
	f := strings.Fields(line)
	if len(f) != 5 || f[0] != configPrefix || len(f[1]) != 32 {
		return bridgeFrameInvalid
	}
	if _, err := hex.DecodeString(f[1]); err != nil || strings.ToLower(f[1]) != f[1] {
		return bridgeFrameInvalid
	}
	entry, allowed := gameEntry(f[2])
	if (!allowed || !entry.runtime) && f[2] != "rcon_password" {
		return bridgeFrameUnknown
	}
	if f[3] != "ok" && f[3] != "missing" && f[3] != "denied" && f[3] != "invalid" {
		return bridgeFrameUnknown
	}
	value := ""
	if f[4] != "-" {
		raw, err := hex.DecodeString(f[4])
		if err != nil || !validConfigValue(string(raw)) {
			return bridgeFrameInvalid
		}
		value = string(raw)
	}
	b.mu.Lock()
	ch := b.pending[f[1]]
	if ch == nil {
		if expires, late := b.lateStartupReplies[f[1]]; late && time.Now().Before(expires) {
			b.mu.Unlock()
			return bridgeFrameLateStartup
		}
		b.mu.Unlock()
		return bridgeFrameUnknown
	}
	b.mu.Unlock()
	select {
	case ch <- configReply{f[2], f[3], value}:
	default:
	}
	return bridgeFrameAccepted
}
func (s *supervisor) configCommand(child *gameProcess, action, name, value string) (string, error) {
	b := child.bridge
	b.mu.Lock()
	ready, phase := b.ready, b.phase
	b.mu.Unlock()
	if !ready {
		return "", errors.New("configuration bridge unavailable or not ready")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	nonce := hex.EncodeToString(raw[:])
	ch := make(chan configReply, 1)
	b.mu.Lock()
	if b.pending == nil {
		b.pending = map[string]chan configReply{}
	}
	b.pending[nonce] = ch
	b.mu.Unlock()
	timeout := bridgeReplyTimeout
	if phase == configBridgeStartup {
		timeout = bridgeStartupReplyTimeout
	}
	timedOut := false
	defer func() {
		b.mu.Lock()
		delete(b.pending, nonce)
		if phase == configBridgeStartup && timedOut {
			if b.lateStartupReplies == nil {
				b.lateStartupReplies = map[string]time.Time{}
			}
			b.lateStartupReplies[nonce] = time.Now().Add(bridgeLateReplyGrace)
		}
		for nonce, expires := range b.lateStartupReplies {
			if time.Now().After(expires) {
				delete(b.lateStartupReplies, nonce)
			}
		}
		b.mu.Unlock()
	}()
	if action == "set" && (name == "sv_password" || name == "rcon_password") {
		child.addSecret(value)
	}
	encoded := hex.EncodeToString([]byte(value))
	if encoded == "" {
		encoded = "-"
	}
	command := "sm_panel_config " + nonce + " " + action + " " + name
	if action == "set" {
		command += " " + encoded
	}
	s.mu.Lock()
	if s.child != child || s.state != "running" {
		s.mu.Unlock()
		return "", errNotRunning
	}
	err := child.write(command)
	s.mu.Unlock()
	if err != nil {
		return "", errors.New("could not send configuration command")
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case reply := <-ch:
		if reply.name != name {
			return "", errors.New("invalid bridge response")
		}
		if reply.status != "ok" {
			return "", fmt.Errorf("%s: %s", name, reply.status)
		}
		return reply.value, nil
	case <-child.done:
		return "", errNotRunning
	case <-timer.C:
		timedOut = true
		return "", fmt.Errorf("%s: configuration bridge timed out", name)
	}
}
func (s *supervisor) applyConfig(child *gameProcess) {
	b := child.bridge
	b.op.Lock()
	defer b.op.Unlock()
	cfg, err := resolveGameConfig(context.Background(), s.stats.db, nil)
	if err == nil {
		err = s.pushValues(child, runtimeConfigValues(cfg))
	}
	if s.rconPassword != "" {
		if !validConfigValue(s.rconPassword) {
			if err == nil {
				err = errors.New("invalid rcon_password value")
			}
		} else if _, e := s.configCommand(child, "set", "rcon_password", s.rconPassword); e != nil && err == nil {
			err = e
		}
	}
	b.mu.Lock()
	b.applying--
	if b.applying == 0 && b.runtimeReady {
		b.phase = configBridgeRuntime
	}
	if err != nil {
		b.lastError = err.Error()
	} else {
		b.lastError = ""
	}
	b.mu.Unlock()
	s.kickConfigQueue(child)
}
func (s *supervisor) pushValues(child *gameProcess, values map[string]string) error {
	var failures []string
	for _, entry := range gameConfigRegistry {
		name := entry.key
		value, present := values[name]
		if !entry.runtime || !present {
			continue
		}
		actual, err := s.configCommand(child, "set", name, value)
		if err != nil {
			failures = append(failures, err.Error())
			if errors.Is(err, errNotRunning) || strings.Contains(err.Error(), "timed out") {
				break
			}
			continue
		}
		child.bridge.mu.Lock()
		if name == "sv_password" {
			child.bridge.passwordApplied = true
			child.bridge.passwordValue = value
		} else {
			if child.bridge.live == nil {
				child.bridge.live = map[string]string{}
			}
			child.bridge.live[name] = actual
		}
		child.bridge.mu.Unlock()
		if name != "sv_password" && actual != value {
			failures = append(failures, name+": readback differs from desired value")
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}
func (p *panel) bridgeStatus() (bridge, message string, live map[string]string) {
	bridge = "offline"
	live = map[string]string{}
	if p.game == nil {
		return bridge, message, live
	}
	status, child := p.game.status()
	if child != nil && status.State == "running" {
		bridge = "waiting"
		if strings.EqualFold(os.Getenv("INSTALL_SOURCEMOD"), "false") || time.Since(child.started) > 15*time.Second {
			bridge = "unavailable"
		}
		child.bridge.mu.Lock()
		if child.bridge.ready {
			bridge = "ready"
			if child.bridge.applying > 0 || child.bridge.workerRunning || len(child.bridge.queued) > 0 {
				bridge = "waiting"
			}
		}
		if child.bridge.lastError != "" && !child.bridge.workerRunning && child.bridge.applying == 0 {
			bridge = "error"
			message = child.bridge.lastError
		}
		for n, v := range child.bridge.live {
			live[n] = v
		}
		child.bridge.mu.Unlock()
	}
	return bridge, message, live
}
