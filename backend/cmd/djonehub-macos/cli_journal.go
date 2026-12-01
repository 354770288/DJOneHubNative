package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"syscall"
	"time"
)

type cliReceipt struct {
	Hash    string         `json:"hash"`
	Created time.Time      `json:"created"`
	Status  int            `json:"status,omitempty"`
	Result  map[string]any `json:"result,omitempty"`
}

func withCLIJournal(path string, edit func(map[string]cliReceipt) bool) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	records := map[string]cliReceipt{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &records); err != nil {
			return err
		}
		if records == nil {
			return errors.New("invalid request journal")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for k, v := range records {
		if time.Since(v.Created) > agentIdempotencyTTL {
			delete(records, k)
		}
	}
	if !edit(records) {
		return nil
	}
	return writePrivateJSON(path, records)
}
func journalKey(key string) string { d := sha256.Sum256([]byte(key)); return hex.EncodeToString(d[:]) }
func claimCLIRequest(path, key, hash string) (*cliReceipt, error) {
	var prior *cliReceipt
	key = journalKey(key)
	err := withCLIJournal(path, func(records map[string]cliReceipt) bool {
		if r, ok := records[key]; ok {
			prior = &r
			return false
		}
		records[key] = cliReceipt{Hash: hash, Created: time.Now()}
		return true
	})
	return prior, err
}
func finishCLIRequest(path, key, hash string, resp *bufferedResponseWriter) error {
	key = journalKey(key)
	return withCLIJournal(path, func(records map[string]cliReceipt) bool {
		r := records[key]
		if r.Hash != hash {
			return false
		}
		r.Status = resp.status
		if r.Status == 0 {
			r.Status = 200
		}
		var fields map[string]any
		_ = json.Unmarshal(resp.body.Bytes(), &fields)
		r.Result = map[string]any{}
		for _, k := range []string{"accepted", "sent", "segments", "already_idle", "ok", "switch_accepted", "recovery_pending", "module_reboot_requested", "reconnect_wait_seconds"} {
			switch v := fields[k].(type) {
			case bool:
				r.Result[k] = v
			case float64:
				r.Result[k] = v
			}
		}
		records[key] = r
		return true
	})
}
func (r cliReceipt) replay(w http.ResponseWriter, hash string) {
	if r.Hash != hash {
		writeCodedError(w, 409, "idempotency_key_reused", "相同请求编号的内容不同", false)
		return
	}
	if r.Status == 0 {
		writeCodedError(w, 409, "result_uncertain", "上次操作结果待核对，请检查设备", false)
		return
	}
	if r.Status >= 400 {
		writeCodedError(w, r.Status, "previous_request_failed", "该请求之前已返回错误，请核对设备状态", false)
		return
	}
	writeJSON(w, r.Status, r.Result)
}
