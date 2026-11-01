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

package inapi

// AppSpecConfigItem type constants
const (
	SpecFieldTypeUnspec = ""       // unspecified type
	SpecFieldTypeString = "string" // string type
	SpecFieldTypeSelect = "select" // select type

	SpecFieldTypeGroup      = "group"       // group type: a fixed set of child fields
	SpecFieldTypeArrayGroup = "array_group" // array group type: a group replicated 1~n times

	SpecFieldTypeText         = "text"          // text type
	SpecFieldTypeTextJSON     = "text_json"     // json text
	SpecFieldTypeTextTOML     = "text_toml"     // toml text
	SpecFieldTypeTextYAML     = "text_yaml"     // yaml text
	SpecFieldTypeTextINI      = "text_ini"      // ini text
	SpecFieldTypeTextJavaProp = "text_javaprop" // java properties
	SpecFieldTypeTextMarkdown = "text_markdown" // markdown text

	SpecFieldTypeAuthCert = "auth_cert" // auth certificate
)

// AppSpecConfigItem unique-scope constants (the `unique` field attribute).
const (
	SpecConfigUniqueArrayGroup = "array_group" // unique across instances of the enclosing array_group
	SpecConfigUniqueApp        = "app"         // unique across the whole app config, pooled by field name
)

const (
	// CPU resource limits in millicores
	CPUMin = 10     // ~ 0.01 cores
	CPUMax = 128000 // ~ 128 cores

	// Memory resource limits in bytes
	MemoryMin = 16 * 1024 * 1024         // 16 MiB
	MemoryMax = 512 * 1024 * 1024 * 1024 // 512 GiB

	// Volume size limits in bytes
	VolumeMin = 100 * 1024 * 1024              // 100 MiB
	VolumeMax = 10 * 1024 * 1024 * 1024 * 1024 // 10 TiB

	// AppReplicaCapMax is the maximum number of replicas per app instance.
	// ReplicaId ranges from 0 to AppReplicaCapMax-1 (0~127).
	AppReplicaCapMax uint32 = 128
)

// AppTaskScriptMaxLen bounds, in bytes, the script of an AppSpecTask. The
// raw script is checked at deploy time (zonelet and CLI); the rendered
// script is re-checked by the Go inagent, since template expansion can
// grow it past the raw bound.
const (
	AppTaskScriptMaxLen = 4 * 1024 // 4 KiB
)

// Health status action flags
const (
	HealthStatusActionActive uint32 = 1 << 1 // health status: active
	HealthStatusActionSetup  uint32 = 1 << 2 // health status: setup

	// Health failover timing configuration (in seconds)
	HealthFailoverActiveTimeDef   int32 = 7200  // default active time: 2 hours
	HealthFailoverActiveTimeMin   int32 = 300   // minimum active time: 5 minutes
	HealthFailoverScheduleTimeMin int32 = 36000 // minimum schedule time: 10 hours

	HealthFailoverMsgSent uint32 = 1 << 16 // failover message sent flag
)

// Scope constants for authorization checks
const (
	AuthScope_Zone_Read  = "zone:ro"
	AuthScope_Zone_Write = "zone:rw"

	AuthScope_Host_Read  = "host:ro"
	AuthScope_Host_Write = "host:rw"

	AuthScope_App_Read  = "app:ro"
	AuthScope_App_Write = "app:rw"

	AuthScope_GatewayIngress_Read  = "ingress:ro"
	AuthScope_GatewayIngress_Write = "ingress:rw"

	AuthScope_GatewayIngressDeploy_Read = "ingress-deploy:ro"

	AuthScope_Package_Read  = "pkg:ro"
	AuthScope_Package_Write = "pkg:rw"

	// AuthScope_Audit_Read is the only audit scope (records are append-only).
	AuthScope_Audit_Read = "audit:ro"

	AuthScope_Wildcard = "*"
)

// Audit query limits; AuditScanLimit bounds one AuditList scan (kvgo has no
// secondary index).
const (
	AuditPageSizeDefault = 100
	AuditPageSizeMax     = 1000
	AuditScanLimit       = 10000
)

// AuditRecord.Status values: the outcome of the audited RPC attempt.
const (
	AuditStatusOK              = "ok"              // handler succeeded
	AuditStatusDenied          = "denied"          // scope check rejected the call
	AuditStatusError           = "error"           // handler returned an error
	AuditStatusUnauthenticated = "unauthenticated" // credential validation failed
)

