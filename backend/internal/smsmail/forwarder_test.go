package smsmail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

type memorySecrets map[string]string

func (v memorySecrets) put(id, pwd string) error { v[id] = pwd; return nil }
func (v memorySecrets) get(id string) (string, error) {
	if pwd, ok := v[id]; ok {
		return pwd, nil
	}
	return "", errors.New("missing test credential")
}
func (v memorySecrets) remove(id string) { delete(v, id) }

func fixture(t *testing.T) (*Forwarder, Settings) {
	t.Helper()
	f := Open(filepath.Join(t.TempDir(), "sms-email.json"))
	if f.Status().Settings.Enabled {
		t.Fatal("forwarding must be opt-in")
	}
	f.vault = memorySecrets{}
	s := Settings{true, "smtp.example.test", 465, "tls", "me", "me@example.test", "owner@example.test"}
	if err := f.Configure(s, "fixture-secret"); err != nil {
		t.Fatal(err)
	}
	return f, s
}

func TestQueueLifecycle(t *testing.T) {
	f, s := fixture(t)
	epoch := f.Since()
	message := Message{"stable01", "sender", "中文短信", epoch.Add(time.Second)}
	old := Message{"old-id", "sender", "history", epoch.Add(-time.Hour)}
	batch := []Message{old, message, message}
	if err := f.Enqueue(epoch, batch); err != nil {
		t.Fatal(err)
	}
	if f.Status().Pending != 1 || f.Wanted(epoch, batch) {
		t.Fatal("history or duplicate admitted")
	}
	file, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	status, _ := json.Marshal(f.Status())
	info, _ := os.Stat(f.path)
	if info.Mode().Perm() != 0600 || bytes.Contains(file, []byte("fixture-secret")) || bytes.Contains(status, []byte("fixture-secret")) {
		t.Fatal("credential or permissions")
	}

	reopened := Open(f.path)
	reopened.vault = f.vault
	var attempts int
	reopened.send = func(_ context.Context, target Settings, secret string, got Message) error {
		attempts++
		if target != s || secret != "fixture-secret" || got.ID != message.ID || got.Body != message.Body {
			t.Fatal("incorrect envelope")
		}
		if attempts == 1 {
			return errors.New("temporary network failure")
		}
		return nil
	}
	ctx := context.Background()
	if reopened.sendNext(ctx) || reopened.Status().Pending != 1 {
		t.Fatal("failed attempt lost")
	}
	if reopened.sendNext(ctx) || attempts != 1 {
		t.Fatal("retry ignored backoff")
	}
	reopened.state.RetryAfter = time.Now().Add(-time.Second)
	if !reopened.sendNext(ctx) || reopened.Status().Pending != 0 || reopened.Wanted(epoch, batch) {
		t.Fatal("successful attempt not committed")
	}
	if Open(f.path).Wanted(epoch, batch) {
		t.Fatal("duplicate after restart")
	}
}

func TestAmbiguousAcknowledgementAndRecipientChange(t *testing.T) {
	f, s := fixture(t)
	msg := Message{"id", "sender", "body", time.Now()}
	epoch := f.Since()
	if err := f.Enqueue(epoch, []Message{msg}); err != nil {
		t.Fatal(err)
	}
	f.send = func(context.Context, Settings, string, Message) error { return errUncertain }
	f.sendNext(context.Background())
	reopened := Open(f.path)
	if reopened.Status().Uncertain != 1 || reopened.sendNext(context.Background()) {
		t.Fatal("unknown delivery automatically replayed")
	}
	if err := f.Retry(); err != nil || f.Status().Pending != 1 {
		t.Fatal("manual retry", err)
	}
	s.To = "second@example.test"
	if err := f.Configure(s, ""); err != nil {
		t.Fatal(err)
	}
	if f.Status().Pending != 0 || f.Wanted(epoch, []Message{msg}) {
		t.Fatal("old messages followed new mailbox")
	}
	s.Enabled = false
	if err := f.Configure(s, ""); err != nil || !f.Since().IsZero() {
		t.Fatal("disable", err)
	}
}

func TestCredentialBoundToSMTPServer(t *testing.T) {
	f, s := fixture(t)
	var got Message
	f.send = func(_ context.Context, _ Settings, p string, m Message) error {
		if p != "fixture-secret" {
			t.Fatal("wrong credential")
		}
		got = m
		return nil
	}
	if err := f.Test(context.Background(), s, ""); err != nil || got.Sender != "DJOneHub" {
		t.Fatal("synthetic test", err)
	}
	s.Host = "elsewhere.test"
	if err := f.Configure(s, ""); err == nil {
		t.Fatal("reused password on different server")
	}
	if err := f.Test(context.Background(), s, ""); err == nil {
		t.Fatal("test reused password on different server")
	}
	s.To = "a@example.test\r\nBcc: other@example.test"
	if err := f.Configure(s, "new"); err == nil {
		t.Fatal("invalid recipient accepted")
	}
}

func TestSettingsCommitFailurePreservesOldCredential(t *testing.T) {
	f, s := fixture(t)
	old := f.state.SecretID
	f.path = filepath.Join(t.TempDir(), "missing", "state.json")
	if err := f.Configure(s, "different"); err == nil {
		t.Fatal("expected failure")
	}
	if got, _ := f.vault.get(old); got != "fixture-secret" || len(f.vault.(memorySecrets)) != 1 {
		t.Fatal("keychain update was not rolled back")
	}
}

func TestCredentialPauseAndBacklog(t *testing.T) {
	f, settings := fixture(t)
	now := time.Now()
	for i := 0; i < 10000; i++ {
		if f.state.Seen == nil {
			f.state.Seen = map[string]time.Time{}
		}
		f.state.Seen[strconv.Itoa(i)] = now.Add(-2 * seenRetention)
	}
	batch := make([]Message, maxQueued+1)
	for i := range batch {
		batch[i] = Message{ID: "m" + strconv.Itoa(i), Body: "hello", Sender: "fixture", Received: now}
	}
	if err := f.Enqueue(f.Since(), batch); err == nil || f.Status().Pending != maxQueued || len(f.state.Seen) != maxQueued {
		t.Fatal("unbounded queue or missing warning")
	}
	calls := 0
	f.send = func(context.Context, Settings, string, Message) error { calls++; return errCredentials }
	f.sendNext(context.Background())
	f.sendNext(context.Background())
	if calls != 1 || !Open(f.path).state.CredentialBlocked {
		t.Fatal("did not pause after rejected credential")
	}
	if err := f.Configure(settings, "corrected"); err != nil {
		t.Fatal(err)
	}
	f.send = func(context.Context, Settings, string, Message) error { return nil }
	if !f.sendNext(context.Background()) {
		t.Fatal("credentials did not resume delivery")
	}
	if err := f.Enqueue(f.Since(), batch); err != nil || f.Status().Pending != maxQueued {
		t.Fatal("backlog not recovered", err)
	}
}
