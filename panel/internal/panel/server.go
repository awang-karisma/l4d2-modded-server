package panel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	logLines  = 300
	lineLimit = 4096
)

type logRing struct {
	mu         sync.Mutex
	lines      [logLines]string
	next, size int
	onAdd      func(string)
}

func (l *logRing) add(line string) {
	l.mu.Lock()
	l.lines[l.next] = line
	l.next = (l.next + 1) % logLines
	if l.size < logLines {
		l.size++
	}
	cb := l.onAdd
	l.mu.Unlock()
	if cb != nil {
		cb(line)
	}
}

func (l *logRing) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines := make([]string, l.size)
	for i := range lines {
		lines[i] = l.lines[(l.next+logLines-l.size+i)%logLines]
	}
	return lines
}

type console struct {
	logs       *logRing
	stats      *statsStore
	line       []byte
	supervisor *supervisor
	child      *gameProcess
	truncated  bool
}

func (c *console) Write(data []byte) (int, error) {
	length := len(data)
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			end = len(data)
		}
		keep := min(end, lineLimit-len(c.line))
		c.line = append(c.line, data[:keep]...)
		c.truncated = c.truncated || keep < end
		if end == len(data) {
			break
		}
		c.flush()
		data = data[end+1:]
	}
	return length, nil
}

func (c *console) flush() {
	line := strings.TrimSuffix(string(c.line), "\r")
	if !c.truncated && c.supervisor != nil && c.child != nil {
		c.supervisor.observeCommandEcho(c.child, line)
	}
	if strings.HasPrefix(line, configPrefix) || strings.Contains(line, "sm_panel_config ") {
		if !c.truncated && strings.HasPrefix(line, configPrefix) && c.child != nil {
			if diagnostic := c.child.bridge.receive(line, c.supervisor, c.child).diagnostic(); diagnostic != "" {
				c.logs.add("[panel] Config bridge " + diagnostic)
			}
		}
	} else if strings.HasPrefix(line, cmdPrefix) || strings.HasPrefix(line, plyPrefix) || strings.Contains(line, "sm_panel_commands ") || strings.Contains(line, "sm_panel_players ") {
		if !c.truncated && (strings.HasPrefix(line, cmdPrefix) || strings.HasPrefix(line, plyPrefix)) && c.child != nil && c.child.commands != nil {
			c.child.commands.receive(line)
		}
	} else if strings.HasPrefix(line, statsPrefixV2) {
		if c.truncated {
			c.stats.dropped.Add(1)
		} else {
			c.stats.offer(line)
		}
	} else if line != "" {
		if c.child != nil {
			line = c.child.redactSecrets(line)
		}
		if c.supervisor != nil {
			line = c.supervisor.redact(line)
		}
		if c.truncated {
			line += " [truncated]"
		}
		c.logs.add(line)
	}
	c.line = c.line[:0]
	c.truncated = false
}

type gameProcess struct {
	cmd       *exec.Cmd
	console   *os.File
	consoleFD int
	writeMu   sync.Mutex
	done      chan struct{}
	started   time.Time
	bridge    *configBridge
	commands  *commandsBridge
	secretsMu sync.Mutex
	secrets   []string
}

func (p *gameProcess) addSecret(secret string) {
	if secret == "" {
		return
	}
	p.secretsMu.Lock()
	defer p.secretsMu.Unlock()
	p.secrets = append(p.secrets, secret, hex.EncodeToString([]byte(secret)))
}

func (p *gameProcess) redactSecrets(text string) string {
	p.secretsMu.Lock()
	defer p.secretsMu.Unlock()
	for _, secret := range p.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	return text
}

type gameStatus struct {
	State     string `json:"state"`
	PID       int    `json:"pid"`
	Uptime    int64  `json:"uptime_seconds"`
	LastError string `json:"last_error"`
	queryInfo
}
type serverEvent struct {
	name string
	data []byte
}

type supervisor struct {
	launch           launchConfig
	stats            *statsStore
	logs             logRing
	mu               sync.Mutex
	child            *gameProcess
	state, lastError string
	query            queryInfo
	rconPlayers      []PlayerInfo
	rconPassword     string

	subMu          sync.Mutex
	subscribers    map[chan serverEvent]struct{}
	cmdMu          sync.Mutex
	cachedCommands []CommandInfo
	commandsCached bool
	feedbackMu     sync.Mutex
	feedback       *commandFeedback
}

func (s *supervisor) initLogs() {
	s.logs.mu.Lock()
	if s.logs.onAdd == nil {
		s.logs.onAdd = func(line string) {
			s.broadcast("log", struct {
				Line string `json:"line"`
			}{Line: line})
		}
	}
	s.logs.mu.Unlock()
}

func (s *supervisor) subscribe() (chan serverEvent, func()) {
	s.initLogs()
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if s.subscribers == nil {
		s.subscribers = make(map[chan serverEvent]struct{})
	}
	ch := make(chan serverEvent, 64)
	s.subscribers[ch] = struct{}{}
	unsubscribe := func() {
		s.subMu.Lock()
		delete(s.subscribers, ch)
		s.subMu.Unlock()
	}
	return ch, unsubscribe
}

