package codexbridge

import (
	"context"
	"io"
	"net"
)

type Transport struct {
	Reader io.ReadCloser
	Writer io.WriteCloser
	Stderr io.ReadCloser
	Wait   func(context.Context) error
}

var NewClient, NewCore any

type RecoveryKey struct{}

type (
	DialKey struct{}
	Dial    func(context.Context, string, string) (net.Conn, error)
)

var LaunchArgs func([]string, any) ([]string, error)

var (
	PendingEvents func(session any) (beforeResume, pending int)
	Discard       func(context.Context, any) error
)
