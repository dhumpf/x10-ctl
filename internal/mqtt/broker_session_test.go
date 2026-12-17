package mqtt

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func rawConnect(t *testing.T, addr, id string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(makeConnect(id, 60, connectOpts{}).encode()); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if p, err := readPacket(r); err != nil || p.kind != pktCONNACK {
		t.Fatalf("no CONNACK: %v", err)
	}
	return c, r
}

// A TCP accept is not a client, and a reconnect with the same id replaces the
// old session instead of doubling every command.
func TestBrokerConnectedStateAndStaleSession(t *testing.T) {
	broker, err := NewBrokerBus("127.0.0.1:0", "", "", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go broker.Run(stop)
	until(t, "broker to bind", func() bool { return !strings.HasSuffix(broker.Addr(), ":0") })
	addr := broker.Addr()

	scan, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer scan.Close()
	time.Sleep(100 * time.Millisecond)
	if broker.Status().Connected {
		t.Fatal("a bare TCP connection counts as connected")
	}

	old, oldR := rawConnect(t, addr, "robot")
	defer old.Close()
	until(t, "connected", func() bool { return broker.Status().Connected })
	if st := broker.Status(); st.Since == nil || st.ClientID != "robot" {
		t.Fatalf("status after CONNACK: %+v", st)
	}

	fresh, _ := rawConnect(t, addr, "robot")
	defer fresh.Close()
	_ = old.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err = readPacket(oldR)
	if ne, ok := err.(net.Error); err == nil || (ok && ne.Timeout()) {
		t.Fatalf("stale session still open after a reconnect with the same id: %v", err)
	}
}

func TestClampClock(t *testing.T) {
	after := plausibleAfter.Add(48 * time.Hour)
	for _, c := range []struct {
		now, want time.Time
	}{
		{time.Unix(0, 0), plausibleAfter},
		{plausibleAfter, plausibleAfter},
		{after, after},
	} {
		if got := clampClock(c.now); !got.Equal(c.want) {
			t.Errorf("clampClock(%v) = %v, want %v", c.now, got, c.want)
		}
	}
}

// The broker and robotapp share the robot's clock. A cert minted before that
// clock is set must be valid at that clock, and still valid once it is set.
func TestCertValidAtUnsetAndSetClock(t *testing.T) {
	unset := time.Unix(60, 0)
	nb, na := certValidity(unset)
	if unset.Before(nb) {
		t.Errorf("cert not valid yet at %v: NotBefore %v", unset, nb)
	}
	if set := plausibleAfter.AddDate(1, 0, 0); set.After(na) {
		t.Errorf("cert expired at %v: NotAfter %v", set, na)
	}
}
