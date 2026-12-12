package main

// Paired phones (copied from Burrow's devices.go and cut down to Muster's one
// owner). The web UI shows a pairing QR code; the app completes the exchange in
// devchan.go, then every request runs inside the encrypted channel at /api/d.
// Inside, a phone reaches the tool catalog with full access, plus a few
// endpoints of its own (deviceRoutes).

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	pairTTL         = 10 * time.Minute
	devSessionTTL   = time.Hour
	devSessionsMax  = 8 // per device; the oldest goes first
	replayWindow    = 4096
	pairLimit       = 20 // failed pairing attempts per address per 15 minutes
	helloLimit      = 60 // failed session handshakes per address per 15 minutes
	pairCodesPerUse = 3  // codes open at once
)

type pairCode struct {
	key        []byte
	expires    time.Time
	used       bool
	deviceID   string
	deviceName string
}

type devSession struct {
	deviceID string
	key      []byte
	created  time.Time
	expires  time.Time
	mu       sync.Mutex
	top      uint64
	seen     map[uint64]bool
}

// accept records message number n and reports whether it is new. Numbers more
// than replayWindow below the highest one seen are refused outright.
func (s *devSession) accept(n uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n == 0 || (s.top >= replayWindow && n <= s.top-replayWindow) || s.seen[n] {
		return false
	}
	s.seen[n] = true
	if n > s.top {
		s.top = n
	}
	if len(s.seen) > 2*replayWindow {
		for k := range s.seen {
			if k+replayWindow <= s.top {
				delete(s.seen, k)
			}
		}
	}
	return true
}

type devState struct {
	mu       sync.Mutex
	codes    map[string]*pairCode
	sessions map[string]*devSession
}

func newDevState() *devState {
	return &devState{codes: map[string]*pairCode{}, sessions: map[string]*devSession{}}
}

func (d *devState) sweep() {
	t := time.Now()
	for id, c := range d.codes {
		if t.After(c.expires.Add(pairTTL)) { // kept a while after expiry so the web UI can show the result
			delete(d.codes, id)
		}
	}
	for id, s := range d.sessions {
		if t.After(s.expires) {
			delete(d.sessions, id)
		}
	}
}

// dropDeviceSessions ends a removed device's sessions, or every session with id "".
func (a *App) dropDeviceSessions(deviceID string) {
	a.dev.mu.Lock()
	defer a.dev.mu.Unlock()
	for id, s := range a.dev.sessions {
		if deviceID == "" || s.deviceID == deviceID {
			delete(a.dev.sessions, id)
		}
	}
}

func (a *App) removeDevice(id string) {
	_, _ = a.st.exec(`DELETE FROM devices WHERE id=?`, id)
	a.dropDeviceSessions(id)
	go a.tether.reconcile()
}

func (a *App) deviceExists(id string) bool {
	var one int
	return a.st.db.QueryRow(`SELECT 1 FROM devices WHERE id=?`, id).Scan(&one) == nil
}

// ---- addresses the app is given ----

// lanURL is the address phones use at home: the setting, or else the address
// this browser used, unless that is the public address or loopback.
func (a *App) lanURL(r *http.Request) string {
	if v := a.st.get("lan_url"); v != "" {
		return v
	}
	if v := strings.TrimSpace(a.cfg.LANURL); v != "" {
		return strings.TrimRight(v, "/")
	}
	if r == nil {
		return ""
	}
	host := r.Host
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	if h == "" || h == "localhost" || strings.ContainsAny(host, "/\\@ ") {
		return ""
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return ""
	}
	if pu, err := url.Parse(a.st.get("public_url")); err == nil && strings.EqualFold(pu.Host, host) {
		return ""
	}
	return "https://" + host
}

// certPins are the SHA-256 fingerprints of the certificate Muster presents, for
// the app to pin when the certificate isn't publicly trusted (the self-signed one).
func (a *App) certPins() []string {
	if a.certs == nil {
		return []string{}
	}
	c, _ := a.certs.get(nil)
	if c == nil || len(c.Certificate) == 0 {
		return []string{}
	}
	sum := sha256.Sum256(c.Certificate[0])
	return []string{base64.RawURLEncoding.EncodeToString(sum[:])}
}

