package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// devClient is a reference client for the phone channel, written from the
// protocol description in devchan.go. The Kotlin client must agree with it.
type devClient struct {
	t     *testing.T
	base  string
	c     *http.Client
	devID []byte
	dk    []byte
	sid   []byte
	sk    []byte
	msg   uint64
	info  map[string]any
	last  []byte // the last tunnel request as sent, for replay tests
}

// kemOffer makes the client's half of a key exchange.
func kemOffer() (*mlkem.DecapsulationKey768, *ecdh.PrivateKey, []byte) {
	dk, _ := mlkem.GenerateKey768()
	x, _ := ecdh.X25519().GenerateKey(rand.Reader)
	nonce := make([]byte, chNonce)
	_, _ = rand.Read(nonce)
	return dk, x, nonce
}

func kemFinish(dk *mlkem.DecapsulationKey768, x *ecdh.PrivateKey, ct, sx []byte) ([]byte, error) {
	ss1, err := dk.Decapsulate(ct)
	if err != nil {
		return nil, err
	}
	pub, err := ecdh.X25519().NewPublicKey(sx)
	if err != nil {
		return nil, err
	}
	ss2, err := x.ECDH(pub)
	if err != nil {
		return nil, err
	}
	return append(ss1, ss2...), nil
}

func postBin(c *http.Client, u string, body []byte) (int, []byte, error) {
	resp, err := c.Post(u, "application/octet-stream", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, b, err
}

// pairWith completes pairing from a muster://pair link against base.
func pairWith(t *testing.T, c *http.Client, base, link, name string) (*devClient, int, error) {
	t.Helper()
	pu, err := url.Parse(link)
	if err != nil {
		return nil, 0, err
	}
	q := pu.Query()
	codeID, _ := base64.RawURLEncoding.DecodeString(q.Get("c"))
	kqr, _ := base64.RawURLEncoding.DecodeString(q.Get("k"))
	dk, x, nonce := kemOffer()
	head := concat([]byte{chVersion}, codeID, nonce, dk.EncapsulationKey().Bytes(), x.PublicKey().Bytes())
	info, _ := json.Marshal(map[string]string{"name": name, "platform": "android", "model": "Test Fold", "app_version": "test"})
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(info)+chTag))
	aad := concat(head, l[:])
	sealed := chSeal(chKey(concat(kqr, nonce), "muster-v1 pair info"), info, aad)
	body := concat(aad, sealed)
	req := concat(body, chMac(chKey(kqr, "muster-v1 pair auth"), body))
	code, reply, err := postBin(c, base+"/api/d/pair", req)
	if err != nil || code != 200 {
		return nil, code, err
	}
	const rh = 1 + chIDLen + chNonce + chCT + chX
	if len(reply) <= rh {
		return nil, code, errors.New("short reply")
	}
	ss, err := kemFinish(dk, x, reply[1+chIDLen+chNonce:1+chIDLen+chNonce+chCT], reply[rh-chX:rh])
	if err != nil {
		return nil, code, err
	}
	prk, th := chPRK(kqr, ss, req, reply[:rh])
	payload, err := chOpen(chExpand(prk, "muster-v1 pair payload"), reply[rh:], th)
	if err != nil {
		return nil, code, err
	}
	d := &devClient{t: t, base: base, c: c, devID: reply[1 : 1+chIDLen], dk: chExpand(prk, "muster-v1 device key")}
	_ = json.Unmarshal(payload, &d.info)
	return d, code, nil
}

// hello starts a session. It returns the HTTP status.
func (d *devClient) hello() int {
	d.t.Helper()
	dk, x, nonce := kemOffer()
	body := concat([]byte{chVersion}, d.devID, nonce, dk.EncapsulationKey().Bytes(), x.PublicKey().Bytes())
	req := concat(body, chMac(chKey(d.dk, "muster-v1 hello auth"), body))
	code, reply, err := postBin(d.c, d.base+"/api/d/hello", req)
	if err != nil {
		d.t.Fatal(err)
	}
	if code != 200 {
		return code
	}
	const rh = 1 + chIDLen + chNonce + chCT + chX + 8
	ss, err := kemFinish(dk, x, reply[1+chIDLen+chNonce:1+chIDLen+chNonce+chCT], reply[rh-8-chX:rh-8])
	if err != nil {
		d.t.Fatal(err)
	}
	prk, th := chPRK(d.dk, ss, req, reply[:rh])
	payload, err := chOpen(chExpand(prk, "muster-v1 hello payload"), reply[rh:], th)
	if err != nil {
		d.t.Fatalf("hello payload: %v", err)
	}
	_ = json.Unmarshal(payload, &d.info)
	d.sid, d.sk, d.msg = reply[1:1+chIDLen], chExpand(prk, "muster-v1 session"), 0
	return 200
}

type tunnelResp struct {
	outer  int
	status int
	header map[string]string
	body   []byte
	err    error
}

