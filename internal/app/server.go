package app

// The server state shared by every handler, and the status endpoints.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dhumpf/x10-ctl/internal/client"
	"github.com/dhumpf/x10-ctl/internal/cloud"
)

type server struct {
	client *client.Client
	disc   *client.Discoverer
	cloud  *cloud.Cloud
	local  *Local
	// Test overrides for channel selection. See transport.go.
	lbus localBus
	cbus cloudBus
	// noLocalCtl forces movement back onto the older transports. The mds path
	// is the newest and least proven of the three; this is the way out.
	noLocalCtl bool
	start      time.Time

	// Sensors the robot leaves powered down while parked. Held only while a
	// page is actually asking for them; see hold.go.
	laser  *hold
	camera *hold

	lightMu sync.Mutex
	light   int // last commanded LED level, so the UI can show it back

	// Command sequence. Used to live on Cloud, which made every bus command
	// depend on a broker client existing just to get a number.
	seq       atomic.Uint64
	addSem    chan struct{} // one TimerRequest in flight, see timerSlot
	lastAddCT uint64        // last create_time stamped on an ADD, bumped under addSem so two adds never share one
	// strayArmed is set once at startup, before anything serves. See disarmStrays.
	strayArmed strayArmed
	// roomMu makes x10-ctl one writer of rooms_param.yaml: each map edit holds
	// it through its readback, and a room clean while it reads and sends DP 170.
	roomMu sync.Mutex

	// Clean type in force before hand-driving forced SWEEP_ONLY, so leaving
	// manual mode does not reconfigure the next scheduled clean.
	manualMu   sync.Mutex
	manualPrev *int

	// odom-to-map transform, re-derived every time the robot is seen docked.
	calibMu sync.Mutex
	calib   *odomCalib

	scanMu  sync.Mutex
	scanned []AP
	scanAt  time.Time
}

// nextSeq numbers a command. Seeded away from zero because the robot's own
// replies echo the sequence, and a run starting at 1 is indistinguishable from
// the app's traffic when reading a log.
func (s *server) nextSeq() uint64 { return 100 + s.seq.Add(1) }

func (s *server) setLight(level int) {
	s.lightMu.Lock()
	s.light = level
	s.lightMu.Unlock()
}

func (s *server) lightLevel() int {
	s.lightMu.Lock()
	defer s.lightMu.Unlock()
	return s.light
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && !strings.HasPrefix(r.URL.Path, "/index") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	btns, _ := json.Marshal(Buttons)
	page := strings.Replace(pageHTML, "__BTNS__", string(btns), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

func (s *server) handleStatus(w http.ResponseWriter, r *http.Request) {
	host, _, sn, uid := s.client.Identity()
	cs := s.cloud.State()
	out := map[string]any{
		"host":       host,
		"device_sn":  sn,
		"has_user":   uid != "",
		"discovered": s.disc.Last(),
		"uptime":     time.Since(s.start).Truncate(time.Second).String(),
		// x10-ctl's own broker client, normally off. Kept for the case where
		// somebody turns it back on for wash/descale/cut-hair.
		"mqtt":        cs.Bus,
		"battery":     cs.Battery,
		"work_status": cs.Status,
		"local":       s.local.Status(),
	}
	// The bus wins when we have it. DP 163 arrives only on a percentage change
	// and only to whoever was attached at the time, so it is routinely absent;
	// the chassis reports every 2 s no matter what.
	// Same story for work status. DP 153 reports on change and only to whoever
	// is attached, so it had to be polled; StatusUpdateNotify holds the last
	// report on the bus regardless of who was listening.
	if st, derived, ok := s.local.WorkStatusDetail(); ok {
		out["work_status"] = st
		out["work_status_source"] = "bus"
		if derived {
			// The report said something the charge state contradicts. Say which
			// one is being shown rather than quietly picking one.
			out["work_status_source"] = "charge"
			out["work_status_reported"], _ = s.local.ReportedWorkStatus()
		}
	} else if cs.Status != "" {
		out["work_status_source"] = "mqtt"
	}
	// The robot's own cloud link, which is a different thing from ours and the
	// one actually worth looking at: it is how the robot gets its clock.
	if v, ok := s.local.CloudLink(); ok {
		out["robot_cloud"] = v
	}
	if b := s.local.Battery(); b.Valid {
		out["battery"] = b.Level
		out["battery_detail"] = b
		out["battery_source"] = "bus"
	} else if cs.Battery >= 0 {
		out["battery_source"] = "mqtt"
	}
	if !s.client.Configured() {
		out["ok"] = false
		out["error"] = fmt.Sprintf("waiting for a discovery broadcast on udp/%d", client.DiscoveryPort)
		writeJSON(w, http.StatusOK, out)
		return
	}
	pi, err := s.client.ProductInfo()
	if err != nil {
		out["ok"] = false
		out["error"] = err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	out["ok"] = true
	// Field8 is deliberately not exposed - see ProductInfo in client.go.
	out["robot"] = map[string]string{
		"brand": pi.Brand, "model": pi.Model, "code": pi.Code, "name": pi.Name,
	}
	writeJSON(w, http.StatusOK, out)
}