// AuditRecord.ActorType values.
const (
	AuditActorUser      = "User"      // human access key
	AuditActorApp       = "App"       // machine/service access key
	AuditActorHost      = "Host"      // host-scoped access key (hostlet)
	AuditActorSystem    = "System"    // platform-internal action
	AuditActorAnonymous = "Anonymous" // unparseable or missing credential
)

// User.state values; disabling a user revokes all of its access keys.
const (
	UserStateActive   = "active"
	UserStateDisabled = "disabled"
)

// Built-in alert rule ids and Alert.state values, shared by the zonelet
// evaluation loop, the persisted Alert records and the CLI.
const (
	// AlertRuleHostDown fires when a registered host's last status report is
	// older than the freshness threshold.
	AlertRuleHostDown = "host_down"
	// AlertRuleDiskFull fires when a host's free disk ratio stays below the
	// configured threshold for consecutive evaluations.
	AlertRuleDiskFull = "disk_full"
	// AlertRuleReplicaCrashloop fires when a replica's container restarts
	// too often within the crashloop window.
	AlertRuleReplicaCrashloop = "replica_crashloop"

	AlertStateFiring   = "firing"
	AlertStateResolved = "resolved"
)

// AlertList paging limits; AlertScanLimit bounds one AlertList scan (kvgo has
// no secondary index).
const (
	AlertPageSizeDefault = 100
	AlertPageSizeMax     = 1000
	AlertScanLimit       = 4096
)

// HostMetrics paging limits and the monstore block-scan bound, sharing the
// alert-query convention.
const (
	HostMetricsMaxPointsDefault = 1000
	HostMetricsMaxPointsMax     = 10000
	MonBlockScanLimit           = 4096
)

// AppLogs tail defaults; the hostlet applies the default and the max.
const (
	AppLogsTailDefault = 200
	AppLogsTailMax     = 5000
)

// AccessKey management list limits.
const (
	AccessKeyPageSizeDefault = 100
	AccessKeyPageSizeMax     = 1000

	UserPageSizeDefault = 100
	UserPageSizeMax     = 1000
)

const (
	// User action command
	OpActionStart   = "start"   // user action: start
	OpActionStop    = "stop"    // user action: stop
	OpActionDestroy = "destroy" // user action: destroy
	// OpActionRestart recreates the container without recording a separate
	// state: the zonelet bumps Deploy.Revision and normalizes the action to
	// start, and the hostlet rebuilds the container on revision change.
	OpActionRestart = "restart" // user action: restart
	// OpActionDelete soft-deletes an app instance: the zonelet marks the
	// instance Deploy.Action=delete and applies AppInstanceSoftDeleteTTL, and
	// the hostlet tears the container down and archives its data dir. The
	// instance stays readable but read-only until the TTL physically removes
	// it. It is intentionally not a state-machine workflow action; the
	// hostlet handles it in a dedicated branch of containerControlRefresh.
	OpActionDelete = "delete" // user action: soft delete
)

const (
	// AppInstanceSoftDeleteTTL is the kvgo key TTL, in milliseconds, applied
	// to an app instance when it is soft-deleted (Deploy.Action == delete).
	// After it elapses the instance key is physically removed from the store.
	AppInstanceSoftDeleteTTL int64 = 7 * 24 * 3600 * 1000 // 7 days
)

// Restart-policy names passed to the container driver. The hostlet flips a
// quarantined orphan container's policy to OpRestartPolicyNo so a stopped
// orphan is not resurrected by a Docker daemon restart; the normal lifecycle
// (and orphan recovery) use OpRestartPolicyAlways.
const (
	OpRestartPolicyAlways = "always"
	OpRestartPolicyNo     = "no"
)

const (
	// OrphanContainerGracePeriod is the time, in seconds, a locally-present
	// container may remain continuously absent from the zonelet's desired app
	// list before the hostlet removes it and archives its data directory. The
	// container is stopped (quarantined) on first detection and only removed
	// after this period elapses without the leader resuming delivery. The long
	// window is the ultimate backstop against a transiently-stale zonelet
	// response: data is never deleted until a sustained absence is confirmed.
	OrphanContainerGracePeriod int64 = 1 * 24 * 3600 // 1 days

	// OrphanSyncStaleLimit bounds, in seconds, how stale the hostlet's last
	// successful HostStatusUpdate may be before orphan detection is suspended.
	// If the zonelet has not answered successfully within this window, the
	// desired app list is treated as unknown and no container is quarantined or
	// removed. This satisfies the distributed-safety requirement that a failed
	// or stale zonelet response must not trigger local hostlet reaping.
	OrphanSyncStaleLimit int64 = 60 // seconds
)