// serverInfo is what a device learns about the server, inside the channel.
func (a *App) serverInfo(deviceID, deviceName string, r *http.Request) map[string]any {
	return map[string]any{
		"device_id":   deviceID,
		"device_name": deviceName,
		"lan":         a.lanURL(r),
		"public":      a.st.get("public_url"),
		"pins":        a.certPins(),
		"version":     version,
		"ttl":         int(devSessionTTL.Seconds()),
		"tether":      a.tether.running(),
		// the private relay's ticket, so the phone uses the same relay as the bridge;
		// it carries the relay's access token, and only paired phones get it, inside the channel
		"tether_server": a.tetherServer(),
	}
}

// tetherServer is the private relay's ticket while the bridge runs, else "".
func (a *App) tetherServer() string {
	if a.tether.running() == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv("MUSTER_TETHER_SERVER"))
}

// ---- pairing, from the web UI ----

type PairStart struct {
	ID      string
	Link    string
	QR      string // data: URL of a PNG
	Expires int64
	LAN     string
	Public  string
}

func (a *App) startPairing(r *http.Request) (PairStart, error) {
	lan, pub := a.lanURL(r), a.st.get("public_url")
	if lan == "" && pub == "" {
		return PairStart{}, errors.New("open Muster by its home address (not localhost) to pair a phone")
	}
	id, key := make([]byte, chIDLen), make([]byte, 32)
	_, _ = rand.Read(id)
	_, _ = rand.Read(key)
	hid := hex.EncodeToString(id)
	a.dev.mu.Lock()
	a.dev.sweep()
	open := 0
	for _, c := range a.dev.codes {
		if !c.used && time.Now().Before(c.expires) {
			open++
		}
	}
	if open >= pairCodesPerUse || len(a.dev.codes) > 100 {
		a.dev.mu.Unlock()
		return PairStart{}, errors.New("too many pairing codes open; wait ten minutes")
	}
	exp := time.Now().Add(pairTTL)
	a.dev.codes[hid] = &pairCode{key: key, expires: exp}
	a.dev.mu.Unlock()

	b64 := base64.RawURLEncoding.EncodeToString
	q := url.Values{}
	q.Set("v", "1")
	q.Set("c", b64(id))
	q.Set("k", b64(key))
	if lan != "" {
		q.Set("lan", lan)
	}
	if pub != "" {
		q.Set("pub", pub)
	}
	if pins := a.certPins(); len(pins) > 0 {
		q.Set("pin", pins[0])
	}
	link := "muster://pair?" + q.Encode()
	png, err := qrcode.Encode(link, qrcode.Medium, 480)
	if err != nil {
		return PairStart{}, err
	}
	return PairStart{ID: hid, Link: link, QR: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), Expires: exp.Unix(), LAN: lan, Public: pub}, nil
}

// pairStatus is polled by the Settings page while a code is shown.
func (a *App) pairStatus(w http.ResponseWriter, r *http.Request) {
	a.dev.mu.Lock()
	c := a.dev.codes[r.PathValue("id")]
	out := map[string]any{"status": "expired"}
	switch {
	case c == nil:
	case c.used && c.deviceID != "":
		out = map[string]any{"status": "paired", "device": c.deviceName}
	case c.used || time.Now().After(c.expires):
	default:
		out = map[string]any{"status": "waiting", "expires": c.expires.Unix()}
	}
	a.dev.mu.Unlock()
	jsonOut(w, 200, out)
}

// ---- device list ----

type Device struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	Model      string `json:"model"`
	AppVersion string `json:"app_version"`
	Created    int64  `json:"created"`
	LastSeen   int64  `json:"last_seen"`
	LastIP     string `json:"last_ip"`
	LastVia    string `json:"last_via"`
}

