// Package rcon implements the Source RCON packet format and login handshake.
package rcon

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

// Packet types. ExecCommand and AuthResponse share a value; direction decides.
const (
	ResponseValue int32 = 0
	ExecCommand   int32 = 2
	AuthResponse  int32 = 2
	Auth          int32 = 3
)

const maxPacketSize = 65536

var (
	errPacketSize = errors.New("invalid rcon packet size")
	// ErrAuthFailed reports a rejected password.
	ErrAuthFailed = errors.New("rcon authentication failed")
	errUnexpected = errors.New("unexpected rcon packet during authentication")
)

// WritePacket writes one packet with a NUL-terminated body.
func WritePacket(w io.Writer, id, packetType int32, body string) error {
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

// ReadPacket reads one packet. The body ends at its first NUL byte.
func ReadPacket(r io.Reader) (id, packetType int32, body string, err error) {
	var sizeBuf [4]byte
	if _, err := io.ReadFull(r, sizeBuf[:]); err != nil {
		return 0, 0, "", err
	}
	size := int32(binary.LittleEndian.Uint32(sizeBuf[:]))
	if size < 10 || size > maxPacketSize {
		return 0, 0, "", errPacketSize
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, 0, "", err
	}
	id = int32(binary.LittleEndian.Uint32(data[0:4]))
	packetType = int32(binary.LittleEndian.Uint32(data[4:8]))
	bodyBytes := data[8:]
	if idx := bytes.IndexByte(bodyBytes, 0); idx >= 0 {
		bodyBytes = bodyBytes[:idx]
	}
	return id, packetType, string(bodyBytes), nil
}

// Authenticate sends the password as request id and waits for the server's
// verdict, skipping the empty response value SRCDS sends first.
func Authenticate(rw io.ReadWriter, id int32, password string) error {
	if err := WritePacket(rw, id, Auth, password); err != nil {
		return err
	}
	for {
		respID, respType, _, err := ReadPacket(rw)
		if err != nil {
			return err
		}
		switch respType {
		case ResponseValue:
			continue
		case AuthResponse:
			if respID == -1 {
				return ErrAuthFailed
			}
			return nil
		default:
			return errUnexpected
		}
	}
}
