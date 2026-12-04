package panel

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func feedbackFixture(t *testing.T) (*supervisor, *gameProcess, *console, *bufio.Reader) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	child := &gameProcess{console: w, consoleFD: int(w.Fd()), done: make(chan struct{})}
	s := &supervisor{child: child, state: "running", rconPassword: "secret"}
	c := &console{logs: &s.logs, supervisor: s, child: child, secrets: []string{"secret"}}
	return s, child, c, bufio.NewReader(r)
}

func executeFixture(s *supervisor, command string, timeout, window time.Duration) <-chan error {
	result := make(chan error, 1)
	go func() { result <- s.executeWithFeedback(command, timeout, window) }()
	return result
}

func readCommand(t *testing.T, r *bufio.Reader, want string) {
	t.Helper()
	line, err := r.ReadString('\n')
	if err != nil || line != want+"\n" {
		t.Fatalf("command write = %q, %v; want %q", line, err, want)
	}
}

func TestCommandFeedbackExactEchoAndConcurrency(t *testing.T) {
	s, _, c, r := feedbackFixture(t)
	result := executeFixture(s, "status", time.Second, 50*time.Millisecond)
	readCommand(t, r, "status")
	// Neither a synthetic log entry, a substring, nor a truncated line is an echo.
	s.logs.add("> status")
	_, _ = c.Write([]byte("prefix status\nstatus suffix\nstatus" + strings.Repeat("x", lineLimit) + "\n"))
	if err := s.executeWithFeedback("other", time.Second, time.Millisecond); !errors.Is(err, errCommandBusy) {
		t.Fatalf("overlapping command = %v", err)
	}
	if err := s.consoleCommand("status"); !errors.Is(err, errCommandBusy) {
		t.Fatalf("console command during feedback = %v", err)
	}
	_, _ = c.Write([]byte("status\r\n"))
	if err := s.executeWithFeedback("other", time.Second, time.Millisecond); !errors.Is(err, errCommandBusy) {
		t.Fatalf("command during output window = %v", err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	result = executeFixture(s, "next", time.Second, time.Millisecond)
	readCommand(t, r, "next")
	_, _ = c.Write([]byte("next\n"))
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestCommandFeedbackTimeoutAndStop(t *testing.T) {
	s, child, c, r := feedbackFixture(t)
	result := executeFixture(s, "status", 30*time.Millisecond, time.Millisecond)
	readCommand(t, r, "status")
	_, _ = c.Write([]byte("status extra\n"))
	if err := <-result; !errors.Is(err, errCommandEchoTimeout) {
		t.Fatalf("missing exact echo = %v", err)
	}
	result = executeFixture(s, "again", time.Second, time.Second)
	readCommand(t, r, "again")
	close(child.done)
	if err := <-result; !errors.Is(err, errNotRunning) {
		t.Fatalf("process stop = %v", err)
	}
}

func TestCommandFeedbackStopDuringOutputWindow(t *testing.T) {
	s, child, c, r := feedbackFixture(t)
	result := executeFixture(s, "status", time.Second, time.Second)
	readCommand(t, r, "status")
	_, _ = c.Write([]byte("status\n"))
	close(child.done)
	if err := <-result; !errors.Is(err, errNotRunning) {
		t.Fatalf("process stop during output window = %v", err)
	}
}

func TestCommandFeedbackSecretRedaction(t *testing.T) {
	s, _, c, r := feedbackFixture(t)
	result := executeFixture(s, "rcon_password secret", time.Second, time.Millisecond)
	readCommand(t, r, "rcon_password secret")
	_, _ = c.Write([]byte("rcon_password secret\n"))
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	for _, line := range s.logs.snapshot() {
		if strings.Contains(line, "secret") {
			t.Fatalf("secret leaked to logs: %q", line)
		}
	}
}

func TestCommandFeedbackHTTPIntegration(t *testing.T) {
	s, _, c, pipe := feedbackFixture(t)
	h := (&panel{game: s, ctx: t.Context()}).handler(newBasicAuth("secret"))
	post := func(ctx context.Context, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Host = "localhost"
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- post(ctx, "/api/commands/execute", `{"command":"status"}`) }()
	readCommand(t, pipe, "status")
	_, _ = c.Write([]byte("status\n")) // Echo as soon as the write reaches the process.
	cancel()
	w := post(t.Context(), "/api/console", `{"command":"status"}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("console while cancelled execution pending: %d %s", w.Code, w.Body.String())
	}
	if w = <-result; w.Code != http.StatusNoContent {
		t.Fatalf("echoed execution: %d %s", w.Code, w.Body.String())
	}
	go func() { result <- post(t.Context(), "/api/commands/execute", `{"command":"missing"}`) }()
	readCommand(t, pipe, "missing")
	_, _ = c.Write([]byte("missing extra\n"))
	if w = <-result; w.Code != http.StatusGatewayTimeout {
		t.Fatalf("missing echo: %d %s", w.Code, w.Body.String())
	}
}