func (a *App) devices() []Device {
	rows, err := a.st.db.Query(`SELECT id,name,platform,model,app_version,created,last_seen,last_ip,last_via FROM devices ORDER BY created DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		if rows.Scan(&d.ID, &d.Name, &d.Platform, &d.Model, &d.AppVersion, &d.Created, &d.LastSeen, &d.LastIP, &d.LastVia) == nil {
			out = append(out, d)
		}
	}
	return out
}

// ---- the channel endpoints ----

func chErr(w http.ResponseWriter, code int, msg string) { jsonErr(w, code, msg) }

func chBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil || len(b) == 0 || b[0] != chVersion {
		chErr(w, 400, "bad request")
		return nil, false
	}
	return b, true
}

func chReply(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func peerOf(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// handlePair completes a pairing started in the web UI.
func (a *App) handlePair(w http.ResponseWriter, r *http.Request) {
	ipKey := "pair:" + peerOf(r)
	if !a.logins.take(ipKey, pairLimit, 15*time.Minute) {
		chErr(w, 429, "too many attempts; wait 15 minutes")
		return
	}
	req, ok := chBody(w, r, 8<<10)
	if !ok {
		return
	}
	const head = 1 + chIDLen + chNonce + chEK + chX
	if len(req) < head+2+chMAC {
		chErr(w, 400, "bad request")
		return
	}
	n := int(binary.BigEndian.Uint16(req[head:]))
	if len(req) != head+2+n+chMAC {
		chErr(w, 400, "bad request")
		return
	}
	codeID := hex.EncodeToString(req[1 : 1+chIDLen])
	nonce := req[1+chIDLen : 1+chIDLen+chNonce]
	ek := req[1+chIDLen+chNonce : 1+chIDLen+chNonce+chEK]
	cx := req[head-chX : head]
	sealedInfo := req[head+2 : head+2+n]
	mac := req[len(req)-chMAC:]

	a.dev.mu.Lock()
	c := a.dev.codes[codeID]
	valid := c != nil && !c.used && time.Now().Before(c.expires) && hmac32Equal(chMac(chKey(c.key, "muster-v1 pair auth"), req[:len(req)-chMAC]), mac)
	var kqr []byte
	if valid {
		c.used = true // one try with a correct code, whatever happens next
		kqr = c.key
	}
	a.dev.mu.Unlock()
	if !valid {
		chErr(w, 403, "this pairing code is wrong, expired or already used")
		return
	}

	infoKey := chKey(append(append([]byte{}, kqr...), nonce...), "muster-v1 pair info")
	plain, err := chOpen(infoKey, sealedInfo, req[:head+2])
	var info struct{ Name, Platform, Model, AppVersion string }
	if err != nil || json.Unmarshal(plain, &info) != nil {
		chErr(w, 400, "bad request")
		return
	}
	ct, sx, ss, err := kemReply(ek, cx)
	if err != nil {
		chErr(w, 400, "bad request")
		return
	}
	devID := make([]byte, chIDLen)
	sNonce := make([]byte, chNonce)
	_, _ = rand.Read(devID)
	_, _ = rand.Read(sNonce)
	replyHead := concat([]byte{chVersion}, devID, sNonce, ct, sx)
	prk, th := chPRK(kqr, ss, req, replyHead)
	dk := chExpand(prk, "muster-v1 device key")
	hid := hex.EncodeToString(devID)
	name := trunc(strings.TrimSpace(info.Name), 80)
	if name == "" {
		name = "Phone"
	}
	sealedDK, err := a.st.sealJSON(dk)
	if err != nil {
		chErr(w, 500, "could not save the device")
		return
	}
	if _, err = a.st.exec(`INSERT INTO devices(id,name,platform,model,app_version,key,created,last_seen,last_ip,last_via) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		hid, name, trunc(info.Platform, 20), trunc(info.Model, 80), trunc(info.AppVersion, 40), sealedDK, now(), now(), peerOf(r), a.via(r)); err != nil {
		chErr(w, 500, "could not save the device")
		return
	}
	a.dev.mu.Lock()
	c.deviceID, c.deviceName = hid, name
	a.dev.mu.Unlock()
	payload, _ := json.Marshal(a.serverInfo(hid, name, r))
	log.Printf("devices: paired %q (%s)", name, info.Platform)
	chReply(w, concat(replyHead, chSeal(chExpand(prk, "muster-v1 pair payload"), payload, th)))
}

