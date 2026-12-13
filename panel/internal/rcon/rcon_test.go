package rcon

import (
	"bytes"
	"errors"
	"testing"
)

func TestPacketRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := WritePacket(&buf, 7, ExecCommand, "status"); err != nil {
		t.Fatal(err)
	}
	id, typ, body, err := ReadPacket(&buf)
	if err != nil || id != 7 || typ != ExecCommand || body != "status" {
		t.Fatalf("ReadPacket = (%d, %d, %q, %v)", id, typ, body, err)
	}
}

func TestReadPacketRejectsBadSize(t *testing.T) {
	if _, _, _, err := ReadPacket(bytes.NewReader([]byte{9, 0, 0, 0})); !errors.Is(err, errPacketSize) {
		t.Fatalf("expected size error, got %v", err)
	}
}

// scripted replays canned server packets and records what the client sends.
type scripted struct {
	bytes.Buffer
	sent bytes.Buffer
}

func (s *scripted) Write(p []byte) (int, error) { return s.sent.Write(p) }

func TestAuthenticate(t *testing.T) {
	ok := &scripted{}
	_ = WritePacket(&ok.Buffer, 1, ResponseValue, "")
	_ = WritePacket(&ok.Buffer, 1, AuthResponse, "")
	if err := Authenticate(ok, 1, "secret"); err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if _, typ, body, _ := ReadPacket(&ok.sent); typ != Auth || body != "secret" {
		t.Fatalf("sent (%d, %q), want auth packet", typ, body)
	}

	denied := &scripted{}
	_ = WritePacket(&denied.Buffer, -1, AuthResponse, "")
	if err := Authenticate(denied, 1, "wrong"); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}
}
