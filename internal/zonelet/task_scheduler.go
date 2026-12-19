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
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/sysinner/innerstack/v2/internal/config"
	"github.com/sysinner/innerstack/v2/internal/data"
	"github.com/sysinner/innerstack/v2/internal/inutil"
	"github.com/sysinner/innerstack/v2/internal/status"
	"github.com/sysinner/innerstack/v2/internal/zonelet/network"
	"github.com/sysinner/innerstack/v2/internal/zonelet/scheduler"
	"github.com/sysinner/innerstack/v2/pkg/inapi"
)

var (
	lastRefreshed int64 = 0
	forceFreshTTL int64 = 1800

	schedFailBackoff    = map[string]int64{}
	schedFailBackoffSec = int64(15)
)

func schedulerRefresh(forceRefresh bool) error {

	if !status.IsZoneletLeader() {
		return nil
	}

	tn := time.Now().Unix()

	// bumped tracks apps whose Deploy.Revision has been incremented in this
	// tick due to a resource-binding change on an already-placed replica.
	bumped := map[string]bool{}

	if !forceRefresh &&
		(lastRefreshed+forceFreshTTL < tn || gHostOperateSet.Len() == 0 ||
			status.Zonelet_ForceRefresh.Load()) {
		forceRefresh = true
		lastRefreshed = tn
		status.Zonelet_ForceRefresh.Store(false)
	}

	// Restore zone VPC networking on leader
	if forceRefresh {

		if err := zoneNetMgr.Restore(config.Config.Zonelet.ZoneName); err != nil {
			return err
		}

		var zone inapi.Zone
		if rs := data.Zonelet.NewReader(
			inapi.NsZoneletInfo(config.Config.Zonelet.ZoneName)).Exec(); !rs.OK() {
			return rs.Error()
		} else if err := rs.Item().JsonDecode(&zone); err != nil {
			return err
		} else if zone.VpcBridgeCidr != "" && zone.VpcInstanceCidr != "" {
			if err := zoneNetMgr.ZoneSetup(config.Config.Zonelet.ZoneName,
				zone.VpcBridgeCidr, zone.VpcInstanceCidr, zone.VpcNetworkDomain); err != nil {
				slog.Error("scheduler VPC zone setup failed", "err", err.Error())
			}
		}

		if !zoneNetMgr.IsReady() && config.Config.Zonelet.VpcBridgeCidr != "" {
			if err := zoneNetMgr.ZoneSetup(
				config.Config.Zonelet.ZoneName,
				config.Config.Zonelet.VpcBridgeCidr,
				config.Config.Zonelet.VpcInstanceCidr,
				config.Config.Zonelet.VpcNetworkDomain); err != nil {
				slog.Error("scheduler VPC zone setup failed", "err", err.Error())
			}
		}
	}

	var (
		hostPortMap = map[string][]uint32{}

		instanceMap = []*appInstanceEntry{}

		pendingInstances []*appInstanceEntry

		nowSec = time.Now().Unix()
	)

	{
		var (
			offset = inapi.NsHostInfo(config.Config.Zonelet.ZoneName, "")
			rs     = data.Zonelet.NewRanger(offset, append(offset, 0xff)).
				SetLimit(inapi.Zonelet_MaxHosts).Exec()
		)
		if !rs.OK() && !rs.NotFound() {
			return rs.Error()
		}

		for _, item := range rs.Items {
			var host inapi.Host
			if err := item.JsonDecode(&host); err != nil {
				continue
			}

			if host.Deploy == nil {
				host.Deploy = &inapi.HostDeploy{}
			}

			gHostSet.Store(host.Id, item.Meta, &host)

			if !zoneNetMgr.IsReady() {
				continue
			}

			chg, err := zoneNetMgr.RefreshHostNetwork(config.Config.Zonelet.ZoneName, &host)
			if err != nil {
				slog.Warn("scheduler host network refresh fail",
					"host_id", host.Id,
					"peer", host.PeerAddr,
					"bridge-ip", host.Deploy.VpcBridgeIp,
					"instance_cidr", host.Deploy.VpcInstanceCidr,
					"err", err.Error())
				continue
			} else if !chg {
				continue
			}

			slog.Warn("scheduler host VPC setup",
				"host_id", host.Id,
				"host_peer", host.PeerAddr,
				"bridge_ip", host.Deploy.VpcBridgeIp,
				"instance_cidr", host.Deploy.VpcInstanceCidr)

			if rs := data.Zonelet.NewWriter(
				inapi.NsHostInfo(config.Config.Zonelet.ZoneName, host.Id), &host).
				SetPrevVersion(item.Meta.Version).Exec(); !rs.OK() {
				return rs.Error()
			} else {
				gHostSet.Store(host.Id, rs.Item().Meta, &host)
			}
		}
	}

	if forceRefresh || !gAppInstanceSet.IsReady() {
		if err := gAppInstanceSet.Refresh(); err != nil {
			return err
		}
		if zoneNetMgr.IsReady() {
			activeRepIds := map[string]struct{}{}
			gAppInstanceSet.Iter(func(app *appInstanceEntry) bool {
				if app == nil || app.Value == nil || app.Value.Deploy == nil {
					return true
				}
				for _, rep := range app.Value.Deploy.Replicas {
					if rep != nil {
						activeRepIds[fmt.Sprintf("%s_%d", app.Value.InstanceName(), rep.Id)] = struct{}{}
					}
				}
				return true
			})
			if err := zoneNetMgr.ReclaimInstances(activeRepIds); err != nil {
				slog.Warn("scheduler IPAM reclaim failed", "err", err.Error())
			}
		}
	}

	gAppInstanceSet.Iter(func(app *appInstanceEntry) bool {
		// Skip soft-deleted instances: they must not be scheduled, resource-
		// counted, or Flushed here. A Flush writes without SetTTL and would
		// clear the soft-delete TTL, making the key permanent. Soft-deleted
		// instances are still delivered to their hosts via HostStatusUpdate,
		// which iterates the set directly (not instanceMap).
		if app.Value.Deploy.Action == inapi.OpActionDelete {
			return true
		}

		needsSched := len(app.Value.Deploy.Replicas) < int(app.Value.Deploy.ReplicaCap)
		if !needsSched {
			for _, rep := range app.Value.Deploy.Replicas {
				if rep.HostId == "" {
					needsSched = true
					break
				}
			}
		}
		if needsSched && nowSec >= schedFailBackoff[app.Value.InstanceName()] {
			pendingInstances = append(pendingInstances, app)
		}

		for _, rep := range app.Value.Deploy.Replicas {
			if rep.HostId == "" {
				continue
			}
			if _, ok := hostPortMap[rep.HostId]; !ok {
				hostPortMap[rep.HostId] = []uint32{}
			}
			for _, sp := range rep.ServicePorts {
				if sp.HostPort > 0 &&
					!slices.Contains(hostPortMap[rep.HostId], sp.HostPort) {
					hostPortMap[rep.HostId] = append(hostPortMap[rep.HostId], sp.HostPort)
				}
			}
		}

		instanceMap = append(instanceMap, app)

		return true
	})

	// // Resolve app dependencies for all instances (inject dependent configs/services)
	// for _, instance := range instanceMap {
	// 	resolveAppDependencies(instance)
	// }

	{
		var portSyncErr error
		gHostSet.Iter(func(item *inapi.KvEntry) bool {
			host := item.Value.(*inapi.Host)
			ports := hostPortMap[host.Id]

			if host.Deploy == nil {
				host.Deploy = &inapi.HostDeploy{}
			}

			slices.Sort(host.Deploy.PortUsed)
			slices.Sort(ports)
			if slices.Compare(host.Deploy.PortUsed, ports) == 0 {
				return true
			}

			host.Deploy.PortUsed = ports
			hostKey := inapi.NsHostInfo(config.Config.Zonelet.ZoneName, host.Id)
			rs := data.Zonelet.NewWriter(hostKey, host).SetPrevVersion(
				item.Meta.Version).Exec()
			if !rs.OK() {
				slog.Warn("scheduler update host port_used fail",
					"host_id", host.Id,
					"err", rs.ErrorMessage())
				portSyncErr = rs.Error()
				return false
			}
			slog.Warn("scheduler update host port_used",
				"host_id", host.Id,
				"ports", ports)
			gHostSet.Store(host.Id, rs.Item().Meta, host)
			return true
		})
		if portSyncErr != nil {
			return portSyncErr
		}
	}

	// Advance each app's stage root to the current Deploy.Revision before any
	// resource work that may itself bump the revision (port/IPAM rebinds).
	for _, app := range instanceMap {
		schedulerReconcileDeployRevision(app)
	}

	for _, app := range instanceMap {

		ports := map[uint32]*inapi.AppSpecServicePort{}
		for _, sp := range app.Value.Spec.ServicePorts {
			if sp == nil || sp.Port < 1 || sp.Port >= 65536 {
				continue
			}
			ports[sp.Port] = sp
		}

		for _, rep := range app.Value.Deploy.Replicas {
			if rep.HostId == "" {
				continue
			}
			kvHost := gHostSet.Load(rep.HostId)
			if kvHost == nil {
				continue
			}
			host := kvHost.Value.(*inapi.Host)

			flush := false
			setPorts := make([]*inapi.AppDeployServicePort, 0, len(ports))
			for _, sp := range rep.ServicePorts {
				if _, ok := ports[sp.Port]; ok && sp.HostPort > 0 &&
					!slices.ContainsFunc(setPorts, func(p *inapi.AppDeployServicePort) bool {
						return p.Port == sp.Port
					}) {
					setPorts = append(setPorts, sp)
				}
			}

			if len(setPorts) != len(rep.ServicePorts) {
				flush = true
			}

			if !flush && len(setPorts) == len(ports) {
				continue
			}

			for _, sp := range ports {

				if slices.ContainsFunc(setPorts, func(p *inapi.AppDeployServicePort) bool {
					return p.Port == sp.Port
				}) {
					continue
				}

				hp := network.HostPortAlloc(host.Deploy.PortUsed, 0)
				if hp == 0 {
					slog.Warn("scheduler port alloc failed",
						"host_id", rep.HostId,
						"box_port", sp.Port)
					continue
				}
				slog.Warn("scheduler port alloc",
					"host_id", rep.HostId,
					"box_port", sp.Port,
					"host_port", hp)

				host.Deploy.PortUsed = append(host.Deploy.PortUsed, hp)
				slices.Sort(host.Deploy.PortUsed)
				setPorts = append(setPorts, &inapi.AppDeployServicePort{
					Name:     sp.Name,
					Port:     sp.Port,
					HostPort: hp,
				})
				flush = true
			}

			if !flush {
				continue
			}

			rep.ServicePorts = setPorts

			rev := schedulerBumpRevision(app, bumped)
			repStage := app.Value.Deploy.StagesRoot().ReplicaStage(rep.Id)
			pa := repStage.Child(inapi.AppDeployStageNamePortAlloc, inapi.AppStageOwnerZonelet)
			pa.SetInstant("")
			pa.Revision = rev

			if err := gAppInstanceSet.Flush(app); err != nil {
				slog.Warn("scheduler update instance fail",
					"instance_name", app.Value.InstanceName(),
					"err", err.Error())
				return err
			}

			slog.Warn("scheduler alloc instance vpc",
				"instance_name", app.Value.InstanceName(),
				"rep_id", rep.Id,
				"ports", setPorts)

			// Persist host with updated port_used
			hostKey := inapi.NsHostInfo(config.Config.Zonelet.ZoneName, host.Id)
			if rs := data.Zonelet.NewWriter(hostKey, host).SetPrevVersion(
				kvHost.Meta.Version).Exec(); !rs.OK() {
				slog.Warn("scheduler update host port_used fail",
					"host_id", host.Id,
					"err", rs.ErrorMessage())
				return rs.Error()
			} else {
				gHostSet.Store(host.Id, rs.Item().Meta, host)
			}
		}

		if !zoneNetMgr.IsReady() {
			continue
		}

		for _, rep := range app.Value.Deploy.Replicas {
			if rep.HostId == "" {
				continue
			}

			if rep.VpcIpv4 != "" {
				if s := zoneNetMgr.VpcInstance(rep.VpcIpv4); s == "" ||
					s != fmt.Sprintf("%s_%d", app.Value.InstanceName(), rep.Id) {
					rep.VpcIpv4 = ""
				} else {
					continue
				}
			}

			if hostNet := zoneNetMgr.HostNetwork(rep.HostId); hostNet == nil {
				continue
			}
			rep.VpcIpv4 = zoneNetMgr.AllocHostSubNetwork(config.Config.Zonelet.ZoneName,
				rep.HostId, app.Value.InstanceName(), rep.Id)
			if rep.VpcIpv4 == "" {
				continue
			}

			rev := schedulerBumpRevision(app, bumped)
			repStage := app.Value.Deploy.StagesRoot().ReplicaStage(rep.Id)
			ia := repStage.Child(inapi.AppDeployStageNameIpamAlloc, inapi.AppStageOwnerZonelet)
			ia.SetInstant(rep.VpcIpv4)
			ia.Revision = rev

			if err := gAppInstanceSet.Flush(app); err != nil {
				slog.Warn("scheduler update instance fail",
					"instance_name", app.Value.InstanceName(),
					"err", err.Error())
				return err
			}

			slog.Warn("scheduler alloc instance vpc",
				"instance_name", app.Value.InstanceName(),
				"ip", rep.VpcIpv4)
		}
	}

	if len(pendingInstances) == 0 && gHostOperateSet.Len() > 0 {
		return nil
	}

	var (
		schedResources = &scheduler.ScheduleHostList{}
		schedHosts     = map[string]*scheduler.ScheduleHostItem{}
	)

	hostDownSec := config.Config.Alerts.HostDownSec()

	gHostSet.Iter(func(kvHost *inapi.KvEntry) bool {

		host := kvHost.Value.(*inapi.Host)
		hostStatusVal, ok := status.Zonelet_HostStatusSet.Load(host.Id)
		if !ok {
			return true
		}
		hs, ok := hostStatusVal.(*inapi.HostStatus)
		if !ok || hs == nil {
			return true
		}
		// Exclude dead/offline hosts whose last status report is stale.
		if hs.Updated <= 0 || nowSec-hs.Updated > hostDownSec {
			return true
		}

		if hs.CpuCores <= 0 ||
			hs.MemTotal <= 0 ||
			hs.DiskTotalBytes <= 0 {
			return true
		}

		schedHostItem := &scheduler.ScheduleHostItem{
			Id:       host.Id,
			OpAction: []string{inapi.HostSetupStart},

			CpuTotal: int64(hs.CpuCores) * 1000,
			CpuUsed:  hostCpuUsedMc(hs),

			MemTotal: hs.MemTotal,
			MemUsed:  hs.MemUsed,

			Volumes: []*scheduler.ScheduleHostVolume{
				{
					Name:  "default",
					Total: hs.DiskTotalBytes,
					Used:  hs.DiskTotalBytes - hs.DiskFreeBytes,
				},
			},
		}

		schedHosts[host.Id] = schedHostItem
		schedResources.Hosts = append(schedResources.Hosts, schedHostItem)

		return true
	})

	if len(schedHosts) == 0 {
		slog.Warn("scheduler no available hosts")
		return nil
	}

	// Calculate already allocated resources from existing replicas
	for _, app := range instanceMap {
		for _, rep := range app.Value.Deploy.Replicas {
			if rep.HostId == "" {
				continue
			}
			if host, ok := schedHosts[rep.HostId]; ok {
				host.CpuAlloc += app.Value.Deploy.CpuLimit
				host.MemAlloc += app.Value.Deploy.MemoryLimit
				host.Volumes[0].Alloc += app.Value.Deploy.VolumeLimit
			}
		}
	}

	for _, host := range schedResources.Hosts {
		hostOp := &inapi.HostOperate{
			CpuAlloc:     host.CpuAlloc,
			MemAlloc:     host.MemAlloc,
			StorageAlloc: host.Volumes[0].Alloc,
		}
		gHostOperateSet.Store(host.Id, nil, hostOp)
	}

	if len(pendingInstances) == 0 {
		return nil
	}

	sched := scheduler.NewScheduler()

	// Schedule pending instances; back off failed instances instead of blocking
	// subsequent schedulable instances at the head of the queue.
	for _, app := range pendingInstances {
		// Determine replica capacity (default 1, max AppReplicaCapMax)
		rc := app.Value.Deploy.ReplicaCap
		app.Value.Deploy.ReplicaCap = max(1, min(inapi.AppReplicaCapMax, rc))

		sort.Slice(app.Value.Deploy.Replicas, func(i, j int) bool {
			return app.Value.Deploy.Replicas[i].Id < app.Value.Deploy.Replicas[j].Id
		})

		repLen := uint32(len(app.Value.Deploy.Replicas))
		for repId := repLen; repId < app.Value.Deploy.ReplicaCap; repId++ {
			newReplica := &inapi.AppDeployReplica{
				Id: repId,
			}
			app.Value.Deploy.Replicas = append(app.Value.Deploy.Replicas, newReplica)
		}

		scheduledAny := false
		// Schedule replicas
		for _, rep := range app.Value.Deploy.Replicas {
			if rep.HostId != "" {
				continue
			}
			srep := &scheduler.ScheduleAppReplica{
				RepId: uint64(rep.Id),
				Cpu:   app.Value.Deploy.CpuLimit,
				Mem:   app.Value.Deploy.MemoryLimit,
				Vol:   app.Value.Deploy.VolumeLimit,
			}

			repStage := app.Value.Deploy.StagesRoot().ReplicaStage(rep.Id)
			rev := app.Value.Deploy.Revision
			schedStage := repStage.Child(
				inapi.AppDeployStageNameSchedule,
				inapi.AppStageOwnerZonelet,
			)
			schedStage.SetRunning("")
			schedStage.Revision = rev

			hit, err := sched.ScheduleHost(srep, schedResources, nil)
			if err != nil {
				slog.Warn("scheduler failed",
					"instance_name", app.Value.InstanceName(),
					"sched-hosts", len(schedResources.Hosts),
					"err", err.Error())
				schedFailBackoff[app.Value.InstanceName()] = nowSec + schedFailBackoffSec
				schedStage.SetFailed(err.Error())
				schedStage.Revision = rev
				if ferr := gAppInstanceSet.Flush(app); ferr != nil {
					slog.Warn("scheduler failed stage flush error",
						"instance_name", app.Value.InstanceName(), "err", ferr.Error())
				}
				break
			}

			if hit == nil {
				slog.Warn("scheduler no host fit",
					"instance_name", app.Value.InstanceName())
				schedFailBackoff[app.Value.InstanceName()] = nowSec + schedFailBackoffSec
				schedStage.SetFailed("no host fit")
				schedStage.Revision = rev
				if ferr := gAppInstanceSet.Flush(app); ferr != nil {
					slog.Warn("scheduler failed stage flush error",
						"instance_name", app.Value.InstanceName(), "err", ferr.Error())
				}
				break
			}
			delete(schedFailBackoff, app.Value.InstanceName())
			scheduledAny = true

			schedStage.Child(inapi.AppDeployStageNameHostFit, inapi.AppStageOwnerZonelet).
				SetInstant("")
			schedStage.Child(inapi.AppDeployStageNameHostPrioritize, inapi.AppStageOwnerZonelet).
				SetInstant(
					hit.HostId)
			schedStage.SetSuccess(hit.HostId)

			kvHost := gHostSet.Load(hit.HostId)
			if kvHost == nil {
				break
			}
			host := kvHost.Value.(*inapi.Host)

			rep.HostId = hit.HostId

			// Allocate VPC IP for the instance
			if zoneNetMgr.IsReady() {
				if hostNet := zoneNetMgr.HostNetwork(hit.HostId); hostNet != nil {
					rep.VpcIpv4 = zoneNetMgr.AllocHostSubNetwork(config.Config.Zonelet.ZoneName,
						hit.HostId, app.Value.InstanceName(), rep.Id)
				}
			}
			repStage.Child(inapi.AppDeployStageNameIpamAlloc, inapi.AppStageOwnerZonelet).
				SetInstant(rep.VpcIpv4)

			rep.ServicePorts = []*inapi.AppDeployServicePort{}

			for _, sp := range app.Value.Spec.ServicePorts {
				if sp == nil || sp.Port < 1 || sp.Port >= 65536 {
					continue
				}

				hp := network.HostPortAlloc(host.Deploy.PortUsed, 0)
				if hp == 0 {
					slog.Warn("scheduler port alloc failed",
						"host_id", hit.HostId,
						"box_port", sp.Port)
					continue
				}
				host.Deploy.PortUsed = append(host.Deploy.PortUsed, hp)
				slices.Sort(host.Deploy.PortUsed)
				rep.ServicePorts = append(rep.ServicePorts, &inapi.AppDeployServicePort{
					Name:     sp.Name,
					Port:     sp.Port,
					HostPort: hp,
				})
			}
			repStage.Child(inapi.AppDeployStageNamePortAlloc, inapi.AppStageOwnerZonelet).
				SetInstant("")

			// The instance is now addressed to this host; delivery begins on
			// the host's next status poll.
			repStage.Child(inapi.AppDeployStageNameDeliver, inapi.AppStageOwnerZonelet).
				SetInstant(hit.HostId)

			// Stamp the zone-side stages with the current deploy revision.
			repStage.SetRevisionDeep(rev)

			if err := gAppInstanceSet.Flush(app); err != nil {
				slog.Warn("scheduler update instance fail",
					"instance_name", app.Value.InstanceName(),
					"err", err.Error())
				return err
			}

			slog.Info("scheduler assigned host",
				"instance_name", app.Value.InstanceName(),
				"replica_id", rep.Id,
				"host_id", hit.HostId)

			if host, ok := schedHosts[hit.HostId]; ok {
				host.CpuAlloc += app.Value.Deploy.CpuLimit
				host.MemAlloc += app.Value.Deploy.MemoryLimit
				host.Volumes[0].Alloc += app.Value.Deploy.VolumeLimit
			}

			if val := gHostOperateSet.Load(hit.HostId); val != nil {
				op := val.Value.(*inapi.HostOperate)
				op.CpuAlloc += app.Value.Deploy.CpuLimit
				op.MemAlloc += app.Value.Deploy.MemoryLimit
				op.StorageAlloc += app.Value.Deploy.VolumeLimit
			}

			// Persist host with updated port_used
			hostKey := inapi.NsHostInfo(config.Config.Zonelet.ZoneName, host.Id)
			if rs := data.Zonelet.NewWriter(hostKey, host).SetPrevVersion(
				kvHost.Meta.Version).Exec(); !rs.OK() {
				slog.Warn("scheduler update host port_used fail",
					"host_id", host.Id,
					"err", rs.ErrorMessage())
				return rs.Error()
			} else {
				gHostSet.Store(host.Id, rs.Item().Meta, host)
			}

			break
		}
		if scheduledAny {
			break
		}
	}

	return nil
}