// handleHello starts a session for a paired device.
func (a *App) handleHello(w http.ResponseWriter, r *http.Request) {
	ipKey := "hello:" + peerOf(r)
	if !a.logins.take(ipKey, helloLimit, 15*time.Minute) {
		chErr(w, 429, "too many attempts; wait 15 minutes")
		return
	}
	req, ok := chBody(w, r, 4<<10)
	if !ok {
		return
	}
	if len(req) != 1+chIDLen+chNonce+chEK+chX+chMAC {
		chErr(w, 400, "bad request")
		return
	}
	devID := hex.EncodeToString(req[1 : 1+chIDLen])
	ek := req[1+chIDLen+chNonce : 1+chIDLen+chNonce+chEK]
	cx := req[1+chIDLen+chNonce+chEK : len(req)-chMAC]
	var dk, sealedDK []byte
	var name string
	found := a.st.db.QueryRow(`SELECT key,name FROM devices WHERE id=?`, devID).Scan(&sealedDK, &name) == nil
	if found && a.st.openJSON(sealedDK, &dk) != nil {
		found = false
	}
	if !found || len(dk) != 32 {
		found = false
		dk = make([]byte, 32) // same work either way
	}
	if !hmac32Equal(chMac(chKey(dk, "muster-v1 hello auth"), req[:len(req)-chMAC]), req[len(req)-chMAC:]) || !found {
		chErr(w, 401, "this device isn't paired")
		return
	}
	ct, sx, ss, err := kemReply(ek, cx)
	if err != nil {
		chErr(w, 400, "bad request")
		return
	}
	sid := make([]byte, chIDLen)
	sNonce := make([]byte, chNonce)
	_, _ = rand.Read(sid)
	_, _ = rand.Read(sNonce)
	exp := time.Now().Add(devSessionTTL)
	var e [8]byte
	binary.BigEndian.PutUint64(e[:], uint64(exp.Unix()))
	replyHead := concat([]byte{chVersion}, sid, sNonce, ct, sx, e[:])
	prk, th := chPRK(dk, ss, req, replyHead)

	s := &devSession{deviceID: devID, key: chExpand(prk, "muster-v1 session"), created: time.Now(), expires: exp, seen: map[uint64]bool{}}
	a.dev.mu.Lock()
	a.dev.sweep()
	var mine []string
	for id, x := range a.dev.sessions {
		if x.deviceID == devID {
			mine = append(mine, id)
		}
	}
	for len(mine) >= devSessionsMax { // drop the oldest
		oldest := 0
		for i, id := range mine {
			if a.dev.sessions[id].created.Before(a.dev.sessions[mine[oldest]].created) {
				oldest = i
			}
		}
		delete(a.dev.sessions, mine[oldest])
		mine = append(mine[:oldest], mine[oldest+1:]...)
	}
	a.dev.sessions[hex.EncodeToString(sid)] = s
	a.dev.mu.Unlock()
	_, _ = a.st.exec(`UPDATE devices SET last_seen=?, last_ip=?, last_via=? WHERE id=?`, now(), peerOf(r), a.via(r), devID)
	payload, _ := json.Marshal(a.serverInfo(devID, name, r))
	chReply(w, concat(replyHead, chSeal(chExpand(prk, "muster-v1 hello payload"), payload, th)))
}

// via tells the device list whether a device came in at home or through the bridge.
func (a *App) via(r *http.Request) string {
	if viaTether(r) {
		return "tether"
	}
	return "lan"
}

func hmac32Equal(a, b []byte) bool { return len(a) == len(b) && hmacEqual(string(a), string(b)) }

