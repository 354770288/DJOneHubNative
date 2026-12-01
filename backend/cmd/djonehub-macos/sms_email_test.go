package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/iniwex5/vohive/internal/esim"
	"github.com/iniwex5/vohive/internal/smsmail"
)

func TestSMSEmailRequiresNativeApp(t *testing.T) {
	a := &app{smsEmail: smsmail.Open(filepath.Join(t.TempDir(), "settings.json"))}
	t.Setenv(appTokenEnvironment, "")
	request := httptest.NewRequest(http.MethodGet, "/api/sms/email", nil)
	record := httptest.NewRecorder()
	a.routes().ServeHTTP(record, request)
	if record.Code != http.StatusForbidden {
		t.Fatal("standalone access", record.Code)
	}
	t.Setenv(appTokenEnvironment, "app-credential-fixture")
	record = httptest.NewRecorder()
	a.routes().ServeHTTP(record, request)
	if record.Code != http.StatusUnauthorized {
		t.Fatal("anonymous access", record.Code)
	}
	request.Header.Set(appTokenHeader, "app-credential-fixture")
	record = httptest.NewRecorder()
	a.routes().ServeHTTP(record, request)
	if record.Code != http.StatusOK {
		t.Fatal("native access", record.Code)
	}
	for _, r := range []struct{ method, path string }{{"GET", "/api/sms/email"}, {"PUT", "/api/sms/email"}, {"POST", "/api/sms/email/test"}, {"POST", "/api/sms/email/retry"}} {
		if _, exposed := requiredCLIScope(r.method, r.path); exposed {
			t.Fatal("mail route exposed to CLI", r)
		}
	}
}

func TestSMSEmailCardAndDirection(t *testing.T) {
	now := time.Now()
	var watcher smsEmailSource
	first := watcher.observe(now.Add(-time.Hour), "one", now)
	if same := watcher.observe(first.epoch, "one", now.Add(time.Second)); same != first {
		t.Fatal("unstable card window")
	}
	changed := watcher.observe(first.epoch, "two", now.Add(time.Minute))
	items := []receivedSMS{
		{Sender: "sender", Content: "old card", Timestamp: now, Direction: "in"},
		{Sender: "sender", Content: "new card", Timestamp: now.Add(2 * time.Minute), Direction: "in"},
		{Sender: "sender", Content: "outgoing", Timestamp: now.Add(2 * time.Minute), Direction: "out"},
		{Content: "undecodable serial PDU", Timestamp: now.Add(2 * time.Minute), Direction: "in"},
		{Sender: "PDU", Content: "parse error", Timestamp: now.Add(2 * time.Minute)},
	}
	got := changed.candidates(items)
	if len(got) != 1 || got[0].Body != "new card" || got[0].ID != smsStableID(items[1]) {
		t.Fatal("incorrect incoming candidates", got)
	}
	active := []esim.EUICCProfiles{{EID: "euicc", Profiles: []esim.ProfileItem{{ICCID: "1234F", State: 1}, {ICCID: "5678", State: 0}}}}
	if !isActiveEmailProfile("1234", active) || isActiveEmailProfile("5678", active) || isActiveEmailProfile("physical", active) || isActiveEmailProfile("", nil) {
		t.Fatal("incorrect source classification")
	}
	active[0].EID = ""
	if isActiveEmailProfile("1234", active) {
		t.Fatal("missing eUICC identity accepted")
	}
}
