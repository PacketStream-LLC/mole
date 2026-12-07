//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// pasteLine reads one line from the terminal, or returns once ctx ends. It polls
// rather than blocking in read so that nothing is left reading stdin after the
// browser redirect wins: the project picker that follows needs those keys.
//
// A terminal in canonical mode reports readable only once a whole line is typed,
// so the read below never splits one.
func pasteLine(ctx context.Context) (string, error) { return pasteLineFrom(ctx, int(os.Stdin.Fd())) }

func pasteLineFrom(ctx context.Context, fd int) (string, error) {
	var line []byte
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, 200)
		if err != nil && !errors.Is(err, unix.EINTR) {
			return "", err
		}
		if n == 0 || fds[0].Revents&unix.POLLIN == 0 {
			if fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
				return "", errors.New("stdin closed")
			}
			continue
		}
		buf := make([]byte, 4096)
		m, err := unix.Read(fd, buf)
		if err != nil || m == 0 {
			return "", errors.New("stdin closed")
		}
		line = append(line, buf[:m]...)
		if i := bytes.IndexByte(line, '\n'); i >= 0 {
			return string(line[:i]), nil
		}
	}
}

// pasteReader is pasteLine when stdin is a terminal, and nil (no pasting) when it is
// not: a script's stdin is not the user's.
func pasteReader() func(context.Context) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	return pasteLine
}
