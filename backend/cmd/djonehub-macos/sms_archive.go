package main

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sort"
	"sync"
	"time"
)

// smsArchive 本机短信归档：持久化到 Application Support 目录 JSON 文件
type smsArchive struct {
	mu      sync.Mutex
	path    string
	loadErr error
	items   []receivedSMS
}

func newSMSArchive(path string) *smsArchive {
	ar := &smsArchive{path: path}
	ar.load()
	return ar
}

func (ar *smsArchive) load() {
	data, err := os.ReadFile(ar.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(data, &ar.items)
	}
	ar.loadErr = err
}

func (ar *smsArchive) save() error {
	if ar.loadErr != nil {
		return ar.loadErr
	}
	return writePrivateJSON(ar.path, ar.items)
}

// snapshot 返回归档内容副本
func (ar *smsArchive) snapshot() []receivedSMS {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	return append([]receivedSMS(nil), ar.items...)
}

// add 合并新短信到归档（去重），返回新增数量；短信归本机所有，清除模块位置信息
func (ar *smsArchive) add(items []receivedSMS) (int, error) {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if ar.loadErr != nil {
		return 0, ar.loadErr
	}
	old := ar.items
	seen := make(map[string]bool, len(ar.items)+len(items))
	for _, it := range ar.items {
		seen[smsCacheKey(it)] = true
	}
	added := 0
	for _, it := range items {
		key := smsCacheKey(it)
		if seen[key] {
			continue
		}
		seen[key] = true
		// 保留原始来源（SM/ME），标记已归档到本机
		it.Archived = true
		if added == 0 {
			ar.items = slices.Clone(old)
		}
		it.parts = nil
		ar.items = append(ar.items, it)
		added++
	}
	if added > 0 {
		sort.SliceStable(ar.items, func(i, j int) bool {
			return ar.items[i].Timestamp.After(ar.items[j].Timestamp)
		})
		if err := ar.save(); err != nil {
			ar.items = old
			return 0, err
		}
	}
	return added, nil
}

// remove 按发送者、内容和最接近的时间删除一条归档短信。
func (ar *smsArchive) remove(sender, content string, ts time.Time) {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	index := closestSMSMatchIndex(ar.items, sender, content, ts)
	if index < 0 {
		return
	}
	ar.items = append(ar.items[:index], ar.items[index+1:]...)
	ar.save()
}

// removeID 删除同一逻辑短信的全部归档表示。
func (ar *smsArchive) removeID(id string) int {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	filtered, deleted := removeSMSByID(ar.items, id)
	if deleted > 0 {
		ar.items = filtered
		ar.save()
	}
	return deleted
}

// removeSender 删除同一号码的全部本机归档，返回删除数量。
func (ar *smsArchive) removeSender(sender string) int {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	filtered := ar.items[:0]
	deleted := 0
	for _, it := range ar.items {
		if smsSenderMatches(it.Sender, sender) {
			deleted++
			continue
		}
		filtered = append(filtered, it)
	}
	if deleted > 0 {
		ar.items = filtered
		ar.save()
	}
	return deleted
}

func (ar *smsArchive) clear() {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if len(ar.items) > 0 {
		ar.items = nil
		ar.save()
	}
}