func concat(parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// innerReq is the header of a request inside the tunnel.
type innerReq struct {
	Method string            `json:"m"`
	URL    string            `json:"u"`
	Header map[string]string `json:"h"`
	Length *int64            `json:"l"`
}

var innerHeaders = []string{"Content-Type", "Accept", "Range"} // Range: an app download picks up where it stopped

type deviceKey struct{}

func deviceOf(r *http.Request) string {
	v, _ := r.Context().Value(deviceKey{}).(string)
	return v
}

// handleTunnel decrypts one request from a device, runs it, and encrypts the reply.
func (a *App) handleTunnel(w http.ResponseWriter, r *http.Request) {
	br := bufio.NewReaderSize(r.Body, 64<<10)
	var head [1 + chIDLen + 8]byte
	if _, err := io.ReadFull(br, head[:]); err != nil || head[0] != chVersion {
		chErr(w, 400, "bad request")
		return
	}
	sid := hex.EncodeToString(head[1 : 1+chIDLen])
	msg := binary.BigEndian.Uint64(head[1+chIDLen:])
	a.dev.mu.Lock()
	s := a.dev.sessions[sid]
	if s != nil && time.Now().After(s.expires) {
		delete(a.dev.sessions, sid)
		s = nil
	}
	a.dev.mu.Unlock()
	// "session" tells the app to run a new handshake and send the request again
	if s == nil || !a.deviceExists(s.deviceID) {
		chErr(w, 401, "session")
		return
	}
	msgNo := string(head[1+chIDLen:])
	in := newSegReader(br, chExpand(s.key, "muster-v1 c2s "+msgNo), head[:], func() error {
		if !s.accept(msg) {
			return errChReplay
		}
		return nil
	})
	hb, err := readFrame(in)
	var ih innerReq
	if err == nil {
		err = json.Unmarshal(hb, &ih)
	}
	if err != nil {
		if errors.Is(err, errChReplay) {
			chErr(w, 409, "replayed message")
		} else {
			chErr(w, 400, "bad message")
		}
		return
	}
	switch ih.Method {
	case http.MethodGet, http.MethodPost:
	default:
		chErr(w, 400, "bad message")
		return
	}
	pu, err := url.ParseRequestURI(ih.URL)
	if err != nil || pu.Scheme != "" || pu.Host != "" || !strings.HasPrefix(pu.Path, "/api/") {
		chErr(w, 400, "bad message")
		return
	}
	ir, err := http.NewRequestWithContext(context.WithValue(r.Context(), deviceKey{}, s.deviceID), ih.Method, ih.URL, in)
	if err != nil {
		chErr(w, 400, "bad message")
		return
	}
	ir.RemoteAddr, ir.TLS, ir.Host, ir.Proto = r.RemoteAddr, r.TLS, r.Host, r.Proto
	for _, k := range innerHeaders {
		if v := ih.Header[k]; v != "" {
			ir.Header.Set(k, v)
		}
	}
	ir.ContentLength = -1
	if ih.Length != nil && *ih.Length >= 0 {
		ir.ContentLength = *ih.Length
	}
	_ = http.NewResponseController(w).EnableFullDuplex()
	iw := &innerWriter{outer: w, key: chExpand(s.key, "muster-v1 s2c "+msgNo), aad: head[:], header: http.Header{}}
	a.devMux.ServeHTTP(iw, ir)
	iw.finish()
}

// innerWriter is the http.ResponseWriter handlers see inside the tunnel. The
// reply's status and headers go into the encrypted stream as its JSON header.
type innerWriter struct {
	outer    http.ResponseWriter
	key, aad []byte
	header   http.Header
	seg      *segWriter
	wrote    bool
}

func (w *innerWriter) Header() http.Header { return w.header }

func (w *innerWriter) WriteHeader(code int) {
	if w.wrote || code < 200 {
		return
	}
	w.wrote = true
	oh := w.outer.Header()
	oh.Set("Content-Type", "application/octet-stream")
	oh.Set("Cache-Control", "no-store")
	oh.Del("Content-Length")
	w.outer.WriteHeader(200)
	_, _ = w.outer.Write([]byte{chVersion})
	rc := http.NewResponseController(w.outer)
	w.seg = newSegWriter(w.outer, w.key, w.aad, func() { _ = rc.Flush() })
	h := map[string]string{}
	for k, v := range w.header {
		if len(v) > 0 {
			h[k] = v[0]
		}
	}
	b, _ := json.Marshal(map[string]any{"s": code, "h": h})
	_ = writeFrame(w.seg, b)
}

func (w *innerWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(200)
	}
	return w.seg.Write(p)
}

