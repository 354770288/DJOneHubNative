package main

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/iniwex5/vohive/internal/esim"
	"github.com/iniwex5/vohive/internal/smsmail"
)

// Module storage can retain SMS across card swaps. Only accept messages dated after
// the current card was first observed, during the same forwarding configuration.
type smsEmailSource struct {
	mu          sync.Mutex
	epoch       time.Time
	card        string
	connectedAt time.Time
}

type smsEmailCapture struct {
	epoch       time.Time
	card        string
	connectedAt time.Time
}

func (s *smsEmailSource) observe(epoch time.Time, card string, now time.Time) smsEmailCapture {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !epoch.Equal(s.epoch) || card != s.card {
		s.epoch, s.card, s.connectedAt = epoch, card, now
	}
	return smsEmailCapture{s.epoch, s.card, s.connectedAt}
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
		if item.Direction != "in" || item.Sender == "" || item.Content == "" || item.Timestamp.Before(c.connectedAt) {
			continue
		}
		messages = append(messages, smsmail.Message{ID: smsStableID(item), Sender: item.Sender, Body: item.Content, Received: item.Timestamp})
	}
	// The modem normally returns newest first. Deliver a batch in reception order.
	slices.SortStableFunc(messages, func(a, b smsmail.Message) int { return a.Received.Compare(b.Received) })
	return messages
}

func (a *app) forwardReceivedSMS(c smsEmailCapture, items []receivedSMS) {
	if c.card == "" {
		return
	}
	messages := c.candidates(items)
	if !a.smsEmail.Wanted(c.epoch, messages) {
		return
	}
	manager, _ := a.currentESIMManager()
	if manager == nil {
		return
	}
	groups, err := manager.GetProfiles()
	// A hot swap can leave a cached profile list from the previous eUICC.
	if err == nil && !isActiveEmailProfile(c.card, groups) {
		if err = manager.RefreshOverview(); err == nil {
			groups, err = manager.GetProfiles()
		}
	}
	if err != nil || !isActiveEmailProfile(c.card, groups) {
		return
	}
	// Recheck the live ICCID after reading the SMS and the eUICC profile list.
	if a.beginEmailCapture() != c {
		return
	}
	if err := a.smsEmail.Enqueue(c.epoch, messages); err != nil {
		a.smsEmail.ReportError(err)
	}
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