// AppReplicaState represents the actual runtime state of a replica
// These are stable states that a replica can be in
const (
	// Empty state
	OpStateEmpty = "" // empty state

	// Lifecycle states
	OpStateStarting   = "starting"   // replica state: starting
	OpStateRunning    = "running"    // replica state: running
	OpStateStopping   = "stopping"   // replica state: stopping
	OpStateStopped    = "stopped"    // replica state: stopped
	OpStateDestroying = "destroying" // replica state: destroying
	OpStateDestroyed  = "destroyed"  // replica state: destroyed

	// Error state
	OpStateFailed = "failed" // replica state: failed
)

// AppReplicaEvent represents user actions or transition results
// These trigger state transitions in the state machine
const (
	// Transition result events
	OpEventSuccess = "success" // transition result: success
	OpEventFail    = "fail"    // transition result: fail
)

// AppDeployStage state constants. These are the values of
// AppDeployStage.state.
const (
	AppStageStatePending = "pending" // stage not yet started
	AppStageStateRunning = "running" // stage in progress
	AppStageStateSuccess = "success" // stage completed successfully
	AppStageStateFailed  = "failed"  // stage failed
)

// AppDeployStage owner constants. These identify the component responsible
// for executing a stage.
const (
	AppStageOwnerZonelet = "zonelet" // stage owned by the zone leader
	AppStageOwnerHostlet = "hostlet" // stage owned by the hostlet
	AppStageOwnerInagent = "inagent" // stage owned by the in-agent (in-container)
)

// AppDeployStage name constants. Each name is the unique identifier of a
// stage within its parent. The root stage (AppDeployStageNameDeploy) holds
// instance-level children and one AppDeployStageNameReplica node per
// replica (keyed by attrs "rep_id"); the replica node in turn holds the
// per-replica chain below.
const (
	// root + instance-level stages (owner: zonelet)
	AppDeployStageNameDeploy          = "deploy"           // root deploy lifecycle
	AppDeployStageNameReqValidate     = "req_validate"     // deploy request validation
	AppDeployStageNameInstancePersist = "instance_persist" // AppInstance written to kvgo

	// per-replica node (attrs "rep_id" = replica id)
	AppDeployStageNameReplica = "replica"

	// per-replica zone-side stages (owner: zonelet)
	AppDeployStageNameSchedule       = "schedule"        // host placement
	AppDeployStageNameHostFit        = "host_fit"        // filter fitting hosts
	AppDeployStageNameHostPrioritize = "host_prioritize" // rank and pick host
	AppDeployStageNameIpamAlloc      = "ipam_alloc"      // VPC IP allocation
	AppDeployStageNamePortAlloc      = "port_alloc"      // host port allocation
	AppDeployStageNameDeliver        = "deliver"         // instance delivered to host

	// per-replica host-side stages (owner: hostlet)
	AppDeployStageNameHostRecv         = "host_recv"         // hostlet received assignment
	AppDeployStageNameImagePull        = "image_pull"        // container image pull
	AppDeployStageNamePkgDownload      = "pkg_download"      // package download
	AppDeployStageNameProvision        = "provision"         // write innerstack files
	AppDeployStageNameContainerCreate  = "container_create"  // container create
	AppDeployStageNameContainerStart   = "container_start"   // container start
	AppDeployStageNameContainerRunning = "container_running" // container reached running
	AppDeployStageNameContainerStop    = "container_stop"    // container stop
	AppDeployStageNameContainerDestroy = "container_destroy" // container destroy

	// per-replica in-agent stages (owner: inagent), reported via hostlet API
	AppDeployStageNameInagentBoot = "inagent_boot" // inagent daemon started
	AppDeployStageNameSpecLoad    = "spec_load"    // app_replica.json loaded
	AppDeployStageNameTaskRun     = "task_run"     // OnStartup tasks aggregate
)

// AppDeployStageHostSideNames is the set of host-side stage names reported
// by the hostlet. The zone leader uses it to prune stale host-side children
// when merging an incoming HostReplicaStageReport.
var AppDeployStageHostSideNames = map[string]struct{}{
	AppDeployStageNameHostRecv:         {},
	AppDeployStageNameImagePull:        {},
	AppDeployStageNamePkgDownload:      {},
	AppDeployStageNameProvision:        {},
	AppDeployStageNameContainerCreate:  {},
	AppDeployStageNameContainerStart:   {},
	AppDeployStageNameContainerRunning: {},
	AppDeployStageNameContainerStop:    {},
	AppDeployStageNameContainerDestroy: {},
}

