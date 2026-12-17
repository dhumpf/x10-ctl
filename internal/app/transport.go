package app

import "context"

// localBus is what channel selection needs from the on-robot mds path.
type localBus interface {
	Available() bool
	ModeCtrl(ctx context.Context, method, seq uint64) error
	ModeCtrlParam(ctx context.Context, method, seq uint64, param []byte) error
	Beep(ctx context.Context, on bool) error
	StationAction(ctx context.Context, action uint64, secs int) error
	StationStatus(ctx context.Context) (StationState, error)
}

// cloudBus is what channel selection needs from the MQTT data-point path.
type cloudBus interface {
	Ready() bool
	ModeCtrl(method uint64) error
	ModeCtrlParam(method, seq uint64, param []byte) error
	Beep(on bool) error
	Station(action string) error
}

// localBus and cloudBus return the override when a test set one, else the
// concrete transport. Both concrete types are nil-safe in Available and Ready.
func (s *server) localBus() localBus {
	if s.lbus != nil {
		return s.lbus
	}
	return s.local
}

func (s *server) cloudBus() cloudBus {
	if s.cbus != nil {
		return s.cbus
	}
	return s.cloud
}
