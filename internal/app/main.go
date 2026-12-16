// x10-ctl - local web control for the eufy X10 Pro Omni.
//
// Single static binary, no cloud, no config file to hand-write: the robot
// announces itself on the LAN (discover.go), so x10-ctl auto-configures for it
// and talks to it on TCP 9668 (client.go).
//
// Build for the robot:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o x10-ctl-arm64 ./cmd/x10-ctl
//
// Run anywhere on the LAN, or on the robot itself in /userdata (which survives
// an OTA, unlike /app).
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/dhumpf/x10-ctl/internal/client"
	"github.com/dhumpf/x10-ctl/internal/cloud"
	"github.com/dhumpf/x10-ctl/internal/dp"
	"github.com/dhumpf/x10-ctl/internal/mqtt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Buttons rendered in the UI. move marks the ones that physically drive the
// robot, so the page can warn before someone taps one on a phone.
//
// bus is the channel that actually carries it on this device. Movement and
// beep now ride the internal eros::mds bus, so they need no broker and no
// cloud. Only the station actions still have to go out as MQTT data points.
// Untested marks an action never fired on this hardware. The dock actions come
// from a proto shared across models, and detergent_sw proves a field can exist
// there with no mechanism behind it.
var Buttons = []struct {
	Cmd      string `json:"cmd"`
	Label    string `json:"label"`
	Move     bool   `json:"move"`
	Bus      string `json:"bus"`
	Untested bool   `json:"untested"`
}{
	{"gohome", "Dock", true, "bus", false},
	{"gowash", "Wash mop", true, "bus", false},
	{"resume", "Resume", true, "bus", false},
	{"pause", "Pause", false, "bus", false},
	{"stop", "Stop", false, "bus", false},
	{"autoclean", "Auto clean", true, "bus", false},
	{"fastmap", "Fast map", true, "bus", false},
	{"rcclean", "Manual mode", true, "bus", false},
	{"stoprcclean", "Exit manual", false, "bus", false},
	{"beep", "Find robot", false, "bus", false},
	{"beep-off", "Stop beeping", false, "bus", false},
	{"dry", "Dry mop", false, "bus", false},
	{"dust", "Empty dustbin", false, "bus", false},
	{"wash", "Station wash", false, "mqtt", true},
	{"cut-hair", "Cut hair", false, "mqtt", true},
	{"descale", "Descale", false, "mqtt", true},
	{"self-maintain", "Self maintain", false, "mqtt", true},
}

// dpCommands are the buttons that do not go over 9668. Keyed the same way as
// Methods in client.go so handleCommand can route on the name alone.
//
// beep prefers the on-device path: audio_cli reaches dev.audio directly, with
// no broker, no cloud and no data point in between. The rest have no local
// equivalent yet and still go out as MQTT data points.
var dpCommands = map[string]func(*server, context.Context) (string, error){
	"beep":          func(s *server, ctx context.Context) (string, error) { return s.beep(ctx, true) },
	"beep-off":      func(s *server, ctx context.Context) (string, error) { return s.beep(ctx, false) },
	"dry":           func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "dry") },
	"dust":          func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "dust") },
	"wash":          func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "wash") },
	"descale":       func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "descale") },
	"cut-hair":      func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "cut-hair") },
	"self-maintain": func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "self-maintain") },
}

// beep goes local when we are on the robot, and falls back to the data point
// when we are not. Both end at the same place - dev.audio - but the local one
// needs nothing else to be running.
func (s *server) beep(ctx context.Context, on bool) (string, error) {
	if s.local.Available() {
		if err := s.local.Beep(ctx, on); err == nil {
			return "local", nil
		} else if !s.cloud.Ready() {
			return "local", err
		} else {
			log.Printf("beep: local path failed (%v), falling back to MQTT", err)
		}
	}
	return "mqtt", s.cloud.Beep(on)
}

// runMethod drives one ModeCtrl method down the best channel and reports which
// carried it. Shared by handleCommand and the HA bridge; 9668 stays in the
// caller, being broken for movement.
// dataPointOnly are the methods the mds bus accepts and does not act on. The
// publish succeeds either way, so the local path must be skipped, not tried.
var dataPointOnly = map[string]bool{"pause": true, "resume": true}

