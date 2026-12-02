// Package watchdog feeds the service manager's watchdog (systemd WatchdogSec) from the scheduler loop. The loop
// feeds only after a completed step, so a hung loop stops feeding and the manager restarts fanind.
package watchdog

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// The variables systemd sets for a unit with WatchdogSec and a notify socket.
const (
	EnvSocket = "NOTIFY_SOCKET"
	EnvUsec   = "WATCHDOG_USEC"
)

// Message is the datagram that feeds the watchdog.
const Message = "WATCHDOG=1"

// feedDivisor spaces two sends: a quarter of the interval keeps a margin of three missed feeds.
const feedDivisor = 4

// ErrInterval is a WATCHDOG_USEC that is not a positive number of microseconds.
var ErrInterval = errors.New("watchdog: WATCHDOG_USEC is not a positive number of microseconds")

// Send delivers msg to the notify socket at addr.
type Send func(addr, msg string) error

// Feeder feeds the watchdog; the zero interval is a feeder that is off. Only the loop goroutine calls Feed.
type Feeder struct {
	addr     string
	interval time.Duration
	clk      clock.Clock
	send     Send
	last     time.Time
}

// New reads the watchdog settings from getenv. Without NOTIFY_SOCKET or WATCHDOG_USEC the feeder is off.
func New(getenv func(string) string, clk clock.Clock, send Send) (*Feeder, error) {
	f := &Feeder{addr: getenv(EnvSocket), clk: clk, send: send}
	usec := getenv(EnvUsec)
	if f.addr == "" || usec == "" {
		f.addr = ""
		return f, nil
	}
	n, err := strconv.ParseInt(usec, 10, 64)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("%w: %s=%q; unset it or set WatchdogSec in the unit", ErrInterval, EnvUsec, usec)
	}
	f.interval = time.Duration(n) * time.Microsecond
	return f, nil
}

// Enabled says whether Feed sends anything.
func (f *Feeder) Enabled() bool { return f != nil && f.addr != "" }

// Feed sends the watchdog message unless one went out within a quarter of the interval; a failed send is
// returned and tried again at the next Feed.
func (f *Feeder) Feed() error {
	if !f.Enabled() {
		return nil
	}
	now := f.clk.Now()
	if !f.last.IsZero() && now.Sub(f.last) < f.interval/feedDivisor {
		return nil
	}
	if err := f.send(f.addr, Message); err != nil {
		return fmt.Errorf("watchdog: feed %s: %w; check NotifyAccess=main in the unit", f.addr, err)
	}
	f.last = now
	return nil
}

// Datagram sends msg as one datagram to the unix socket at addr; a leading @ is an abstract socket.
func Datagram(addr, msg string) error {
	if addr[0] == '@' {
		addr = "\x00" + addr[1:]
	}
	c, err := net.Dial("unixgram", addr)
	if err != nil {
		return err
	}
	_, werr := c.Write([]byte(msg))
	if cerr := c.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// Interval is the watchdog interval, zero while the feeder is off.
func (f *Feeder) Interval() time.Duration { return f.interval }

// Run feeds on a ticker until ctx ends, for a daemon without a scheduler loop; onErr gets each failed feed.
func (f *Feeder) Run(ctx context.Context, onErr func(error)) {
	if !f.Enabled() {
		return
	}
	for {
		if err := f.Feed(); err != nil {
			onErr(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-f.clk.After(f.interval / feedDivisor):
		}
	}
}
