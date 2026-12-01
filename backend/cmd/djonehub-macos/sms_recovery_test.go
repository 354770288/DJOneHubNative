package main

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveFailurePreservesPreviousSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.json")
	a := newSMSArchive(path)
	msg := receivedSMS{Content: "first"}
	if _, e := a.add([]receivedSMS{msg}); e != nil {
		t.Fatal(e)
	}
	a.path = filepath.Join(path, "impossible")
	if n, e := a.add([]receivedSMS{{Content: "second"}}); e == nil || n != 0 || len(a.snapshot()) != 1 {
		t.Fatal(n, e)
	}
	if len(newSMSArchive(path).snapshot()) != 1 {
		t.Fatal("lost durable original")
	}
	os.WriteFile(path, []byte("{"), 0600)
	if _, e := newSMSArchive(path).add([]receivedSMS{msg}); e == nil {
		t.Fatal("overwrote unreadable archive")
	}
}
func TestCleanupOnlyConfirmedOriginal(t *testing.T) {
	for _, tc := range []struct {
		card, pdu, selectResult string
		deletes                 int
	}{
		{"1234", "0011", "OK", 1}, {"5678", "0011", "OK", 0}, {"1234", "0022", "OK", 0}, {"1234", "0011", "ERROR", 0},
	} {
		calls := 0
		cmd := func(s string, _ time.Duration) (string, error) {
			switch s {
			case "AT+QCCID":
				return "+QCCID: " + tc.card + "\r\nOK", nil
			case "AT+CMGR=1":
				return "+CMGR: 0,,1\r\n" + tc.pdu + "\r\nOK", nil
			case "AT+CMGD=1":
				calls++
				return "OK", nil
			case `AT+CPMS="SM","SM","SM"`:
				return tc.selectResult, nil
			default:
				t.Fatalf("unexpected command %q", s)
				return "", nil
			}
		}
		err := cleanArchivedSMS(cmd, "1234", []receivedSMS{{ModuleStorage: "SM", parts: []usbATSMSPDU{{index: 1, pdu: "0011"}}}})
		if calls != tc.deletes || (err == nil) != (calls == 1) {
			t.Fatal(tc, calls, err)
		}
	}
}
func TestCardGapOnlyReplaysVerifiableStorage(t *testing.T) {
	now := time.Now()
	p := filepath.Join(t.TempDir(), "source")
	var src smsEmailSource
	src.restore(p)
	src.observe(now, "one", now)
	src.observe(now, "", now.Add(time.Second))
	for _, restarted := range []bool{false, true} {
		if restarted {
			src = smsEmailSource{}
			src.restore(p)
		}
		c := src.observe(now, "one", now.Add(time.Minute))
		for _, store := range []string{"SM", "ME"} {
			m := receivedSMS{Direction: "in", Sender: "a", Content: "b", ModuleStorage: store, Timestamp: now.Add(2 * time.Second)}
			if (len(c.candidates([]receivedSMS{m})) == 1) != (store == "SM") {
				t.Fatal(store, restarted)
			}
		}
	}
	if !src.observe(now, "two", now.Add(time.Hour)).connectedAt.After(now) {
		t.Fatal("carried previous identity")
	}
}

func TestCLIJournalRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "journal")
	const key = "request-id"
	const hash = "digest"
	old, err := claimCLIRequest(p, key, hash)
	if old != nil || err != nil {
		t.Fatal(old, err)
	}
	old, err = claimCLIRequest(p, key, hash)
	if old == nil || err != nil {
		t.Fatal(old, err)
	}
	w := httptest.NewRecorder()
	old.replay(w, hash)
	if w.Code != 409 {
		t.Fatal(w.Code)
	}
	resp := newBufferedResponseWriter()
	fmt.Fprint(resp, `{"sent":true,"segments":2,"body":"private sms"}`)
	if err = finishCLIRequest(p, key, hash, resp); err != nil {
		t.Fatal(err)
	}
	old, err = claimCLIRequest(p, key, hash)
	if old == nil || err != nil {
		t.Fatal(old, err)
	}
	w = httptest.NewRecorder()
	old.replay(w, hash)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "segments") {
		t.Fatal(w.Body)
	}
	data, _ := os.ReadFile(p)
	if strings.Contains(string(data), "private sms") {
		t.Fatal("content persisted")
	}
}
