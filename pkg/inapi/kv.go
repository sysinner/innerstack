package inapi

import (
	"slices"
	"sync"

	"github.com/lynkdb/kvgo/v2/pkg/kvapi"
)

type KvEntry struct {
	Meta  *kvapi.Meta
	Value interface{}
}

type KvSet struct {
	mu      sync.RWMutex
	idx     map[string]int
	arr     []*KvEntry
	version uint64
	ready   bool
}

func (it *KvSet) Fresh(fn func() error) {
	if err := fn(); err == nil {
		it.mu.Lock()
		if len(it.arr) > 0 {
			it.ready = true
		}
		it.mu.Unlock()
	}
}

func (it *KvSet) Store(key string, meta *kvapi.Meta, val any) {
	if val == nil {
		return
	}
	it.mu.Lock()
	defer it.mu.Unlock()

	if it.idx == nil {
		it.idx = map[string]int{}
	}

	entry := &KvEntry{
		Meta:  meta,
		Value: val,
	}
	if pos, ok := it.idx[key]; ok {
		it.arr[pos] = entry
	} else {
		it.idx[key] = len(it.arr)
		it.arr = append(it.arr, entry)
	}

	if meta != nil {
		it.version = max(it.version, meta.Version)
	}
}

func (it *KvSet) Load(key string) *KvEntry {
	it.mu.RLock()
	defer it.mu.RUnlock()

	if it.idx == nil {
		return nil
	}

	if pos, ok := it.idx[key]; ok {
		return it.arr[pos]
	}

	return nil
}

func (it *KvSet) Iter(f func(entry *KvEntry) bool) {
	it.mu.RLock()
	snap := slices.Clone(it.arr)
	it.mu.RUnlock()

	for _, v := range snap {
		if !f(v) {
			break
		}
	}
}

func (it *KvSet) Len() int {
	it.mu.RLock()
	defer it.mu.RUnlock()
	return len(it.arr)
}

func (it *KvSet) IsReady() bool {
	it.mu.RLock()
	defer it.mu.RUnlock()
	return it.ready
}

func (it *KvSet) Clear() {
	it.mu.Lock()
	defer it.mu.Unlock()

	it.idx = map[string]int{}
	it.arr = []*KvEntry{}
	it.version = 0
	it.ready = false
}
