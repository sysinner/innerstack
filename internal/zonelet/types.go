// Copyright 2015 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package zonelet

import (
	"log/slog"
	"slices"
	"sync"

	"github.com/lynkdb/kvgo/v2/pkg/kvapi"

	"github.com/sysinner/innerstack/v2/internal/config"
	"github.com/sysinner/innerstack/v2/internal/data"
	"github.com/sysinner/innerstack/v2/pkg/inapi"
)

type appInstanceEntry struct {
	Meta  *kvapi.Meta
	Value *inapi.AppInstance
}

type appInstanceSet struct {
	mu      sync.RWMutex
	idx     map[string]int
	arr     []*appInstanceEntry
	version uint64
	ready   bool
}

func (it *appInstanceSet) Flush(app *appInstanceEntry) error {
	it.mu.Lock()
	defer it.mu.Unlock()

	key := inapi.NsAppInstance(config.Config.Zonelet.ZoneName, app.Value.InstanceName())
	if rs := data.Zonelet.NewWriter(key, app.Value).SetPrevVersion(
		app.Meta.Version).Exec(); !rs.OK() {
		slog.Warn("update instance fail",
			"instance_name", app.Value.InstanceName(),
			"err", rs.ErrorMessage())
		return rs.Error()
	} else {
		newMeta := rs.Item().Meta
		it.store(app.Value, newMeta)
		app.Meta = newMeta
	}
	return nil
}

func (it *appInstanceSet) Refresh() error {
	it.mu.Lock()
	defer it.mu.Unlock()

	offset := inapi.NsAppInstance(config.Config.Zonelet.ZoneName, "")
	rs := data.Zonelet.NewRanger(offset, append(offset, 0xff)).
		SetLimit(inapi.Zonelet_MaxInstances).Exec()
	if !rs.OK() && !rs.NotFound() {
		return rs.Error()
	}

	// Rebuild idx/arr from the full KV snapshot so expired soft-deleted or
	// removed instances are evicted instead of leaking forever in memory.
	newIdx := make(map[string]int, len(rs.Items))
	newArr := make([]*appInstanceEntry, 0, len(rs.Items))
	var maxVer uint64

	for _, item := range rs.Items {
		var instance inapi.AppInstance
		if err := item.JsonDecode(&instance); err != nil {
			continue
		}

		if instance.Deploy == nil || instance.Spec == nil ||
			instance.Spec.Resources == nil {
			slog.Warn("refresh instance with invalid deploy or spec",
				"instance_name", instance.InstanceName())
			continue
		}

		name := instance.InstanceName()
		entry := &appInstanceEntry{
			Meta:  item.Meta,
			Value: &instance,
		}
		if pos, ok := it.idx[name]; ok && it.arr[pos].Meta.Version > item.Meta.Version {
			entry = it.arr[pos]
		}
		newIdx[name] = len(newArr)
		newArr = append(newArr, entry)
		maxVer = max(maxVer, entry.Meta.Version)
	}

	it.idx = newIdx
	it.arr = newArr
	it.version = max(it.version, maxVer)
	it.ready = true

	return nil
}

func (it *appInstanceSet) Store(app *inapi.AppInstance, meta *kvapi.Meta) {
	if meta == nil || app == nil {
		return
	}
	it.mu.Lock()
	defer it.mu.Unlock()
	it.store(app, meta)
}

func (it *appInstanceSet) store(app *inapi.AppInstance, meta *kvapi.Meta) {

	if it.idx == nil {
		it.idx = map[string]int{}
	}

	if app != nil && meta != nil {
		name := app.InstanceName()
		if pos, ok := it.idx[name]; ok {
			if meta.Version <= it.arr[pos].Meta.Version {
				return
			}
			it.arr[pos] = &appInstanceEntry{
				Meta:  meta,
				Value: app,
			}
		} else {
			entry := &appInstanceEntry{
				Meta:  meta,
				Value: app,
			}
			it.idx[name] = len(it.arr)
			it.arr = append(it.arr, entry)
		}
		it.version = max(it.version, meta.Version)
	}
}

func (it *appInstanceSet) Load(id string) *appInstanceEntry {
	it.mu.RLock()
	defer it.mu.RUnlock()

	if it.idx == nil {
		return nil
	}

	if pos, ok := it.idx[id]; ok {
		return it.arr[pos]
	}

	return nil
}

func (it *appInstanceSet) Iter(f func(entry *appInstanceEntry) bool) {
	it.mu.RLock()
	snap := slices.Clone(it.arr)
	it.mu.RUnlock()

	for _, v := range snap {
		if !f(v) {
			break
		}
	}
}

func (it *appInstanceSet) Len() int {
	it.mu.RLock()
	defer it.mu.RUnlock()
	return len(it.arr)
}

func (it *appInstanceSet) IsReady() bool {
	it.mu.RLock()
	defer it.mu.RUnlock()
	return it.ready
}

func (it *appInstanceSet) Clear() {
	it.mu.Lock()
	defer it.mu.Unlock()

	it.idx = map[string]int{}
	it.arr = []*appInstanceEntry{}
	it.version = 0
	it.ready = false
}
