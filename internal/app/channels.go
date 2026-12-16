package app

// Channel selection: which transport carries a command.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"
)

// beep goes local when we are on the robot, and falls back to the data point
// when we are not. Both end at the same place - dev.audio - but the local one
// needs nothing else to be running.
func (s *server) beep(ctx context.Context, on bool) (string, error) {
	lb, cb := s.localBus(), s.cloudBus()
	if lb.Available() {
		if err := lb.Beep(ctx, on); err == nil {
			return "local", nil
		} else if !cb.Ready() {
			return "local", err
		} else {
			log.Printf("beep: local path failed (%v), falling back to MQTT", err)
		}
	}
	return "mqtt", cb.Beep(on)
}

// runMethod drives one ModeCtrl method down the best channel and reports which
// carried it. Shared by handleCommand and the HA bridge; 9668 stays in the
// caller, being broken for movement.
// dataPointOnly are the methods the mds bus accepts and does not act on. The
// publish succeeds either way, so the local path must be skipped, not tried.
var dataPointOnly = map[string]bool{"pause": true, "resume": true}

func (s *server) runMethod(ctx context.Context, name string, method uint64) (string, error) {
	lb, cb := s.localBus(), s.cloudBus()
	if dataPointOnly[name] {
		if !cb.Ready() {
			return "", fmt.Errorf("%s needs the data-point path, which needs a broker", name)
		}
		return "mqtt", cb.ModeCtrl(method)
	}
	if lb.Available() && !s.noLocalCtl {
		if err := lb.ModeCtrl(ctx, method, s.nextSeq()); err == nil {
			return "local", nil
		} else {
			log.Printf("%s: local mds path failed (%v), falling back", name, err)
		}
	}
	if cb.Ready() {
		if err := cb.ModeCtrl(method); err == nil {
			return "mqtt", nil
		} else {
			log.Printf("%s: mqtt path failed (%v), trying 9668", name, err)
		}
	}
	return "", fmt.Errorf("no channel available for %s", name)
}

// modeCtrlParam sends a parameterised ModeCtrlRequest down the best channel.
func (s *server) modeCtrlParam(r *http.Request, method uint64, param []byte) (string, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	return s.modeCtrlParamCtx(ctx, method, param)
}

// modeCtrlParamCtx is the same without an HTTP request, for the HA bridge.
func (s *server) modeCtrlParamCtx(ctx context.Context, method uint64, param []byte) (string, error) {
	lb, cb := s.localBus(), s.cloudBus()
	seq := s.nextSeq()
	// Both the HTTP handler and the HA bridge come through here. Logging the
	// bytes is how you tell "same command, different result" from "not the same
	// command at all".
	log.Printf("modectrl: method %d seq %d param %x", method, seq, param)
	if lb.Available() && !s.noLocalCtl {
		if err := lb.ModeCtrlParam(ctx, method, seq, param); err == nil {
			return "local", nil
		}
		log.Printf("modectrl %d: local failed, falling back", method)
	}
	if cb.Ready() {
		return "mqtt", cb.ModeCtrlParam(method, seq, param)
	}
	return "", fmt.Errorf("no channel available")
}
