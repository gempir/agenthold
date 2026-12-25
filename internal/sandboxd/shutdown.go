package sandboxd

import (
	"errors"
	"io"
)

// ShutdownPort is the guest vsock port init listens on for the host's
// shutdown request: ShutdownRequest, answered with ShutdownReply. The host
// uses it when the tunnel does not answer. Init listens, not the daemon, so a
// hung or crashed daemon does not matter.
const ShutdownPort = 1101

// The messages on ShutdownPort.
const (
	ShutdownRequest = "shutdown\n"
	ShutdownReply   = "ok\n"
)

// answerShutdown reads a shutdown request from c, answers it and calls
// shutdown, also when the answer cannot be delivered.
func answerShutdown(c io.ReadWriter, shutdown func()) error {
	b := make([]byte, len(ShutdownRequest))
	if _, err := io.ReadFull(c, b); err != nil {
		return err
	}
	if string(b) != ShutdownRequest {
		return errors.New("unknown request")
	}
	defer shutdown()
	_, err := io.WriteString(c, ShutdownReply)
	return err
}
