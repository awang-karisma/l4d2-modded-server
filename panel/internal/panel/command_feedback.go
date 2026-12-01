package panel

import (
	"errors"
	"strings"
	"time"
)

var (
	errCommandBusy        = errors.New("another command is awaiting console feedback")
	errCommandEchoTimeout = errors.New("command echo was not observed within 5 seconds")
)

type commandFeedback struct {
	child   *gameProcess
	command string
	echo    chan struct{}
}

// observeCommandEcho is called only for complete, untruncated PTY lines, before
// redaction. It never publishes the command or bypasses the log redaction path.
func (s *supervisor) observeCommandEcho(child *gameProcess, line string) {
	s.feedbackMu.Lock()
	defer s.feedbackMu.Unlock()
	if f := s.feedback; f != nil && f.child == child && f.command == line {
		select {
		case f.echo <- struct{}{}:
		default:
		}
	}
}

// executeWithFeedback intentionally outlives request cancellation: a disconnected
// client must not allow another command to overlap the feedback window.
func (s *supervisor) executeWithFeedback(command string, echoTimeout, outputWindow time.Duration) error {
	s.initLogs()
	s.mu.Lock()
	child := s.child
	if child == nil || s.state == "stopping" || s.state == "restarting" {
		s.mu.Unlock()
		return errNotRunning
	}
	s.feedbackMu.Lock()
	if s.feedback != nil {
		s.feedbackMu.Unlock()
		s.mu.Unlock()
		return errCommandBusy
	}
	f := &commandFeedback{child: child, command: command, echo: make(chan struct{}, 1)}
	s.feedback = f
	s.feedbackMu.Unlock()
	s.mu.Unlock()
	defer func() {
		s.feedbackMu.Lock()
		if s.feedback == f {
			s.feedback = nil
		}
		s.feedbackMu.Unlock()
	}()

	trimmed := strings.TrimSpace(command)
	if strings.HasPrefix(trimmed, "changelevel ") || strings.HasPrefix(trimmed, "map ") {
		s.invalidateCommands()
	}
	if err := child.write(command); err != nil {
		return err
	}
	timer := time.NewTimer(echoTimeout)
	defer timer.Stop()
	select {
	case <-child.done:
		return errNotRunning
	case <-timer.C:
		return errCommandEchoTimeout
	case <-f.echo:
	}
	timer.Reset(outputWindow)
	select {
	case <-child.done:
		return errNotRunning
	case <-timer.C:
		select {
		case <-child.done:
			return errNotRunning
		default:
			return nil
		}
	}
}