// AppDeployStageInagentNames is the set of in-agent stage names reported by
// the inagent via the hostlet local API.
var AppDeployStageInagentNames = map[string]struct{}{
	AppDeployStageNameInagentBoot: {},
	AppDeployStageNameSpecLoad:    {},
	AppDeployStageNameTaskRun:     {},
}

// AppDeployStageRelayedNames is the union of host-side and in-agent stage
// names — i.e. all stages relayed upward by the hostlet (non-zonelet). The
// zone leader prunes these when merging an incoming report so stale relayed
// children are replaced rather than accumulated.
var AppDeployStageRelayedNames = func() map[string]struct{} {
	m := make(map[string]struct{}, len(AppDeployStageHostSideNames)+len(AppDeployStageInagentNames))
	for k, v := range AppDeployStageHostSideNames {
		m[k] = v
	}
	for k, v := range AppDeployStageInagentNames {
		m[k] = v
	}
	return m
}()

// AppDeployStageReplicaAttrRepId is the attrs key holding the replica id on
// an AppDeployStageNameReplica node.
const AppDeployStageReplicaAttrRepId = "rep_id"

// PackageFileState constants for package file upload tracking
const (
	PackageFileStateUnspec    = ""          // unspecified state
	PackageFileStateUploading = "uploading" // upload in progress
	PackageFileStateComplete  = "complete"  // upload completed
	PackageFileStateFailed    = "failed"    // upload failed
)

const (
	Zonelet_MaxHosts     = 252
	Zonelet_MaxInstances = 252 * 252
)

// Host port allocation range constants.
// Ports in [HostPortMin, HostPortMax] are auto-allocated for container
// host port mapping when a replica binds to a host.
const (
	HostPortMin   uint32 = 20000 // start of host port allocation range
	HostPortMax   uint32 = 30000 // end of host port allocation range (inclusive)
	HostPortRange        = HostPortMax - HostPortMin + 1
	HostPortLimit        = int(HostPortRange) // max number of allocatable ports
)

// VPC IP allocation range constants.
// Octet values in [VpcAllocMin, VpcAllocMax] are allocatable; values
// outside this range are reserved for system use (network, gateway,
// broadcast, future extensions).
const (
	VpcAllocMin uint8 = 3   // first allocatable octet value
	VpcAllocMax uint8 = 252 // last allocatable octet value

	// VpcAllocCap is the number of allocatable addresses per octet slot.
	VpcAllocCap = int(VpcAllocMax) - int(VpcAllocMin) + 1 // 250
)

// GatewayIngress route type constants.
// Each type determines how the gateway resolves route targets into backend
// addresses. The target format varies by type:
//
//   - instance : Name:Port           (gateway resolves the instance name to its
//     runtime address automatically, e.g. "my-app:8080")
//   - upstream : IPv4:Port           (static custom upstream, e.g. "10.0.1.5:80")
//   - redirect : http(s)://host/path (HTTP redirect, e.g. "https://example.com/path")
const (
	GatewayIngressType_Instance = "instance" // route to an app instance by AppInstance.Name:Port

	GatewayIngressType_Upstream = "upstream" // route to a static upstream by IPv4:Port

	GatewayIngressType_Redirect = "redirect" // redirect to an external URL (http/https)
)

// GatewayIngress action constants
const (
	GatewayIngressActionEnable  = "enable"  // ingress action: enable (default)
	GatewayIngressActionDisable = "disable" // ingress action: disable

	// GatewayIngressActionDelete physically removes the ingress record from
	// the store. It is accepted only for a record that has stayed in disable
	// state with no further operation for at least
	// GatewayIngressDeleteDelaySeconds, so the gateway has long stopped
	// serving the domain by the time the record goes away.
	GatewayIngressActionDelete = "delete" // ingress action: delete the record
)

const (
	// GatewayIngressDeleteDelaySeconds is the minimum time, in seconds,
	// between the last operation on an ingress record (Meta.Updated) and a
	// physical delete via GatewayIngressActionDelete.
	GatewayIngressDeleteDelaySeconds int64 = 10 * 24 * 3600 // 10 days
)