func (s *supervisor) subscriberCount() int {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	return len(s.subscribers)
}

func (s *supervisor) broadcast(name string, payload any) {
	var data []byte
	if raw, ok := payload.([]byte); ok {
		data = raw
	} else {
		var err error
		data, err = json.Marshal(payload)
		if err != nil {
			return
		}
	}
	ev := serverEvent{name: name, data: data}
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for ch := range s.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *supervisor) gameStatusLocked() gameStatus {
	status := gameStatus{State: s.state, LastError: s.lastError, queryInfo: s.query}
	if child := s.child; child != nil {
		status.PID = child.cmd.Process.Pid
		status.Uptime = int64(time.Since(child.started) / time.Second)
	}
	return status
}

func (s *supervisor) broadcastStatusLocked() {
	status := s.gameStatusLocked()
	s.broadcast("status", status)
}

func (s *supervisor) broadcastStatus() {
	s.mu.Lock()
	status := s.gameStatusLocked()
	s.mu.Unlock()
	s.broadcast("status", status)
}

func (s *supervisor) broadcastMods() {
	s.broadcast("mods", struct{}{})
}

func (s *supervisor) redact(text string) string {
	if s.rconPassword != "" {
		text = strings.ReplaceAll(text, s.rconPassword, "[redacted]")
		text = strings.ReplaceAll(text, hex.EncodeToString([]byte(s.rconPassword)), "[redacted]")
	}
	fields := strings.Fields(text)
	if len(fields) >= 2 && (fields[0] == "rcon_password" || fields[0] == "sv_password") {
		return fields[0] + " [redacted]"
	}
	return text
}

func (s *supervisor) consoleCommand(command string) error {
	s.initLogs()
	s.mu.Lock()
	child := s.child
	if child == nil || s.state == "stopping" || s.state == "restarting" {
		s.mu.Unlock()
		return errNotRunning
	}
	s.feedbackMu.Lock()
	s.mu.Unlock()
	defer s.feedbackMu.Unlock()
	if s.feedback != nil {
		return errCommandBusy
	}
	trimmed := strings.TrimSpace(command)
	if strings.HasPrefix(trimmed, "changelevel ") || strings.HasPrefix(trimmed, "map ") {
		s.invalidateCommands()
	}
	if err := child.write(command); err != nil {
		return err
	}
	s.logs.add("> " + child.redactSecrets(s.redact(command)))
	return nil
}

func newSupervisor(launch launchConfig, stats *statsStore) *supervisor {
	s := &supervisor{launch: launch, stats: stats, state: "stopped"}
	s.initLogs()
	s.initRCONPassword()
	return s
}

func (s *supervisor) initRCONPassword() {
	if s.rconPassword != "" {
		return
	}
	if pass := os.Getenv("RCON_PASSWORD"); pass != "" {
		s.rconPassword = pass
		return
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Errorf("generate rcon password: %w", err))
	}
	s.rconPassword = hex.EncodeToString(b[:])
}

