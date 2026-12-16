package app

import (
	"context"
	"errors"
	"strings"
	"testing"
)

var errBus = errors.New("mds_pub down")

// Which channel carries a command, for every case the selectors handle.
func TestRunMethodChannels(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cmd       string
		local     *fakeLocal
		cloud     *fakeCloud
		noLocal   bool
		wantVia   string
		wantErr   string
		localSent int
		cloudSent int
	}{
		{"local first", "start", &fakeLocal{avail: true}, &fakeCloud{ready: true}, false, "local", "", 1, 0},
		{"local fails, cloud", "start", &fakeLocal{avail: true, err: errBus}, &fakeCloud{ready: true}, false, "mqtt", "", 1, 1},
		{"no-local-ctl", "start", &fakeLocal{avail: true}, &fakeCloud{ready: true}, true, "mqtt", "", 0, 1},
		{"off robot", "start", &fakeLocal{}, &fakeCloud{ready: true}, false, "mqtt", "", 0, 1},
		{"pause skips local", "pause", &fakeLocal{avail: true}, &fakeCloud{ready: true}, false, "mqtt", "", 0, 1},
		{"pause needs broker", "pause", &fakeLocal{avail: true}, &fakeCloud{}, false, "", "needs the data-point path", 0, 0},
		{"nothing up", "start", &fakeLocal{}, &fakeCloud{}, false, "", "no channel available", 0, 0},
		{"local fails, no cloud", "start", &fakeLocal{avail: true, err: errBus}, &fakeCloud{}, false, "local", "mds_pub down", 1, 0},
		{"both fail", "start", &fakeLocal{avail: true, err: errBus}, &fakeCloud{ready: true, err: errors.New("broker gone")}, false, "mqtt", "broker gone", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fakeServer(tc.local, tc.cloud)
			s.noLocalCtl = tc.noLocal
			via, err := s.runMethod(context.Background(), tc.cmd, 1)
			checkPick(t, via, err, tc.wantVia, tc.wantErr)
			if len(tc.local.sent) != tc.localSent || len(tc.cloud.sent) != tc.cloudSent {
				t.Errorf("local sent %d cloud sent %d, want %d %d", len(tc.local.sent), len(tc.cloud.sent), tc.localSent, tc.cloudSent)
			}
		})
	}
}

func TestModeCtrlParamChannels(t *testing.T) {
	for _, tc := range []struct {
		name             string
		local            *fakeLocal
		cloud            *fakeCloud
		wantVia, wantErr string
	}{
		{"local first", &fakeLocal{avail: true}, &fakeCloud{ready: true}, "local", ""},
		{"local fails, cloud", &fakeLocal{avail: true, err: errBus}, &fakeCloud{ready: true}, "mqtt", ""},
		{"nothing up", &fakeLocal{}, &fakeCloud{}, "", "no channel available"},
		{"local fails, no cloud", &fakeLocal{avail: true, err: errBus}, &fakeCloud{}, "local", "mds_pub down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			via, err := fakeServer(tc.local, tc.cloud).modeCtrlParamCtx(context.Background(), 1, []byte{1})
			checkPick(t, via, err, tc.wantVia, tc.wantErr)
		})
	}
}

func TestStationChannels(t *testing.T) {
	for _, tc := range []struct {
		name, action     string
		local            *fakeLocal
		cloud            *fakeCloud
		wantVia, wantErr string
	}{
		{"dry on the bus", "dry", &fakeLocal{avail: true}, &fakeCloud{ready: true}, "local", ""},
		{"bus fails, cloud", "dry", &fakeLocal{avail: true, err: errBus}, &fakeCloud{ready: true}, "mqtt", ""},
		{"unknown action", "polish", &fakeLocal{avail: true}, &fakeCloud{ready: true}, "", "unknown action"},
		{"bus fails, no cloud", "dry", &fakeLocal{avail: true, err: errBus}, &fakeCloud{}, "local", "mds_pub down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			via, err := fakeServer(tc.local, tc.cloud).stationSend(context.Background(), tc.action)
			checkPick(t, via, err, tc.wantVia, tc.wantErr)
		})
	}
}

func TestBeepChannels(t *testing.T) {
	l, c := &fakeLocal{avail: true, err: errBus}, &fakeCloud{ready: true}
	via, err := fakeServer(l, c).beep(context.Background(), true)
	checkPick(t, via, err, "mqtt", "")
	l, c = &fakeLocal{avail: true, err: errBus}, &fakeCloud{}
	via, err = fakeServer(l, c).beep(context.Background(), true)
	checkPick(t, via, err, "local", "mds_pub down")
}

func checkPick(t *testing.T, via string, err error, wantVia, wantErr string) {
	t.Helper()
	if via != wantVia {
		t.Errorf("via %q, want %q", via, wantVia)
	}
	switch {
	case wantErr == "" && err != nil:
		t.Errorf("unexpected error %v", err)
	case wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)):
		t.Errorf("error %v, want it to say %q", err, wantErr)
	}
}

// MQTT readiness is asked after the bus fails, so a broker that came up during
// the bus attempt still carries the command.
func TestPickChannelChecksMQTTAfterBusFails(t *testing.T) {
	ready := false
	local := func() error { ready = true; return errors.New("bus down") }
	via, err := pickChannel("x", true, local, func() bool { return ready }, func() error { return nil })
	if err != nil || via != "mqtt" {
		t.Fatalf("got %q %v, want mqtt", via, err)
	}
}