// seal builds one tunnel request.
func (d *devClient) seal(method, path string, hdr map[string]string, body []byte) []byte {
	d.msg++
	head := make([]byte, 1+chIDLen+8)
	head[0] = chVersion
	copy(head[1:], d.sid)
	binary.BigEndian.PutUint64(head[1+chIDLen:], d.msg)
	l := int64(len(body))
	h, _ := json.Marshal(innerReq{Method: method, URL: path, Header: hdr, Length: &l})
	var out bytes.Buffer
	out.Write(head)
	sw := newSegWriter(&out, chExpand(d.sk, "muster-v1 c2s "+string(head[1+chIDLen:])), head, nil)
	_ = writeFrame(sw, h)
	_, _ = sw.Write(body)
	_ = sw.Close()
	return out.Bytes()
}

// send posts a sealed request and opens the reply.
func (d *devClient) send(raw []byte) tunnelResp {
	d.last = raw
	code, reply, err := postBin(d.c, d.base+"/api/d", raw)
	if err != nil {
		return tunnelResp{err: err}
	}
	if code != 200 {
		return tunnelResp{outer: code, body: reply}
	}
	head := raw[:1+chIDLen+8]
	if len(reply) == 0 || reply[0] != chVersion {
		return tunnelResp{outer: code, err: errChFrame}
	}
	sr := newSegReader(bytes.NewReader(reply[1:]), chExpand(d.sk, "muster-v1 s2c "+string(head[1+chIDLen:])), head, nil)
	hb, err := readFrame(sr)
	if err != nil {
		return tunnelResp{outer: code, err: err}
	}
	var ih struct {
		S int               `json:"s"`
		H map[string]string `json:"h"`
	}
	_ = json.Unmarshal(hb, &ih)
	b, err := io.ReadAll(sr)
	return tunnelResp{outer: code, status: ih.S, header: ih.H, body: b, err: err}
}

func (d *devClient) do(method, path string, hdr map[string]string, body []byte) tunnelResp {
	return d.send(d.seal(method, path, hdr, body))
}

// channelEnv runs Muster over TLS with one pairing code ready.
func channelEnv(t *testing.T) (*App, *httptest.Server, *http.Client, PairStart) {
	t.Helper()
	a := testApp(t)
	srv := httptest.NewTLSServer(a.routes())
	t.Cleanup(srv.Close)
	a.st.set("lan_url", srv.URL)
	r := httptest.NewRequest("POST", "/settings/pair", nil)
	p, err := a.startPairing(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.QR, "data:image/png;base64,") || !strings.HasPrefix(p.Link, "muster://pair?") {
		t.Fatalf("pairing start: %+v", p)
	}
	return a, srv, srv.Client(), p
}

func TestDeviceChannelEndToEnd(t *testing.T) {
	a, srv, hc, p := channelEnv(t)
	setClock(time.Now())
	defer setClock(time.Time{})
	var rep Report
	_ = jsonUnmarshal(fmt.Sprintf(sampleReport, time.Now().Unix()), &rep)
	if err := a.applyReport(&Conn{Kind: "ssh", Name: "pve2", Tier: "core"}, rep); err != nil {
		t.Fatal(err)
	}
	d, code, err := pairWith(t, hc, srv.URL, p.Link, "Jared's Fold")
	if err != nil || code != 200 {
		t.Fatalf("pair: %d %v", code, err)
	}
	if d.info["device_name"] != "Jared's Fold" || d.info["lan"] != srv.URL {
		t.Fatalf("pair info: %v", d.info)
	}
	// the code works once
	if _, code, _ := pairWith(t, hc, srv.URL, p.Link, "again"); code != 403 {
		t.Fatalf("reused code: %d", code)
	}
	if d.hello() != 200 {
		t.Fatal("hello")
	}
	res := d.do("GET", "/api/v1/posture", nil, nil)
	if res.err != nil || res.status != 200 || !bytes.Contains(res.body, []byte(`"pve2"`)) {
		t.Fatalf("posture over the channel: %+v %s", res, res.body)
	}
	res = d.do("POST", "/api/v1/set_tier", map[string]string{"Content-Type": "application/json"}, []byte(`{"asset":"pve2","tier":"internet"}`))
	if res.status != 200 {
		t.Fatalf("write over the channel: %d %s", res.status, res.body)
	}
	if as, _ := a.st.assetByName("pve2"); as.Tier != "internet" {
		t.Fatal("tier not set")
	}
	res = d.do("GET", "/api/device/me", nil, nil)
	if res.status != 200 || !bytes.Contains(res.body, []byte("Jared's Fold")) {
		t.Fatalf("me: %s", res.body)
	}
	// a replayed request is refused
	if r := d.send(d.last); r.outer != 409 {
		t.Fatalf("replay: %d", r.outer)
	}
	// only /api/ paths, only GET and POST
	if r := d.do("DELETE", "/api/v1/posture", nil, nil); r.outer != 400 {
		t.Fatalf("delete: %d", r.outer)
	}
	if r := d.do("GET", "/settings", nil, nil); r.outer != 400 {
		t.Fatalf("web page through the channel: %d", r.outer)
	}
	// the device key is sealed at rest
	var stored []byte
	_ = a.st.db.QueryRow(`SELECT key FROM devices`).Scan(&stored)
	if bytes.Contains(stored, d.dk) {
		t.Fatal("device key stored in the clear")
	}
	// removing the phone cuts it off at once
	ds := a.devices()
	if len(ds) != 1 {
		t.Fatalf("devices: %v", ds)
	}
	a.removeDevice(ds[0].ID)
	if r := d.do("GET", "/api/v1/posture", nil, nil); r.outer != 401 {
		t.Fatalf("removed phone: %d", r.outer)
	}
	if d.hello() != 401 {
		t.Fatal("removed phone said hello")
	}
}

