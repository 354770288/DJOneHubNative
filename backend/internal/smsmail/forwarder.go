package smsmail

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type secrets interface {
	put(id, password string) error
	get(id string) (string, error)
	remove(id string)
}

type queued struct {
	Message
	Uncertain bool `json:"uncertain,omitempty"`
}

const maxQueued = 1000
const seenRetention = 90 * 24 * time.Hour

type diskState struct {
	RetryAfter        time.Time `json:"retry_after,omitempty"`
	Failures          int       `json:"failures,omitempty"`
	CredentialBlocked bool      `json:"credential_blocked,omitempty"`

	Settings   Settings             `json:"settings"`
	SecretID   string               `json:"secret_id,omitempty"`
	Since      time.Time            `json:"since"`
	Seen       map[string]time.Time `json:"seen,omitempty"`
	Queue      []queued             `json:"queue,omitempty"`
	LastResult string               `json:"last_result,omitempty"`
}

type Status struct {
	Settings      Settings `json:"settings"`
	PasswordSaved bool     `json:"password_saved"`
	Pending       int      `json:"pending"`
	Uncertain     int      `json:"uncertain"`
	LastResult    string   `json:"last_result"`
}

type Forwarder struct {
	mu sync.Mutex
	// An update waits for any submission already in progress, then invalidates the old destination.
	submitMu sync.Mutex
	path     string
	state    diskState
	fault    error
	vault    secrets
	send     func(context.Context, Settings, string, Message) error
	wake     chan struct{}
}

func Open(path string) *Forwarder {
	f := &Forwarder{
		path: path, vault: keychain{}, wake: make(chan struct{}, 1),
		send: func(ctx context.Context, s Settings, password string, m Message) error {
			return deliver(ctx, s, password, m, &tls.Config{MinVersion: tls.VersionTLS12})
		},
		state: diskState{Settings: Settings{Port: 465, Security: "tls"}},
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f
	}
	if err != nil || json.Unmarshal(data, &f.state) != nil ||
		(f.state.Settings.Enabled && (f.state.Settings.validate() != nil || f.state.SecretID == "" || f.state.Since.IsZero())) {
		f.fault = errors.New("邮件转发配置读取失败，已暂停转发")
		f.state.Settings.Enabled = false
	}
	return f
}

func (f *Forwarder) Status() Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := Status{Settings: f.state.Settings, PasswordSaved: f.state.SecretID != "", LastResult: f.state.LastResult}
	if f.fault != nil {
		s.LastResult = f.fault.Error()
	}
	for _, q := range f.state.Queue {
		if q.Uncertain {
			s.Uncertain++
		} else {
			s.Pending++
		}
	}
	return s
}

func (f *Forwarder) Since() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.state.Settings.Enabled || f.fault != nil {
		return time.Time{}
	}
	return f.state.Since
}

func (f *Forwarder) notify() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// commit publishes a complete snapshot only after the private file has been replaced.
func (f *Forwarder) commit(state diskState) error {
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".sms-email-*")
	if err == nil {
		defer os.Remove(tmp.Name())
		err = json.NewEncoder(tmp).Encode(state)
		if err == nil {
			err = tmp.Sync()
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), f.path)
		}
	}
	if err != nil {
		return errors.New("无法保存邮件转发状态，请检查本机存储权限和空间")
	}
	f.state = state
	return nil
}

func randomID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (f *Forwarder) Configure(s Settings, password string) error {
	f.submitMu.Lock()
	defer f.submitMu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	s = s.normalized()
	if s.Enabled {
		if err := s.validate(); err != nil {
			return err
		}
	}
	next := f.state
	oldSecret := next.SecretID
	if !s.sameLogin(next.Settings) {
		next.SecretID = ""
	}
	if password != "" {
		if strings.ContainsRune(password, 0) {
			return errors.New("SMTP 授权码不能包含空字符")
		}
		next.SecretID = randomID()
		if err := f.vault.put(next.SecretID, password); err != nil {
			return err
		}
	}
	if s.Enabled && next.SecretID == "" {
		return errors.New("请输入此服务器和账号的 SMTP 授权码")
	}
	// Correcting a credential must also allow the same queued mail to be retried.
	// Changing a delivery address or turning forwarding off starts a fresh subscription.
	if s.Enabled != next.Settings.Enabled || s.To != next.Settings.To || f.fault != nil {
		next.Since = time.Now().UTC()
		next.Queue, next.Seen, next.LastResult = nil, nil, ""
	}
	next.Settings = s
	next.CredentialBlocked = false
	next.Failures = 0
	next.RetryAfter = time.Time{}
	if err := f.commit(next); err != nil {
		if password != "" {
			f.vault.remove(next.SecretID)
		}
		return err
	}
	f.fault = nil
	if oldSecret != "" && oldSecret != next.SecretID {
		f.vault.remove(oldSecret)
	}
	f.notify()
	return nil
}

