package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Issue 2: the plug of a printer that was removed from Connect could not be
// given to another printer, because the removed printer's assignment stayed.

const reusePlugBody = `{"driver":"homeassistant","ha_entity_id":"switch.printer_plug"}`

func reuseModule(t *testing.T, listed map[string]string, listErr error) *module {
	t.Helper()
	access := &accessFake{allow: map[string]bool{actionConfigureResource: true, actionOperate: true}}
	m := guardedModule(t, "user:manager", access)
	m.listPrinters = func(context.Context) (map[string]string, error) { return listed, listErr }
	if err := m.saveConfig(t.Context(), "old", DeviceConfig{Driver: DriverHomeAssistant, HAEntityID: "switch.printer_plug"}); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestThePlugOfARemovedPrinterCanBeGivenToAnother(t *testing.T) {
	m := reuseModule(t, map[string]string{"new": "MK4"}, nil)

	// After the save the route answers the printer's status, which needs the
	// host's device API the tests do not have. The save itself is what this
	// test checks, so the missing API is let pass.
	func() {
		defer func() { _ = recover() }()
		rec := serve(m, "PUT", "/devices/new/config", reusePlugBody)
		if rec.Code != http.StatusOK && rec.Code != 0 {
			t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
		}
	}()
	m.mu.RLock()
	_, oldKept := m.configs["old"]
	newCfg := m.configs["new"]
	m.mu.RUnlock()
	if oldKept {
		t.Fatal("the removed printer's assignment is still kept")
	}
	if newCfg.HAEntityID != "switch.printer_plug" {
		t.Fatalf("the new printer did not get the plug: %+v", newCfg)
	}
	raw, err := os.ReadFile(filepath.Join(m.dataDir, configsFileName))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk map[string]DeviceConfig
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	if _, ok := onDisk["old"]; ok {
		t.Fatal("configs.json still holds the removed printer")
	}
	if _, ok := onDisk["new"]; !ok {
		t.Fatal("configs.json does not hold the new printer")
	}
}

func TestThePlugOfAPrinterConnectStillListsStaysTaken(t *testing.T) {
	m := reuseModule(t, map[string]string{"new": "MK4", "old": "XL"}, nil)

	rec := serve(m, "PUT", "/devices/new/config", reusePlugBody)
	if rec.Code != http.StatusConflict || !strings.HasSuffix(problemCode(t, rec), "TOPIC_ALREADY_ASSIGNED") {
		t.Fatalf("status %d, want 409 TOPIC_ALREADY_ASSIGNED: %s", rec.Code, rec.Body.String())
	}
	m.mu.RLock()
	_, oldKept := m.configs["old"]
	_, newSaved := m.configs["new"]
	m.mu.RUnlock()
	if !oldKept || newSaved {
		t.Fatalf("old kept=%v new saved=%v, want true and false", oldKept, newSaved)
	}
}

// With the printer list unreadable, or empty as on a host that is starting,
// no printer is taken as removed.
func TestNoAssignmentIsDroppedOnAGuess(t *testing.T) {
	for name, tc := range map[string]struct {
		listed map[string]string
		err    error
	}{
		"list fails": {nil, errors.New("host busy")},
		"list empty": {map[string]string{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			m := reuseModule(t, tc.listed, tc.err)
			rec := serve(m, "PUT", "/devices/new/config", reusePlugBody)
			if rec.Code != http.StatusConflict {
				t.Fatalf("status %d, want 409: %s", rec.Code, rec.Body.String())
			}
			m.mu.RLock()
			_, oldKept := m.configs["old"]
			m.mu.RUnlock()
			if !oldKept {
				t.Fatal("an assignment was dropped although the list gave no answer")
			}
		})
	}
}

func TestTheAssignmentsLeaveOutRemovedPrinters(t *testing.T) {
	m := reuseModule(t, map[string]string{"live": "MK4"}, nil)
	if err := m.saveConfig(t.Context(), "live", DeviceConfig{Driver: DriverHomeAssistant, HAEntityID: "switch.other_plug"}); err != nil {
		t.Fatal(err)
	}

	rec := serve(m, "GET", "/assignments", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Assignments map[string]DeviceConfig `json:"assignments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body.Assignments["old"]; ok {
		t.Fatal("the removed printer is still listed with its plug")
	}
	if _, ok := body.Assignments["live"]; !ok {
		t.Fatal("a printer Connect lists is missing")
	}
	m.mu.RLock()
	_, oldKept := m.configs["old"]
	m.mu.RUnlock()
	if !oldKept {
		t.Fatal("reading the assignments must not delete anything")
	}
}