func (s *server) runMethod(ctx context.Context, name string, method uint64) (string, error) {
	if dataPointOnly[name] {
		if !s.cloud.Ready() {
			return "", fmt.Errorf("%s needs the data-point path, which needs a broker", name)
		}
		return "mqtt", s.cloud.ModeCtrl(method)
	}
	if s.local.Available() && !s.noLocalCtl {
		if err := s.local.ModeCtrl(ctx, method, s.nextSeq()); err == nil {
			return "local", nil
		} else {
			log.Printf("%s: local mds path failed (%v), falling back", name, err)
		}
	}
	if s.cloud.Ready() {
		if err := s.cloud.ModeCtrl(method); err == nil {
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
	seq := s.nextSeq()
	// Both the HTTP handler and the HA bridge come through here. Logging the
	// bytes is how you tell "same command, different result" from "not the same
	// command at all".
	log.Printf("modectrl: method %d seq %d param %x", method, seq, param)
	if s.local.Available() && !s.noLocalCtl {
		if err := s.local.ModeCtrlParam(ctx, method, seq, param); err == nil {
			return "local", nil
		}
		log.Printf("modectrl %d: local failed, falling back", method)
	}
	if s.cloud.Ready() {
		return "mqtt", s.cloud.ModeCtrlParam(method, seq, param)
	}
	return "", fmt.Errorf("no channel available")
}

type server struct {
	client *client.Client
	disc   *client.Discoverer
	cloud  *cloud.Cloud
	local  *Local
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
	seq    atomic.Uint64
	addSem chan struct{} // one TimerRequest in flight, see timerSlot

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

// Run configures x10-ctl from the command line and serves until signalled.
func Run() {
	var (
		addr    = flag.String("addr", ":8080", "listen address for the web UI")
		host    = flag.String("host", "", "robot IP (default: learned from the UDP 9667 broadcast)")
		port    = flag.Int("port", 9668, "robot control port")
		sn      = flag.String("sn", "", "device serial (default: learned from broadcast)")
		uid     = flag.String("user-id", "", "account id (default: learned from broadcast)")
		noUser  = flag.Bool("no-user", false, "omit user_id from SocketVerify")
		cache   = flag.String("cache", "x10-ctl-discovery.json", "where to cache the discovered identity")
		timeout = flag.Duration("timeout", 6*time.Second, "per-request robot timeout")

		// MQTT. Beep, battery and drying are data points, and SocketTransData
		// has no DP-number field, so none of them are reachable over 9668 -
		// see dp.go. Both paths exist because they answer different questions:
		// internal needs nothing else running, external puts the robot and other
		// clients on one broker.
		// Off by default. Everything the UI does now has a bus path, and the
		// broker was only ever a way in from outside the robot. Wash, descale
		// and cut-hair are the exception - no bus encoding yet - and they say so
		// rather than failing quietly.
		mqttMode   = flag.String("mqtt", "off", "MQTT path: off, internal (embedded broker), external (join a broker)")
		mqttListen = flag.String("mqtt-listen", ":8883", "internal: listen address for the embedded broker")
		mqttCert   = flag.String("mqtt-cert", "x10-ctl-broker.crt", "internal: TLS certificate, self-signed and written if absent")
		mqttKey    = flag.String("mqtt-key", "x10-ctl-broker.key", "internal: TLS key")
		mqttBroker = flag.String("mqtt-broker", "", "external: broker host:port, e.g. broker.example.lan:8883")
		mqttCA     = flag.String("mqtt-ca", "", "external: CA bundle for the broker (default: system roots)")
		mqttPlain  = flag.Bool("mqtt-plain", false, "speak MQTT without TLS - testing only, the robot will not")
		mqttSkip   = flag.Bool("mqtt-insecure", false, "external: skip broker certificate verification")
		mqttApp    = flag.String("mqtt-app", "eufy_home", "topic app-name segment; the robot drops it after a reset and the live topic wins")
		mqttID     = flag.String("mqtt-client-id", "", "external: client id (default: x10-ctl-<random>)")
		mqttPoll   = flag.Duration("mqtt-poll", 60*time.Second, "DP 153 clock poll interval, as the app does; 0 disables")
		apFallback = flag.String("ap-fallback", "", "SSID for an access point to raise when wlan0 has no address; empty disables it")
		apPass     = flag.String("ap-pass", "", "password for that access point, empty for open")
		apGrace    = flag.Duration("ap-grace", 90*time.Second, "how long wlan0 may be down before the access point goes up")
		noLocalCtl = flag.Bool("no-local-ctrl", false, "do not route movement through the on-device mds bus, even when available")
		haOn       = flag.Bool("ha", false, "publish Home Assistant autodiscovery to a broker")
		haBroker   = flag.String("ha-broker", "", "ha: broker host:port (default: --mqtt-broker)")
		haCA       = flag.String("ha-ca", "", "ha: CA bundle for that broker (default: --mqtt-ca)")
		haSkip     = flag.Bool("ha-insecure", false, "ha: skip broker certificate verification")
		haPlain    = flag.Bool("ha-plain", false, "ha: speak MQTT without TLS")
		haUser     = flag.String("ha-user", "", "ha: broker username, if it wants one")
		haPass     = flag.String("ha-pass", "", "ha: broker password (shows in ps, prefer -ha-pass-file)")
		haPassFile = flag.String("ha-pass-file", "", "ha: file holding the broker password")
		haEvery    = flag.Duration("ha-interval", 10*time.Second, "ha: how often to look for changed state")

		// The robot's own cloud, served on the robot. Off unless asked for: it
		// wants :80 and only means anything when the robot is configured to
		// reach its cloud here. See cloudapi.go.
		apiAddr   = flag.String("api-addr", "", "serve the robot's cloud API here, e.g. :80; empty disables it")
		apiDir    = flag.String("api-dir", "cloudapi", "api: directory holding the captured payloads")
		apiBroker = flag.String("api-broker", "127.0.0.1:8883", "api: broker host:port to advertise in get_mqtt_info")
		apiCA     = flag.String("api-ca", "", "api: certificate handed over as the broker CA (default: --mqtt-cert)")
	)
	for _, e := range extensions {
		if e.flags != nil {
			e.flags()
		}
	}
	flag.Parse()

	// robotapp arms every file in the schedule dir, backup copies included.
	strays, err := strayScheduleTimers()
	if err != nil {
		log.Printf("schedule: read strays: %v", err)
	}
	if moved, err := quarantineStraySchedules(); err != nil {
		log.Printf("schedule: quarantine failed: %v", err)
	} else if len(moved) > 0 {
		log.Printf("schedule: moved %d stray file(s) to %s: %s - armed until the next reboot",
			len(moved), scheduleQuarantine, strings.Join(moved, ", "))
	}

	c := client.NewClient(*host, *port, *sn, *uid, *timeout)
	d := client.NewDiscoverer(*cache)
	cloud := cloud.NewCloud(*sn, *mqttApp)
	local := NewLocal()

	stop := make(chan struct{})
	// Explicit flags win over discovery; otherwise the listener fills them in.
	if *sn == "" {
		go d.Run(c, stop)
		if last := d.Last(); last != nil {
			cloud.SetIdentity(last.DeviceSN)
		}
	} else {
		log.Printf("identity from flags: %s at %s", *sn, *host)
	}
	if *noUser {
		h, _, s, _ := c.Identity()
		c.SetIdentity(h, s, "")
		log.Print("user_id omitted from SocketVerify (--no-user)")
	}

	if bus, err := buildBus(*mqttMode, cloud, busOpts{
		listen: *mqttListen, cert: *mqttCert, key: *mqttKey,
		broker: *mqttBroker, ca: *mqttCA, plain: *mqttPlain,
		insecure: *mqttSkip, clientID: *mqttID,
	}); err != nil {
		log.Fatalf("mqtt: %v", err)
	} else if bus != nil {
		cloud.SetBus(bus)
		go bus.Run(stop)
		// Discovery learns the serial from UDP 9667; MQTT topics need the same
		// value, so keep them in step rather than making the user pass --sn.
		go followDiscovery(d, cloud, stop)
		if *mqttPoll > 0 {
			// Without this the robot stays silent: it dumps state once at
			// session setup, long before we join the broker. See PollStatus.
			log.Printf("mqtt: polling DP %d every %s", dp.DPWorkStatus, *mqttPoll)
			go cloud.Poll(*mqttPoll, stop)
		}
	} else {
		log.Print("mqtt: disabled (--mqtt=off); beep, battery and drying are unavailable")
	}

	if local.Available() {
		// The bus publishes BatteryInfo every 2 s regardless of session, which
		// is the one thing the data-point channel structurally cannot do.
		log.Print("local: on-device tools present, using the chassis bus for battery")
		// Schedules are wall-clock, so a robot that boots thinking it is 1970
		// quietly never cleans. Nothing else on the device sets the clock.
		local.RestoreClock()
		go local.WatchBattery(stop)
		// Work status too: same reason, and the same accumulate-and-remember
		// shape, because the reports are partial.
		go local.WatchStatus(stop)
		go local.WatchSensors(stop)
		go local.WatchPose(stop)
	} else {
		log.Print("local: not on the robot, telemetry and beep stay on the MQTT path")
	}

	s := &server{client: c, disc: d, cloud: cloud, local: local, noLocalCtl: *noLocalCtl, start: time.Now(), addSem: make(chan struct{}, 1)}

	// The lidar needs about a second after power-on before it reports a full
	// sweep; the camera is streaming within one frame. Both leases are long
	// enough to survive a page that polls once a second and a user who pauses
	// to look at something.
	s.laser = newHold("laser", 20*time.Second, 1200*time.Millisecond, local.LaserPower)
	// Dropping the stream drops the light with it: an LED left on by a closed
	// tab is worse than a stale frame, and light without a camera is pointless.
	s.camera = newHold("camera", 20*time.Second, 0, func(ctx context.Context, on bool) error {
		if !on && s.lightLevel() > 0 {
			if err := local.CameraLight(ctx, 0); err != nil {
				log.Printf("camera: light off: %v", err)
			}
			s.setLight(0)
		}
		return local.CameraStream(ctx, on)
	})
	if local.Available() {
		go s.laser.Sweep(stop)
		go s.camera.Sweep(stop)
	}
	if len(strays) > 0 && local.Available() {
		go s.disarmStrays(strays)
	}

	if *haOn {
		if *haPassFile != "" {
			b, err := os.ReadFile(*haPassFile)
			if err != nil {
				log.Fatalf("ha: %v", err)
			}
			*haPass = strings.TrimSpace(string(b))
		}
		startHA(&haConfig{
			srv: s, sn: *sn, disc: d,
			broker: pick(*haBroker, *mqttBroker), ca: pick(*haCA, *mqttCA),
			insecure: *haSkip, plain: *haPlain,
			user: *haUser, pass: *haPass, every: *haEvery,
		}, stop)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/command", s.handleCommand)
	mux.HandleFunc("/api/mqtt", s.handleMQTT)
	mux.HandleFunc("/api/dp", s.handleDP)
	mux.HandleFunc("/api/camera.jpg", s.handleCamera)
	mux.HandleFunc("/api/camera", s.handleCameraMeta)
	mux.HandleFunc("/api/map.png", s.handleMap)
	mux.HandleFunc("/api/map", s.handleValetudoMap)
	mux.HandleFunc("/api/schedules", s.handleSchedules)
	mux.HandleFunc("/api/lidar", s.handleLidar)
	mux.HandleFunc("/api/rooms", s.handleRooms)
	mux.HandleFunc("/api/roomclean", s.handleRoomClean)
	mux.HandleFunc("/api/zoneclean", s.handleZoneClean)
	mux.HandleFunc("/api/spotclean", s.handleSpotClean)
	mux.HandleFunc("/api/move", s.handleMove)
	mux.HandleFunc("/api/camera/light", s.handleCameraLight)
	mux.HandleFunc("/api/station", s.handleStation)
	mux.HandleFunc("/api/wash", s.handleWash)
	mux.HandleFunc("/api/dry", s.handleDry)
	mux.HandleFunc("/api/peakcharge", s.handlePeakCharge)
	mux.HandleFunc("/api/wifi", s.handleWiFi)
	mux.HandleFunc("/api/time", s.handleTime)
	mux.HandleFunc("/api/pose", s.handlePose)
	mux.HandleFunc("/api/roomsettings", s.handleRoomSettings)
	mux.HandleFunc("/api/roomrename", s.handleRoomRename)
	mux.HandleFunc("/api/roomsbatch", s.handleRoomsBatch)
	mux.HandleFunc("/api/roomsmerge", s.handleRoomsMerge)
	mux.HandleFunc("/api/roomdivide", s.handleRoomDivide)
	mux.HandleFunc("/api/maprevert", s.handleMapRevert)
	mux.HandleFunc("/api/zones", s.handleZones)
	mux.HandleFunc("/api/sensors", s.handleSensors)
	mux.HandleFunc("/api/manual", s.handleManualMode)
	mux.HandleFunc("/api/mds", s.handleMDS)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/undisturbed", s.handleUndisturbed)
	mux.HandleFunc("/api/volume", s.handleVolume)
	mux.HandleFunc("/api/dust", s.handleDust)
	mux.HandleFunc("/api/unisettings", s.handleUniSettings)
	mux.HandleFunc("/api/consumables", s.handleConsumables)
	mux.HandleFunc("/api/schedule", s.handleSchedule)
	mux.HandleFunc("/api/schedulerooms", s.handleScheduleRooms)

	if *apFallback != "" {
		go s.WatchWiFi(stop, *apFallback, *apPass, *apGrace)
	}

	// Before the cloud API, so its hooks are set when the robot first asks.
	for _, e := range extensions {
		if e.start != nil {
			log.Printf("extension: %s", e.name)
			e.start(s, stop)
		}
	}

	if *apiAddr != "" {
		startCloudAPI(*apiAddr, *apiDir, *apiBroker, pick(*apiCA, *mqttCert), stop)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("x10-ctl -> http://%s", *addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	close(stop)
	log.Print("shutting down")
	_ = srv.Close()
}

type busOpts struct {
	listen, cert, key    string
	broker, ca, clientID string
	plain, insecure      bool
}

// buildBus turns --mqtt into a transport. A nil Bus with a nil error means the
// user asked for off.
func buildBus(mode string, cloud *cloud.Cloud, o busOpts) (mqtt.Bus, error) {
	switch mode {
	case "off", "none", "":
		return nil, nil

	case "internal":
		return mqtt.NewBrokerBus(o.listen, o.cert, o.key, o.plain, cloud.Handle)

	case "external":
		if o.broker == "" {
			return nil, fmt.Errorf("--mqtt=external needs --mqtt-broker host:port")
		}
		id := o.clientID
		if id == "" {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			id = "x10-ctl-" + hex.EncodeToString(b)
		}
		return mqtt.NewClientBus(o.broker, id, o.ca, o.insecure, o.plain, cloud.Handle), nil
	}
	return nil, fmt.Errorf("unknown --mqtt mode %q (internal, external, off)", mode)
}

// followDiscovery keeps the MQTT topics pointed at whatever serial the UDP
// broadcast reports, so neither path needs hand-written config.
func followDiscovery(d *client.Discoverer, cloud *cloud.Cloud, stop <-chan struct{}) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if last := d.Last(); last != nil {
				cloud.SetIdentity(last.DeviceSN)
			}
		}
	}
}

// startCloudAPI serves the robot's own cloud API on its own listener.
func startCloudAPI(addr, dir, broker, ca string, stop <-chan struct{}) {
	host, portStr, err := net.SplitHostPort(broker)
	if err != nil {
		log.Fatalf("api: --api-broker %q is not host:port: %v", broker, err)
	}
	bp, err := strconv.Atoi(portStr)
	if err != nil {
		log.Fatalf("api: --api-broker port %q: %v", portStr, err)
	}
	cloud.ServeCloudAPI(cloud.NewCloudAPI(dir, host, bp, ca), addr, stop)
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

func (s *server) handleCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var body struct {
		Cmd string `json:"cmd"`
		Seq uint64 `json:"seq"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad json"})
		return
	}

	// Data-point commands leave over MQTT or the on-device path; movement
	// leaves over 9668. The name alone decides, so the page does not have to
	// know which channel it is on.
	if fn, ok := dpCommands[strings.ToLower(body.Cmd)]; ok {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		via, err := fn(s, ctx)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "bus": via})
			return
		}
		// Fire and forget either way: the robot answers with a protocol 1 report
		// on its own schedule, not with an ack on this topic.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "command": body.Cmd, "bus": via})
		return
	}

	// Movement, in order of preference: the on-device mds channel first because
	// it needs no broker and no cloud, then MQTT, then 9668 last.
	//
	// 9668 is last because it is broken, not because it is least preferred in
	// principle. Confirmed 2026-07-30: cloud_cli logs
	// `SSL RECV: 080801120408061001` for a gohome frame and then does nothing -
	// no dispatch, no response, robot stationary. The same method as DP 152
	// runs the full chain and drove the robot to its dock.
	if method, ok := client.Methods[strings.ToLower(body.Cmd)]; ok {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		if via, err := s.runMethod(ctx, body.Cmd, method); err == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "command": body.Cmd, "bus": via, "method": method,
			})
			return
		}
	}

	res, err := s.client.Command(body.Cmd, body.Seq)
	if err != nil {
		replyErr(w, http.StatusOK, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleMQTT reports the bus, the learned topics and every data point the robot
// has reported this run.
func (s *server) handleMQTT(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cloud.State())
}

// handleDP sends one arbitrary data point. Raw DPs take hex (a protobuf body, wrapped and
// base64ed here); Bool, Value, Enum and String DPs take a bare JSON value.
func (s *server) handleDP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var body struct {
		DP    int             `json:"dp"`
		Hex   string          `json:"hex"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad json"})
		return
	}
	if body.DP <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "dp is required"})
		return
	}

	var value any
	switch {
	case len(body.Value) > 0:
		if err := json.Unmarshal(body.Value, &value); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad value"})
			return
		}
	default:
		raw, err := hex.DecodeString(body.Hex)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad hex"})
			return
		}
		value = dp.DPValue(raw)
	}

	if err := s.cloud.SendDP(map[string]any{strconv.Itoa(body.DP): value}); err != nil {
		replyErr(w, http.StatusOK, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "dp": body.DP, "name": dp.DPName(body.DP), "value": value,
	})
}