// hostCpuUsedMc converts a host's reported CPU counters into millicores:
// CpuSys/CpuUser are cpu-ms over the hostlet's reporting window
// (inutil.Window1Min), while CpuTotal and Deploy.CpuLimit are millicores.
func hostCpuUsedMc(st *inapi.HostStatus) int64 {
	return (st.CpuSys + st.CpuUser) / inutil.Window1Min
}

// schedulerReconcileDeployRevision advances the deploy stage root to the
// current AppDeploy.Revision, clearing stale relayed (host-side/inagent)
// replica stages left from a prior revision. The deploy RPC bumps
// Deploy.Revision but intentionally leaves root.Revision behind as a sync
// barrier so clients can wait for a stage tree that reflects the new revision.
// No-op (and no kvgo write) when the root is already current.
func schedulerReconcileDeployRevision(app *appInstanceEntry) {
	if app == nil || app.Value == nil || app.Value.Deploy == nil {
		return
	}
	if !appDeployStagesReconcile(app.Value.Deploy) {
		return
	}
	if err := gAppInstanceSet.Flush(app); err != nil {
		slog.Warn("scheduler reconcile deploy revision flush failed",
			"instance_name", app.Value.InstanceName(),
			"err", err.Error())
	}
}

// schedulerBumpRevision increments AppDeploy.Revision for an app at most once
// per schedulerRefresh tick, recording that a resource-binding change
// occurred on an already-placed replica. Returns the (possibly new) revision.
func schedulerBumpRevision(app *appInstanceEntry, bumped map[string]bool) uint64 {
	if app == nil || app.Value == nil || app.Value.Deploy == nil {
		return 0
	}
	name := app.Value.InstanceName()
	if !bumped[name] {
		app.Value.Deploy.Revision += 1
		bumped[name] = true
	}
	return app.Value.Deploy.Revision
}