func (w *innerWriter) Flush() {
	if !w.wrote {
		w.WriteHeader(200)
	}
	_ = w.seg.Flush()
}

func (w *innerWriter) finish() {
	if !w.wrote {
		w.WriteHeader(200)
	}
	_ = w.seg.Close()
}

// ---- inside the tunnel ----

// deviceRoutes is everything a paired phone can reach: the tool catalog with
// full access, and its own device endpoints.
func (a *App) deviceRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1", func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"version": version, "access": "full", "tools": toolList(true)})
	})
	tool := func(w http.ResponseWriter, r *http.Request) { a.runToolHTTP(w, r, true) }
	mux.HandleFunc("GET /api/v1/{tool}", tool)
	mux.HandleFunc("POST /api/v1/{tool}", tool)
	mux.HandleFunc("GET /api/device/me", a.apiDeviceMe)
	mux.HandleFunc("POST /api/device/update", a.apiDeviceUpdate)
	mux.HandleFunc("POST /api/device/unpair", a.apiDeviceUnpair)
	mux.HandleFunc("POST /api/device/tether", a.apiDeviceTether)
	mux.HandleFunc("GET /api/app/latest", a.apiAppLatest)
	mux.HandleFunc("GET /api/app/apk", a.serveAPK)
	return mux
}

func (a *App) apiDeviceMe(w http.ResponseWriter, r *http.Request) {
	id := deviceOf(r)
	var name string
	_ = a.st.db.QueryRow(`SELECT name FROM devices WHERE id=?`, id).Scan(&name)
	jsonOut(w, 200, a.serverInfo(id, name, r))
}

func (a *App) apiDeviceUpdate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name, Model string
		AppVersion  string `json:"app_version"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad request")
		return
	}
	id := deviceOf(r)
	if n := strings.TrimSpace(in.Name); n != "" {
		_, _ = a.st.exec(`UPDATE devices SET name=? WHERE id=?`, trunc(n, 80), id)
	}
	if in.Model != "" {
		_, _ = a.st.exec(`UPDATE devices SET model=? WHERE id=?`, trunc(in.Model, 80), id)
	}
	if in.AppVersion != "" {
		_, _ = a.st.exec(`UPDATE devices SET app_version=? WHERE id=?`, trunc(in.AppVersion, 40), id)
	}
	a.apiDeviceMe(w, r)
}

// apiDeviceUnpair lets the app remove itself.
func (a *App) apiDeviceUnpair(w http.ResponseWriter, r *http.Request) {
	a.removeDevice(deviceOf(r))
	jsonOut(w, 200, map[string]bool{"ok": true})
}

// addDeviceCmd adds a device without a QR code, for automation and diagnostics
// run beside the server (docker exec). It prints the device id and key once:
// whoever holds them has a paired phone's access.
func addDeviceCmd(cfg Config, name string) (map[string]string, error) {
	a, done, err := cliApp(cfg)
	if err != nil {
		return nil, err
	}
	defer done()
	id, dk := make([]byte, chIDLen), make([]byte, 32)
	_, _ = rand.Read(id)
	_, _ = rand.Read(dk)
	sealed, err := a.st.sealJSON(dk)
	if err != nil {
		return nil, err
	}
	hid := hex.EncodeToString(id)
	if _, err := a.st.exec(`INSERT INTO devices(id,name,platform,model,app_version,key,created) VALUES(?,?,?,?,?,?,?)`,
		hid, trunc(strings.TrimSpace(name), 80), "cli", "", "", sealed, now()); err != nil {
		return nil, err
	}
	b64 := base64.RawURLEncoding.EncodeToString
	return map[string]string{"id": b64(id), "key": b64(dk), "device_id": hid}, nil
}
