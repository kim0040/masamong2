package discord

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// gatewayHandshake bounds everything up to an open websocket: TCP, TLS and the upgrade.
	gatewayHandshake = 15 * time.Second
	// gatewaySilence is how long nothing at all may arrive on the connection. Discord answers every heartbeat, about
	// every 41 s, so a healthy one is never silent for two of them.
	gatewaySilence = 100 * time.Second
)

// gatewayDialer connects DiscordGo to Discord's gateway. DiscordGo itself reads without a limit: from a gateway that
// takes the connection and says nothing it would wait forever, inside Open and with its session locked, so nothing
// could end the attempt. It is a copy, because the library's dialer belongs to everything in this process.
func gatewayDialer(handshake, silence time.Duration) *websocket.Dialer {
	d := *websocket.DefaultDialer
	d.HandshakeTimeout = handshake
	d.NetDialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		var plain net.Dialer
		c, err := plain.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &watchedConn{Conn: c, silence: silence}, nil
	}
	return &d
}

// watchedConn ends a read on which nothing arrived for silence. An earlier deadline its user sets (the handshake's)
// still counts.
type watchedConn struct {
	net.Conn
	silence time.Duration
	mu      sync.Mutex
	own     time.Time // the user's read deadline; zero = none
}

func (c *watchedConn) Read(p []byte) (int, error) {
	if err := c.limitRead(nil); err != nil {
		return 0, err
	}
	n, err := c.Conn.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) && c.silent() {
		// DiscordGo says goodbye on a connection it cannot read from, and after a goodbye Discord throws the session away
		// with everything the bot has missed. Nothing goes out on this one any more, so the next connection can go on.
		_ = c.Conn.Close()
	}
	return n, err
}

// silent says whether a read that ran out of time did so because nothing arrived, not at its user's own deadline.
func (c *watchedConn) silent() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.own.IsZero() || time.Now().Before(c.own)
}

func (c *watchedConn) SetReadDeadline(t time.Time) error { return c.limitRead(&t) }

func (c *watchedConn) SetDeadline(t time.Time) error {
	if err := c.limitRead(&t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

// limitRead sets the deadline of the next read, after noting the user's own when there is a new one.
func (c *watchedConn) limitRead(own *time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if own != nil {
		c.own = *own
	}
	limit := time.Now().Add(c.silence)
	if !c.own.IsZero() && c.own.Before(limit) {
		limit = c.own
	}
	return c.Conn.SetReadDeadline(limit)
}