func (f *Forwarder) Test(ctx context.Context, s Settings, password string) error {
	s = s.normalized()
	if err := s.validate(); err != nil {
		return err
	}
	if password == "" {
		f.mu.Lock()
		id, same := f.state.SecretID, s.sameLogin(f.state.Settings)
		f.mu.Unlock()
		if !same || id == "" {
			return errors.New("请输入此服务器和账号的 SMTP 授权码")
		}
		var err error
		password, err = f.vault.get(id)
		if err != nil {
			return err
		}
	}
	return f.send(ctx, s, password, Message{ID: randomID(), Sender: "DJOneHub", Body: "这是一封测试邮件，用于确认 eSIM 短信转发设置。", Received: time.Now()})
}

func (f *Forwarder) newMessage(m Message, since time.Time) bool {
	_, known := f.state.Seen[m.ID]
	return !known && m.ID != "" && !m.Received.Before(since) && m.Body != ""
}

func (f *Forwarder) Wanted(since time.Time, messages []Message) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if since.IsZero() || !f.state.Settings.Enabled || !f.state.Since.Equal(since) || f.fault != nil {
		return false
	}
	return slices.ContainsFunc(messages, func(m Message) bool { return f.newMessage(m, since) })
}

func (f *Forwarder) Enqueue(since time.Time, messages []Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if since.IsZero() || !f.state.Settings.Enabled || !f.state.Since.Equal(since) || f.fault != nil {
		return nil
	}
	next := f.state
	next.Seen = maps.Clone(next.Seen)
	if next.Seen == nil {
		next.Seen = make(map[string]time.Time)
	}
	next.Queue = slices.Clone(next.Queue)
	cutoff := time.Now().Add(-seenRetention)
	pending := map[string]bool{}
	for _, q := range next.Queue {
		pending[q.ID] = true
	}
	for id, seen := range next.Seen {
		if seen.Before(cutoff) && !pending[id] {
			delete(next.Seen, id)
		}
	}
	var backlog error
	for _, m := range messages {
		if _, known := next.Seen[m.ID]; known || !f.newMessage(m, since) {
			continue
		}
		if m.Received.Before(cutoff) {
			backlog = errors.New("有超出投递核对期限的短信，已保留原件")
			continue
		}
		if len(next.Queue) >= maxQueued {
			backlog = errors.New("邮件积压已达上限，已保留其余短信原件")
			break
		}
		next.Seen[m.ID] = m.Received
		next.Queue = append(next.Queue, queued{Message: m})
	}
	if len(next.Queue) == len(f.state.Queue) && len(next.Seen) == len(f.state.Seen) {
		return backlog
	}
	if err := f.commit(next); err != nil {
		return err
	}
	f.notify()
	return backlog
}

// An interrupted DATA acknowledgement cannot be safely retried automatically. The user may explicitly retry.
func (f *Forwarder) Retry() error {
	f.submitMu.Lock()
	defer f.submitMu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	next.Queue = slices.Clone(next.Queue)
	for i := range next.Queue {
		next.Queue[i].Uncertain = false
	}
	if err := f.commit(next); err != nil {
		return err
	}
	f.notify()
	return nil
}

func (f *Forwarder) Run(ctx context.Context) {
	// A pending queue is also drained on restart. Temporary delivery failures retry after one minute.
	f.notify()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-f.wake:
		}
		for ctx.Err() == nil && f.sendNext(ctx) {
		}
	}
}

func (f *Forwarder) sendNext(ctx context.Context) bool {
	f.submitMu.Lock()
	defer f.submitMu.Unlock()
	f.mu.Lock()
	state := f.state
	index := slices.IndexFunc(state.Queue, func(q queued) bool { return !q.Uncertain })
	if f.fault != nil || !state.Settings.Enabled || index < 0 || state.CredentialBlocked || time.Now().Before(state.RetryAfter) {
		f.mu.Unlock()
		return false
	}
	state.Queue = slices.Clone(state.Queue)
	message := state.Queue[index].Message
	state.Queue[index].Uncertain = true
	if err := f.commit(state); err != nil {
		f.state.LastResult = err.Error()
		f.mu.Unlock()
		return false
	}
	f.mu.Unlock()
	password, err := f.vault.get(state.SecretID)
	if err == nil {
		err = f.send(ctx, state.Settings, password, message)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	next.Queue = slices.Clone(next.Queue)
	if err == nil {
		next.Failures = 0
		next.RetryAfter = time.Time{}
		next.Queue = slices.Delete(next.Queue, index, index+1)
		next.LastResult = "SMTP 服务器已接受邮件 · " + time.Now().Format("01-02 15:04")
	} else {
		next.Queue[index].Uncertain = errors.Is(err, errUncertain)
		next.LastResult = err.Error()
		if errors.Is(err, errCredentials) {
			next.CredentialBlocked = true
		} else if !next.Queue[index].Uncertain {
			next.Failures = min(next.Failures+1, 7)
			next.RetryAfter = time.Now().Add(time.Minute << (next.Failures - 1))
		}
	}
	if e := f.commit(next); e != nil {
		f.state.LastResult = e.Error()
		return false
	}
	return err == nil || errors.Is(err, errUncertain)
}

func (f *Forwarder) ReportError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.LastResult = err.Error()
}
