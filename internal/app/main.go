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
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dhumpf/x10-ctl/internal/client"
	"github.com/dhumpf/x10-ctl/internal/cloud"
	"github.com/dhumpf/x10-ctl/internal/dp"
	"github.com/dhumpf/x10-ctl/internal/mqtt"
)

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
	// The ids are read first: once moved, nothing on disk says which timer is
	// armed. With no complete listing, nothing moves.
	strays, err := strayScheduleTimers()
	if err != nil {
		log.Printf("schedule: read strays, nothing moved: %v", err)
	} else if len(strays) > 0 {
		// Record the armed strays before their files move. A crash between the
		// move and the disarm would otherwise leave a timer armed with nothing
		// on disk, this boot, to find it by.
		if serr := saveArmed(loadArmed().merge(armedAfter(strays, disarmResult{}, false))); serr != nil {
			log.Printf("schedule: pre-quarantine armed record not saved: %v", serr)
		}
		quarantineStrays(strays)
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

	// Before HA, the extensions and HTTP start: nothing else sends a
	// TimerRequest yet, so no ADD can take a stray's id mid-cleanup.
	// What an earlier start in this boot left armed is still armed.
	s.strayArmed = loadArmed()
	if len(strays) > 0 {
		var now, resolved strayArmed
		if local.Available() {
			log.Printf("schedule: disarming %d stray timer(s) before serving", len(strays))
			now, resolved = s.disarmStrays(strays)
		} else {
			now = armedAfter(strays, disarmResult{}, false)
		}
		// Drop what this run resolved before merging, so a confirmed DELETE does
		// not come back through the saved state.
		s.strayArmed = s.strayArmed.merge(now).without(resolved)
		if err := saveArmed(s.strayArmed); err != nil {
			log.Printf("schedule: armed strays not saved: %v", err)
		}
	}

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

	if *haOn {
		if *haPassFile != "" {
			b, err := os.ReadFile(*haPassFile)
			if err != nil {
				log.Fatalf("ha: %v", err)
			}
			// Keep the password bytes as they are, dropping only one trailing
			// line terminator the editor or `echo` left. Trimming all space
			// would change a password that ends in one.
			*haPass = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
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
