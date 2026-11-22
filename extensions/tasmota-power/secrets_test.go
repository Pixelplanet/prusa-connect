package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// managerModule is a module of a person who may configure it, with s saved.
func managerModule(t *testing.T, s Settings) *module {
	t.Helper()
	m := guardedModule(t, "user:manager", &accessFake{allow: map[string]bool{actionConfigureResource: true}})
	saved := normalizeSettings(s)
	m.held.Store(&saved)
	return m
}

func TestKeepPasswordOnlyForTheSameBroker(t *testing.T) {
	saved := normalizeSettings(Settings{MQTTHost: "broker.lan", MQTTTLS: true, MQTTPassword: "pw"})
	ask := Settings{KeepPassword: true}

	cases := []struct {
		name string
		next Settings
		keep bool
	}{
		{"same broker", Settings{MQTTHost: "Broker.LAN", MQTTTLS: true}, true},
		{"other host", Settings{MQTTHost: "evil.example", MQTTTLS: true}, false},
		{"other port", Settings{MQTTHost: "broker.lan", MQTTTLS: true, MQTTPort: 9000}, false},
		{"TLS turned off", Settings{MQTTHost: "broker.lan"}, false},
		{"built-in broker", Settings{MQTTBuiltin: true, MQTTHost: "192.168.1.5"}, true},
	}
	for _, c := range cases {
		next := normalizeSettings(c.next)
		err := keepPassword(ask, saved, &next)
		if c.keep && (err != nil || next.MQTTPassword != "pw") {
			t.Errorf("%s: password not kept: %v", c.name, err)
		}
		if !c.keep && (!errors.Is(err, errPasswordNeedsRetype) || next.MQTTPassword != "") {
			t.Errorf("%s: err = %v, password = %q, want a refusal and no password", c.name, err, next.MQTTPassword)
		}
	}

	// The built-in broker's password does not follow to a broker elsewhere.
	builtin := normalizeSettings(Settings{MQTTBuiltin: true, MQTTUsername: "plugs", MQTTPassword: "pw"})
	next := normalizeSettings(Settings{MQTTHost: "evil.example"})
	if err := keepPassword(ask, builtin, &next); !errors.Is(err, errPasswordNeedsRetype) {
		t.Errorf("built-in to external: err = %v, want a refusal", err)
	}

	// A password typed now goes where the person sends it.
	typed := Settings{MQTTPassword: "new", KeepPassword: true}
	next = normalizeSettings(Settings{MQTTHost: "other.lan", MQTTPassword: "new"})
	if err := keepPassword(typed, saved, &next); err != nil || next.MQTTPassword != "new" {
		t.Errorf("typed password: err = %v, password = %q", err, next.MQTTPassword)
	}
}

func TestKeepHATokenOnlyForTheSameServer(t *testing.T) {
	saved := normalizeSettings(Settings{HAURL: "https://ha.lan:8123", HAToken: "tok"})
	ask := Settings{KeepHAToken: true}

	cases := []struct {
		url  string
		keep bool
	}{
		{"https://HA.lan:8123/", true},
		{"https://ha.lan:8123/some/path", true},
		{"http://ha.lan:8123", false},
		{"https://ha.lan:8124", false},
		{"https://evil.example:8123", false},
	}
	for _, c := range cases {
		next := normalizeSettings(Settings{HAURL: c.url})
		err := keepHAToken(ask, saved, &next)
		if c.keep && (err != nil || next.HAToken != "tok") {
			t.Errorf("%s: token not kept: %v", c.url, err)
		}
		if !c.keep && (!errors.Is(err, errTokenNeedsRetype) || next.HAToken != "") {
			t.Errorf("%s: err = %v, token = %q, want a refusal and no token", c.url, err, next.HAToken)
		}
	}
}

