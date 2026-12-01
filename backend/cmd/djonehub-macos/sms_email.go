package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/iniwex5/vohive/internal/esim"
	"github.com/iniwex5/vohive/internal/smsmail"
)

// Module storage can retain SMS across card swaps. Only accept messages dated after
// the current card was first observed, during the same forwarding configuration.
type cardWindow struct {
	Epoch    time.Time
	CardHash string
	Since    time.Time
}

type smsEmailSource struct {
	path        string
	saved       cardWindow
	interrupted bool
	moduleSince time.Time
	mu          sync.Mutex
	epoch       time.Time
	card        string
	connectedAt time.Time
}

type smsEmailCapture struct {
	moduleSince time.Time
	epoch       time.Time
	card        string
	connectedAt time.Time
}

func (s *smsEmailSource) observe(epoch time.Time, card string, now time.Time) smsEmailCapture {
	s.mu.Lock()
	defer s.mu.Unlock()
	if card == "" {
		s.interrupted = true
		if epoch.IsZero() {
			s.card = ""
		}
		return smsEmailCapture{epoch: epoch}
	}
	if card != s.card || !epoch.Equal(s.epoch) {
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(card)))
		s.card, s.epoch, s.connectedAt, s.moduleSince = card, epoch, now, now
		if s.saved.Epoch.Equal(epoch) && s.saved.CardHash == hash {
			s.connectedAt = s.saved.Since
		}
		s.saved = cardWindow{epoch, hash, s.connectedAt}
		if s.path != "" {
			if err := writePrivateJSON(s.path, s.saved); err != nil {
				s.saved = cardWindow{}
			}
		}
	} else if s.interrupted {
		s.moduleSince = now
	}
	s.interrupted = false
	return smsEmailCapture{card: s.card, epoch: s.epoch, connectedAt: s.connectedAt, moduleSince: s.moduleSince}
}

func (s *smsEmailSource) restore(path string) {
	s.path = path
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &s.saved)
	}
}

func (c smsEmailCapture) unresolved(item receivedSMS) bool {
	return !c.epoch.IsZero() && item.ModuleStorage != "SM" && !item.Timestamp.Before(c.connectedAt) && item.Timestamp.Before(c.moduleSince)
}

func (a *app) emailCardID() string {
	if isActiveESIMOperation(a.currentESIMOperation()) {
		return ""
	}
	response, err := a.runATOK("AT+QCCID", 3*time.Second)
	if err != nil {
		return ""
	}
	return normalizeSIMIdentifier(parseUSBATPrefixed(response, "+QCCID:"))
}

func (a *app) beginEmailCapture() smsEmailCapture {
	if a.smsEmail == nil {
		return smsEmailCapture{}
	}
	epoch := a.smsEmail.Since()
	if epoch.IsZero() {
		return smsEmailCapture{}
	}
	return a.emailSource.observe(epoch, a.emailCardID(), time.Now())
}

func isActiveEmailProfile(card string, groups []esim.EUICCProfiles) bool {
	if card == "" {
		return false
	}
	for _, group := range groups {
		if group.EID == "" {
			continue
		}
		for _, profile := range group.Profiles {
			if profile.State == 1 && normalizeSIMIdentifier(profile.ICCID) == card {
				return true
			}
		}
	}
	return false
}

func (c smsEmailCapture) candidates(items []receivedSMS) []smsmail.Message {
	var messages []smsmail.Message
	for _, item := range items {
		if c.unresolved(item) || item.Direction != "in" || item.Sender == "" || item.Content == "" || item.Timestamp.Before(c.connectedAt) {
			continue
		}
		messages = append(messages, smsmail.Message{ID: smsStableID(item), Sender: item.Sender, Body: item.Content, Received: item.Timestamp})
	}
	// The modem normally returns newest first. Deliver a batch in reception order.
	slices.SortStableFunc(messages, func(a, b smsmail.Message) int { return a.Received.Compare(b.Received) })
	return messages
}

func (a *app) forwardReceivedSMS(c smsEmailCapture, items []receivedSMS) bool {
	if c.epoch.IsZero() {
		return true
	}
	if c.card == "" {
		return false
	}
	messages := c.candidates(items)
	if !a.smsEmail.Wanted(c.epoch, messages) {
		return true
	}
	manager, _ := a.currentESIMManager()
	if manager == nil {
		return false
	}
	groups, err := manager.GetProfiles()
	// A hot swap can leave a cached profile list from the previous eUICC.
	if err == nil && !isActiveEmailProfile(c.card, groups) {
		if err = manager.RefreshOverview(); err == nil {
			groups, err = manager.GetProfiles()
		}
	}
	if err == nil && !isActiveEmailProfile(c.card, groups) {
		return a.beginEmailCapture() == c
	}
	if err != nil {
		return false
	}
	// Recheck the live ICCID after reading the SMS and the eUICC profile list.
	if a.beginEmailCapture() != c {
		return false
	}
	if err := a.smsEmail.Enqueue(c.epoch, messages); err != nil {
		a.smsEmail.ReportError(err)
		return false
	}
	return true
}

func (a *app) serveSMSEmail(w http.ResponseWriter, r *http.Request) {
	if principalFromRequest(r).Kind != "app" {
		writeCodedError(w, http.StatusForbidden, "native_app_required", "请在原生 App 中设置邮件转发", false)
		return
	}
	if a.smsEmail == nil {
		writeError(w, http.StatusServiceUnavailable, "邮件转发服务尚未就绪")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, a.smsEmail.Status())
		return
	}
	if r.URL.Path == "/api/sms/email/retry" {
		if err := a.smsEmail.Retry(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, a.smsEmail.Status())
		return
	}
	var body struct {
		smsmail.Settings
		Password string `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !decodeJSON(w, r, &body) {
		return
	}
	if r.URL.Path == "/api/sms/email/test" {
		if err := a.smsEmail.Test(r.Context(), body.Settings, body.Password); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		if err := a.smsEmail.Configure(body.Settings, body.Password); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		a.beginEmailCapture()
	}
	writeJSON(w, http.StatusOK, a.smsEmail.Status())
}

func (a *app) startEmailForwarder(ctx context.Context) {
	if a.smsEmail == nil {
		return
	}
	go a.smsEmail.Run(ctx)
	if a.modem != nil {
		// Serial modems use asynchronous SMS callbacks, including when the inbox is empty.
		// Observe the card independently so the first live callback has an established baseline.
		go func() {
			ticker := time.NewTicker(8 * time.Second)
			defer ticker.Stop()
			for {
				a.beginEmailCapture()
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
}