func TestDeviceHandshakeFailures(t *testing.T) {
	_, srv, hc, p := channelEnv(t)
	bad := strings.Replace(p.Link, "k=", "k=AAAA", 1)
	if _, code, _ := pairWith(t, hc, srv.URL, bad, "x"); code != 403 {
		t.Fatalf("wrong secret: %d", code)
	}
	d, code, err := pairWith(t, hc, srv.URL, p.Link, "x")
	if err != nil || code != 200 {
		t.Fatalf("pair after a wrong try: %d %v", code, err)
	}
	d.dk[0] ^= 1
	if d.hello() != 401 {
		t.Fatal("hello with the wrong key")
	}
	if code, _, _ := postBin(hc, srv.URL+"/api/d", []byte{1, 2, 3}); code != 400 {
		t.Fatalf("garbage: %d", code)
	}
}

func TestSegmentStream(t *testing.T) {
	key, aad := make([]byte, 32), []byte("head")
	_, _ = rand.Read(key)
	for _, n := range []int{0, 1, chSegMax - 1, chSegMax, chSegMax + 1, 3*chSegMax + 77} {
		msg := make([]byte, n)
		_, _ = rand.Read(msg)
		var buf bytes.Buffer
		w := newSegWriter(&buf, key, aad, nil)
		_, _ = w.Write(msg[:n/2])
		_ = w.Flush()
		_, _ = w.Write(msg[n/2:])
		_ = w.Close()
		got, err := io.ReadAll(newSegReader(bytes.NewReader(buf.Bytes()), key, aad, nil))
		if err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("size %d: %v", n, err)
		}
		// cutting off the last segment is detected
		enc := buf.Bytes()
		last := 0
		for off := 0; off < len(enc); {
			l := int(binary.BigEndian.Uint32(enc[off:]) &^ chLast)
			last = off
			off += 4 + l
		}
		if _, err := io.ReadAll(newSegReader(bytes.NewReader(enc[:last]), key, aad, nil)); !errors.Is(err, errChTruncated) {
			t.Fatalf("size %d without its last segment: %v", n, err)
		}
		// marking an earlier segment as the last one fails authentication
		if last > 0 {
			bad := append([]byte{}, enc...)
			bad[0] |= 0x80
			if _, err := io.ReadAll(newSegReader(bytes.NewReader(bad), key, aad, nil)); !errors.Is(err, errChAuth) {
				t.Fatalf("size %d with a forged last flag: %v", n, err)
			}
		}
		// bytes after the last segment are refused
		if _, err := io.ReadAll(newSegReader(bytes.NewReader(append(append([]byte{}, enc...), 0)), key, aad, nil)); !errors.Is(err, errChFrame) {
			t.Fatalf("size %d with trailing bytes: %v", n, err)
		}
		// a different header (another message's) doesn't decrypt
		if _, err := io.ReadAll(newSegReader(bytes.NewReader(enc), key, []byte("other"), nil)); !errors.Is(err, errChAuth) {
			t.Fatalf("size %d under another header: %v", n, err)
		}
	}
}

func TestReplayWindow(t *testing.T) {
	s := &devSession{seen: map[uint64]bool{}}
	if s.accept(0) {
		t.Fatal("message 0")
	}
	for _, n := range []uint64{1, 3, 2, 10} {
		if !s.accept(n) {
			t.Fatalf("fresh %d refused", n)
		}
	}
	if s.accept(3) {
		t.Fatal("replayed 3")
	}
	if !s.accept(replayWindow + 9) {
		t.Fatal("jump ahead")
	}
	if s.accept(9) {
		t.Fatal("too old")
	}
	if !s.accept(20) {
		t.Fatal("inside the window")
	}
	for i := uint64(1); i < 3*replayWindow; i++ {
		s.accept(replayWindow + 9 + i)
	}
	if len(s.seen) > 2*replayWindow+1 {
		t.Fatalf("window not pruned: %d", len(s.seen))
	}
}
