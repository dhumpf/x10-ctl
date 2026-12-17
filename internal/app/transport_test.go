package app

import (
	"context"
	"errors"
	"testing"
)

// fakeLocal and fakeCloud record what channel selection sends where.
type fakeLocal struct {
	avail   bool
	err     error
	sent    []uint64
	beeps   []bool
	station []uint64
}

func (f *fakeLocal) Available() bool { return f.avail }
func (f *fakeLocal) ModeCtrl(_ context.Context, m, _ uint64) error {
	f.sent = append(f.sent, m)
	return f.err
}
func (f *fakeLocal) ModeCtrlParam(_ context.Context, m, _ uint64, _ []byte) error {
	f.sent = append(f.sent, m)
	return f.err
}
func (f *fakeLocal) Beep(_ context.Context, on bool) error {
	f.beeps = append(f.beeps, on)
	return f.err
}
func (f *fakeLocal) StationAction(_ context.Context, a uint64, _ int) error {
	f.station = append(f.station, a)
	return f.err
}
func (f *fakeLocal) StationStatus(context.Context) (StationState, error) {
	return StationState{}, errors.New("no station")
}

type fakeCloud struct {
	ready   bool
	err     error
	sent    []uint64
	beeps   []bool
	station []string
}

func (f *fakeCloud) Ready() bool { return f.ready }
func (f *fakeCloud) ModeCtrl(m uint64) error {
	f.sent = append(f.sent, m)
	return f.err
}
func (f *fakeCloud) ModeCtrlParam(m, _ uint64, _ []byte) error {
	f.sent = append(f.sent, m)
	return f.err
}
func (f *fakeCloud) Beep(on bool) error     { f.beeps = append(f.beeps, on); return f.err }
func (f *fakeCloud) Station(a string) error { f.station = append(f.station, a); return f.err }

func fakeServer(l *fakeLocal, c *fakeCloud) *server {
	return &server{lbus: l, cbus: c}
}

// The seam: channel selection goes through the interfaces, not the concrete
// transports, so a fake bus sees the command.
func TestChannelSelectionUsesTheSeam(t *testing.T) {
	l, c := &fakeLocal{avail: true}, &fakeCloud{ready: true}
	via, err := fakeServer(l, c).runMethod(context.Background(), "start", 1)
	if err != nil || via != "local" || len(l.sent) != 1 || len(c.sent) != 0 {
		t.Fatalf("via %q err %v local %v cloud %v", via, err, l.sent, c.sent)
	}
}

// With no override the concrete transports are used, nil included: a server
// off the robot has a nil *Local, which must read as unavailable.
func TestDefaultBusesAreTheTransports(t *testing.T) {
	s := &server{}
	if s.localBus().Available() || s.cloudBus().Ready() {
		t.Fatal("a bare server claims a channel")
	}
}
