//go:build linux

package panel

import (
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func openConsolePTY() (*os.File, *os.File, int, error) {
	masterFD, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, 0, err
	}
	master := os.NewFile(uintptr(masterFD), "srcds pty master")
	if master == nil {
		_ = unix.Close(masterFD)
		return nil, nil, 0, fmt.Errorf("create pty master file")
	}
	if err := unix.IoctlSetPointerInt(masterFD, unix.TIOCSPTLCK, 0); err != nil {
		_ = master.Close()
		return nil, nil, 0, fmt.Errorf("unlock pty: %w", err)
	}
	number, err := unix.IoctlGetInt(masterFD, unix.TIOCGPTN)
	if err != nil {
		_ = master.Close()
		return nil, nil, 0, fmt.Errorf("get pty number: %w", err)
	}
	slaveFD, err := unix.Open(fmt.Sprintf("/dev/pts/%d", number), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, 0, fmt.Errorf("open pty slave: %w", err)
	}
	slave := os.NewFile(uintptr(slaveFD), "srcds pty slave")
	if slave == nil {
		_ = unix.Close(slaveFD)
		_ = master.Close()
		return nil, nil, 0, fmt.Errorf("create pty slave file")
	}
	if err := makeConsoleRaw(slaveFD); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, nil, 0, err
	}
	if err := unix.SetNonblock(masterFD, true); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, nil, 0, fmt.Errorf("set pty master nonblocking: %w", err)
	}
	return master, slave, masterFD, nil
}

func makeConsoleRaw(fd int) error {
	termios, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return fmt.Errorf("read pty terminal settings: %w", err)
	}
	termios.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF
	termios.Oflag &^= unix.OPOST
	termios.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	termios.Cflag &^= unix.CSIZE | unix.PARENB
	termios.Cflag |= unix.CS8
	termios.Cc[unix.VMIN] = 1
	termios.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, termios); err != nil {
		return fmt.Errorf("set pty terminal settings: %w", err)
	}
	return nil
}

type ptyReader struct{ fd int }

func (r ptyReader) Read(data []byte) (int, error) {
	for {
		n, err := unix.Read(r.fd, data)
		if err == nil {
			if n == 0 {
				return 0, io.EOF
			}
			return n, nil
		}
		if err == unix.EINTR {
			continue
		}
		if err != unix.EAGAIN && err != unix.EWOULDBLOCK {
			if err == unix.EIO {
				return 0, io.EOF
			}
			return 0, err
		}
		_, err = unix.Poll([]unix.PollFd{{Fd: int32(r.fd), Events: unix.POLLIN}}, 100)
		if err != nil && err != unix.EINTR {
			return 0, err
		}
	}
}

func writeConsole(fd int, data []byte, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for len(data) > 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return os.ErrDeadlineExceeded
		}
		milliseconds := int((remaining + time.Millisecond - 1) / time.Millisecond)
		ready, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}, milliseconds)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if ready == 0 {
			return os.ErrDeadlineExceeded
		}
		n, err := unix.Write(fd, data)
		if err == unix.EINTR || err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