func (s *supervisor) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.child != nil {
		return errRunning
	}
	if s.stats == nil {
		return errors.New("game configuration unavailable")
	}
	ctx := context.Background()
	complete, err := gameSetupComplete(ctx, s.stats.db)
	if err != nil {
		return errors.New("could not check game setup")
	}
	if !complete {
		return errSetupRequired
	}
	cfg, err := resolveGameConfig(ctx, s.stats.db, nil)
	if err != nil {
		return errors.New("could not load game configuration")
	}
	if len(cfg.Issues) != 0 {
		return errors.New("invalid game configuration")
	}
	settings, err := loadPublicSettingsFrom(ctx, s.stats.db)
	if err != nil {
		return errors.New("could not load public settings")
	}
	plan, err := buildGameArgs(s.launch, cfg, settings.Enabled)
	if err != nil {
		return errors.New("invalid game configuration")
	}
	s.initLogs()
	s.initRCONPassword()
	s.invalidateCommands()
	var panelAdmins []panelAdmin
	var pluginConfigs []pluginConfigOverride
	if s.stats != nil {
		var err error
		panelAdmins, err = listPanelAdmins(s.stats.db)
		if err != nil {
			return s.failStart(fmt.Errorf("load panel admins: %w", err))
		}
		pluginConfigs, err = listPluginConfigOverrides(s.stats.db)
		if err != nil {
			return s.failStart(fmt.Errorf("load plugin configs: %w", err))
		}
	}
	if err := s.launch.prepareWithState(&s.logs, panelAdmins, pluginConfigs); err != nil {
		return s.failStart(fmt.Errorf("prepare game files: %w", err))
	}
	if plan.GeneratedMOTD {
		if err := s.writePublicMOTD(settings); err != nil {
			return s.failStart(err)
		}
	}
	master, slave, masterFD, err := openConsolePTY()
	if err != nil {
		return s.failStart(fmt.Errorf("open game console: %w", err))
	}
	defer slave.Close()
	child := &gameProcess{console: master, consoleFD: masterFD, done: make(chan struct{}), started: time.Now(), bridge: &configBridge{}, commands: newCommandsBridge()}
	out := &console{logs: &s.logs, stats: s.stats, supervisor: s, child: child, line: make([]byte, 0, lineLimit)}
	child.addSecret(s.rconPassword)
	child.addSecret(cfg.Values["sv_password"])
	for i, arg := range plan.Args {
		lower := strings.ToLower(arg)
		if (lower == "+sv_password" || lower == "+rcon_password") && i+1 < len(plan.Args) {
			child.addSecret(plan.Args[i+1])
		}
		if j := strings.IndexByte(arg, '='); j >= 0 && (strings.EqualFold(arg[:j], "+sv_password") || strings.EqualFold(arg[:j], "+rcon_password")) {
			child.addSecret(arg[j+1:])
		}
	}
	s.query = queryInfo{}
	s.rconPlayers = nil
	cmd := exec.Command(s.launch.binary, plan.Args...)
	cmd.Dir = s.launch.serverDir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "PANEL_PASSWORD=") && !strings.HasPrefix(variable, "PANEL_OIDC_") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		master.Close()
		return s.failStart(err)
	}
	child.cmd = cmd
	s.child = child
	s.state, s.lastError = "running", ""
	s.broadcastStatusLocked()
	s.logs.add(fmt.Sprintf("[panel] Started game process %d", cmd.Process.Pid))
	readerDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, ptyReader{fd: child.consoleFD})
		out.flush()
		close(readerDone)
	}()
	go func() {
		err := cmd.Wait()
		_ = master.Close()
		<-readerDone
		s.mu.Lock()
		defer s.mu.Unlock()
		s.child = nil
		if s.stats != nil {
			s.stats.clearActiveSessions()
		}
		s.invalidateCommands()
		s.query = queryInfo{}
		s.rconPlayers = nil
		if s.state == "running" {
			s.state = "crashed"
			s.lastError = "Game process exited unexpectedly"
			if err != nil {
				s.lastError += ": " + err.Error()
			}
			s.logs.add("[panel] " + s.lastError)
		} else if s.state == "stopping" {
			s.state = "stopped"
		}
		close(child.done)
		s.broadcastStatusLocked()
	}()
	return nil
}

func (s *supervisor) failStart(err error) error {
	s.state, s.lastError = "crashed", "Could not start game process: "+err.Error()
	s.broadcastStatusLocked()
	s.logs.add("[panel] " + s.lastError)
	return errors.New(s.lastError)
}

func (p *gameProcess) write(command string) error {
	if strings.ContainsAny(command, "\r\n") {
		return errors.New("invalid console command")
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return writeConsole(p.consoleFD, []byte(command+"\n"), 500*time.Millisecond)
}

func (s *supervisor) stop(restart bool) error {
	s.mu.Lock()
	child := s.child
	s.invalidateCommands()
	if restart {
		s.state = "restarting"
		s.query = queryInfo{}
	} else if child != nil {
		s.state = "stopping"
		s.query = queryInfo{}
	} else {
		s.state = "stopped"
	}
	s.broadcastStatusLocked()
	s.mu.Unlock()
	if child == nil {
		return nil
	}
	if err := child.write("quit"); err != nil {
		s.logs.add("[panel] Could not send quit: " + err.Error())
	} else if waitFor(child.done, 5*time.Second) {
		return nil
	}
	s.logs.add("[panel] Sending SIGTERM to game process group")
	_ = syscall.Kill(-child.cmd.Process.Pid, syscall.SIGTERM)
	if waitFor(child.done, 3*time.Second) {
		return nil
	}
	s.logs.add("[panel] Sending SIGKILL to game process group")
	_ = syscall.Kill(-child.cmd.Process.Pid, syscall.SIGKILL)
	if waitFor(child.done, 3*time.Second) {
		return nil
	}
	return errors.New("game process did not exit after SIGKILL")
}

func waitFor(done <-chan struct{}, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

var (
	errRunning    = errors.New("game process is already running")
	errNotRunning = errors.New("game process is not running")
)

func (s *supervisor) changeMap(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.child == nil || s.state != "running" {
		return errNotRunning
	}
	s.invalidateCommands()
	return s.child.write("changelevel " + name)
}

func (s *supervisor) reloadAdmins() bool {
	s.mu.Lock()
	child := s.child
	running := child != nil && s.state == "running"
	s.mu.Unlock()
	if !running {
		return false
	}
	return child.write("sm_reloadadmins") == nil
}

func (s *supervisor) status() (gameStatus, *gameProcess) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gameStatusLocked(), s.child
}

func (s *supervisor) rconPlayersSnapshot() []PlayerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rconPlayers) == 0 {
		return nil
	}
	out := make([]PlayerInfo, len(s.rconPlayers))
	copy(out, s.rconPlayers)
	return out
}
