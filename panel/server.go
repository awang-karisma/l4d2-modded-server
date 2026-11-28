package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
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
}

func (l *logRing) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines[l.next] = line
	l.next = (l.next + 1) % logLines
	if l.size < logLines {
		l.size++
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
	secrets    []string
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
	if strings.HasPrefix(line, configPrefix) || strings.Contains(line, "sm_panel_config ") {
		if !c.truncated && strings.HasPrefix(line, configPrefix) && c.child != nil {
			if diagnostic := c.child.bridge.receive(line, c.supervisor, c.child).diagnostic(); diagnostic != "" {
				c.logs.add("[panel] Config bridge " + diagnostic)
			}
		}
	} else if strings.HasPrefix(line, statsPrefix) {
		if c.truncated {
			c.stats.dropped.Add(1)
		} else {
			c.stats.offer(line)
		}
	} else if line != "" {
		for _, secret := range c.secrets {
			line = strings.ReplaceAll(line, secret, "[redacted]")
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
}

type gameStatus struct {
	State     string `json:"state"`
	PID       int    `json:"pid"`
	Uptime    int64  `json:"uptime_seconds"`
	LastError string `json:"last_error"`
	queryInfo
}

type supervisor struct {
	launch           launchConfig
	stats            *statsStore
	logs             logRing
	mu               sync.Mutex
	child            *gameProcess
	state, lastError string
	query            queryInfo
	rconPassword     string
}

func newSupervisor(launch launchConfig, stats *statsStore) *supervisor {
	s := &supervisor{launch: launch, stats: stats, state: "stopped"}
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
	s.initRCONPassword()
	if err := s.launch.prepare(&s.logs); err != nil {
		return s.failStart(fmt.Errorf("prepare game files: %w", err))
	}
	master, slave, masterFD, err := openConsolePTY()
	if err != nil {
		return s.failStart(fmt.Errorf("open game console: %w", err))
	}
	defer slave.Close()
	child := &gameProcess{console: master, consoleFD: masterFD, done: make(chan struct{}), started: time.Now(), bridge: &configBridge{}}
	out := &console{logs: &s.logs, stats: s.stats, supervisor: s, child: child, line: make([]byte, 0, lineLimit)}
	if s.rconPassword != "" {
		out.secrets = append(out.secrets, s.rconPassword, hex.EncodeToString([]byte(s.rconPassword)))
	}
	if secret := os.Getenv("SV_PASSWORD"); secret != "" {
		out.secrets = append(out.secrets, secret, hex.EncodeToString([]byte(secret)))
	}
	s.query = queryInfo{}
	cmd := exec.Command(s.launch.binary, s.launch.args()...)
	cmd.Dir = s.launch.serverDir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "PANEL_PASSWORD=") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		master.Close()
		return s.failStart(err)
	}
	if s.rconPassword != "" {
		_ = child.write("rcon_password " + s.rconPassword)
	}
	child.cmd = cmd
	s.child = child
	s.state, s.lastError = "running", ""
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
		s.query = queryInfo{}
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
	}()
	return nil
}

func (s *supervisor) failStart(err error) error {
	s.state, s.lastError = "crashed", "Could not start game process: "+err.Error()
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
	if restart {
		s.state = "restarting"
		s.query = queryInfo{}
	} else if child != nil {
		s.state = "stopping"
		s.query = queryInfo{}
	} else {
		s.state = "stopped"
	}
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
	return s.child.write("changelevel " + name)
}

func (s *supervisor) status() (gameStatus, *gameProcess) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := gameStatus{State: s.state, LastError: s.lastError, queryInfo: s.query}
	if child := s.child; child != nil {
		status.PID = child.cmd.Process.Pid
		status.Uptime = int64(time.Since(child.started) / time.Second)
	}
	return status, s.child
}
