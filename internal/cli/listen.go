package cli

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"syscall"
)

// serveListenError turns a listen failure from sdf serve into a message that
// names the port that is taken and the flag that moves it. Other errors keep
// their text.
func serveListenError(err error, httpPort int) string {
	if !errors.Is(err, syscall.EADDRINUSE) {
		return "sdf serve: " + err.Error()
	}
	addr := ""
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Addr != nil {
		addr = opErr.Addr.String()
	}
	_, port, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return "sdf serve: " + err.Error() + ". Another sdf serve may be running; stop it or choose another port with --port."
	}
	if port != strconv.Itoa(httpPort) {
		return "sdf serve: " + err.Error() + ". Another sdf serve may be running; stop it or choose another port with --port."
	}
	return fmt.Sprintf("sdf serve: OTLP/HTTP port %s (%s) is already in use. Another sdf serve or OTLP collector may be running there. Stop it, or choose another with --port PORT, and point agents at it with sdf init <agent> --port PORT.", port, addr)
}
