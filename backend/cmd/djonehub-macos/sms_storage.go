package main

import (
	"errors"
	"fmt"
	"github.com/iniwex5/vohive/pkg/smscodec"
	"sort"
	"strings"
	"time"
)

type smsCommand func(string, time.Duration) (string, error)

func (cmd smsCommand) checked(s string) (string, error) {
	resp, err := cmd(s, 10*time.Second)
	if err == nil && !callModeATResponseSucceeded(resp) {
		err = fmt.Errorf("设备未确认 %s", strings.Split(s, "=")[0])
	}
	return resp, err
}
func (cmd smsCommand) selectSMS(storage string) error {
	if storage != "SM" && storage != "ME" {
		return errors.New("未知短信存储")
	}
	_, err := cmd.checked(fmt.Sprintf("AT+CPMS=%q,%q,%q", storage, storage, storage))
	return err
}
func (a *app) smsTransaction(work func(smsCommand) error) error {
	if a.modem == nil {
		return a.usbAT.smsTransaction(work)
	}
	return a.modem.WithSMSCommands(func(run func(string, time.Duration) (string, error)) error {
		return work(func(s string, t time.Duration) (string, error) {
			response, err := run(s, t)
			// Serial transport consumes terminal OK. USB retains it.
			if err == nil && !callModeATResponseIsError(response) {
				response += "\r\nOK"
			}
			return response, err
		})
	})
}
func (a *app) removeStoredSMS(items []receivedSMS) error {
	if err := a.ensureUSBAT(); err != nil {
		return err
	}
	card := a.emailCardID()
	return a.smsTransaction(func(cmd smsCommand) error { return cleanArchivedSMS(cmd, card, items) })
}
func (a *app) readStoredSMS() ([]receivedSMS, error) {
	var items []receivedSMS
	err := a.smsTransaction(func(cmd smsCommand) error {
		if _, err := cmd.checked("AT+CMGF=0"); err != nil {
			return err
		}
		var failures []error
		for _, mem := range []string{"SM", "ME"} {
			if err := cmd.selectSMS(mem); err != nil {
				failures = append(failures, err)
				continue
			}
			resp, err := cmd.checked("AT+CMGL=4")
			if err != nil {
				failures = append(failures, err)
				continue
			}
			items = append(items, decodeStoredSMS(mem, parseUSBATCMGL(resp))...)
		}
		return errors.Join(failures...)
	})
	return items, err
}

// Assemble only complete, unambiguous sets from this snapshot of one storage.
func decodeStoredSMS(mem string, pdus []usbATSMSPDU) []receivedSMS {
	type segment struct {
		sms   receivedSMS
		pdu   usbATSMSPDU
		seq   int
		total int
	}
	groups := map[string][]segment{}
	var result []receivedSMS
	for _, p := range pdus {
		m, c, err := decodeUSBATPDU(p.header, p.pdu)
		if err != nil {
			result = append(result, receivedSMS{Sender: "PDU", Content: "[短信解析失败] " + p.pdu, Timestamp: time.Time{}})
			continue
		}
		m.ModuleStorage = mem
		m.ModuleIndex = p.index
		m.Direction = "in"
		m.parts = []usbATSMSPDU{p}
		if !c.IsConcat {
			result = append(result, m)
			continue
		}
		key := fmt.Sprintf("%s/%d/%d/%d", m.Sender, c.RefBits, c.Ref, c.Total)
		groups[key] = append(groups[key], segment{m, p, c.Seq, c.Total})
	}
	for _, group := range groups {
		if len(group) != group[0].total {
			continue
		}
		sort.Slice(group, func(i, j int) bool { return group[i].seq < group[j].seq })
		m := group[0].sms
		m.parts = nil
		var body strings.Builder
		for i, g := range group {
			if g.seq != i+1 {
				break
			}
			m.parts = append(m.parts, g.pdu)
			body.WriteString(g.sms.Content)
		}
		if len(m.parts) == len(group) {
			m.Content = body.String()
			result = append(result, m)
		}
	}
	return result
}
func cleanArchivedSMS(cmd smsCommand, card string, items []receivedSMS) error {
	for _, item := range items {
		for _, part := range item.parts {
			if card == "" || part.index < 0 || part.pdu == "" {
				return errors.New("短信来源待核对")
			}
			if err := cmd.selectSMS(item.ModuleStorage); err != nil {
				return err
			}
			resp, err := cmd.checked(fmt.Sprintf("AT+CMGR=%d", part.index))
			if err != nil {
				return err
			}
			matched := false
			lines := splitATLines(resp)
			for i, line := range lines {
				if strings.HasPrefix(line, "+CMGR:") && i+1 < len(lines) {
					p, _ := smscodec.TrimFullPDUHexByATHeader(lines[i+1], line)
					matched = strings.EqualFold(p, part.pdu)
					break
				}
			}
			if !matched {
				return errors.New("短信位置已变化，保留原件")
			}
			id, err := cmd.checked("AT+QCCID")
			if err != nil {
				return err
			}
			if normalizeSIMIdentifier(parseUSBATPrefixed(id, "+QCCID:")) != card {
				return errors.New("卡片已变化，保留原件")
			}
			if _, err := cmd.checked(fmt.Sprintf("AT+CMGD=%d", part.index)); err != nil {
				return err
			}
		}
	}
	return nil
}