// A test that keeps the saved token but names another server sends nothing
// there, and neither does a save.
func TestSavedHATokenIsNotSentToAnotherServer(t *testing.T) {
	var asked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		asked.Add(1)
	}))
	defer other.Close()

	m := managerModule(t, Settings{HAURL: "http://ha.lan:8123", HAToken: "tok"})
	body := fmt.Sprintf(`{"ha_url":%q,"keep_ha_token":true}`, other.URL)

	rec := serve(m, "POST", "/ha/test", body)
	var tested struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tested); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || tested.OK || tested.Error != errTokenNeedsRetype.Error() {
		t.Fatalf("test: status %d: %s", rec.Code, rec.Body.String())
	}

	rec = serve(m, "PUT", "/settings", body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("save: status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if got := m.settings(); got.HAURL != "http://ha.lan:8123" || got.HAToken != "tok" {
		t.Fatalf("a refused save changed the settings: %+v", got.redacted())
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("the other server was asked %d times", n)
	}

	// The same server keeps its token, and a token typed now may go anywhere.
	if rec := serve(m, "PUT", "/settings", `{"ha_url":"http://ha.lan:8123/","keep_ha_token":true}`); rec.Code != http.StatusOK {
		t.Fatalf("save for the same server: status %d: %s", rec.Code, rec.Body.String())
	}
	if got := m.settings(); got.HAToken != "tok" {
		t.Fatalf("token = %q, want the saved one kept", got.HAToken)
	}
	typed := fmt.Sprintf(`{"ha_url":%q,"ha_token":"mine"}`, other.URL)
	if rec := serve(m, "PUT", "/settings", typed); rec.Code != http.StatusOK {
		t.Fatalf("save with a typed token: status %d: %s", rec.Code, rec.Body.String())
	}
}

// A broker test that keeps the saved password but names another host opens
// no connection to it.
func TestSavedMQTTPasswordIsNotSentToAnotherBroker(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	var dialed atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			dialed.Add(1)
			_ = conn.Close()
		}
	}()

	m := managerModule(t, Settings{MQTTHost: "broker.lan", MQTTUsername: "plugs", MQTTPassword: "pw"})
	port := ln.Addr().(*net.TCPAddr).Port
	body := fmt.Sprintf(`{"mqtt_host":"127.0.0.1","mqtt_port":%d,"mqtt_username":"plugs","keep_password":true}`, port)

	rec := serve(m, "POST", "/broker/test", body)
	var tested struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tested); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || tested.OK || tested.Error != errPasswordNeedsRetype.Error() {
		t.Fatalf("test: status %d: %s", rec.Code, rec.Body.String())
	}

	rec = serve(m, "PUT", "/settings", body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("save: status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if got := m.settings(); got.MQTTHost != "broker.lan" {
		t.Fatalf("a refused save changed the broker to %q", got.MQTTHost)
	}

	time.Sleep(100 * time.Millisecond)
	if n := dialed.Load(); n != 0 {
		t.Fatalf("the other broker was dialed %d times", n)
	}
}

// A plug's own password is kept only while the plug's address stays.
func TestSavedPlugPasswordIsNotSentToAnotherAddress(t *testing.T) {
	m := newModule(nil)
	ctx := t.Context()
	// Nothing listens on these; the reads after a save fail and are dropped.
	first := DeviceConfig{Mode: "http", HTTPHost: "127.0.0.1:9", HTTPPassword: "secretpw", RelayIndex: 1}
	if err := m.saveConfig(ctx, "p", first); err != nil {
		t.Fatal(err)
	}

	moved := DeviceConfig{Mode: "http", HTTPHost: "127.0.0.2:9", KeepHTTPPassword: true, RelayIndex: 1}
	if err := m.saveConfig(ctx, "p", moved); !errors.Is(err, errPlugPasswordRetype) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if got, _ := m.getConfig(ctx, "p"); got.HTTPHost != "127.0.0.1:9" || got.HTTPPassword != "secretpw" {
		t.Fatalf("a refused save changed the plug: host %q", got.HTTPHost)
	}

	// Without the wish to keep it, the plug moves and the password is gone.
	moved.KeepHTTPPassword = false
	if err := m.saveConfig(ctx, "p", moved); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.getConfig(ctx, "p"); got.HTTPHost != "127.0.0.2:9" || got.HTTPPassword != "" {
		t.Fatalf("host %q, password set: %v", got.HTTPHost, got.HTTPPassword != "")
	}
}
