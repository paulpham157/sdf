package server

import (
	"context"
	"errors"
	"net"
	"os"
)

const (
	// MsgTooLarge is the response when a body or message exceeds the cap.
	MsgTooLarge = "payload too large"
	// MsgInFlight is the response when the in-flight byte budget is full.
	MsgInFlight = "inflight limit"
	// MsgTooManyToken is the response when one token has too many requests.
	MsgTooManyToken = "too many requests"
	// MsgReadTimeout is the response when the body or message is too slow.
	MsgReadTimeout = "read timeout"
	// MsgStopping is the response when the receiver is shutting down.
	MsgStopping = "server stopping"
)

// ErrStopping is returned when a commit starts after shutdown.
var ErrStopping = errors.New("server stopping")

// ErrQueueFull is returned when the write queue will not take another export.
var ErrQueueFull = errors.New("write queue full")

func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
