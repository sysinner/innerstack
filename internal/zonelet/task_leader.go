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
	"time"

	"github.com/sysinner/innerstack/v2/internal/auth"
	"github.com/sysinner/innerstack/v2/internal/config"
	"github.com/sysinner/innerstack/v2/internal/data"
	"github.com/sysinner/innerstack/v2/internal/status"
	"github.com/sysinner/innerstack/v2/pkg/inapi"
)

// refresh zone-master leader ttl
func leaderRefresh() (forceRefresh bool, err error) {

	if config.Config.Zonelet.ZoneName == "" {
		return false, nil
	}

	var (
		zmLeaderKey = inapi.NsZoneletLeader(config.Config.Zonelet.ZoneName)
	)

	if status.IsZoneletLeader() {
		// Record local lease start BEFORE the write so local lease expiry never
		// outlives the KV server TTL even under clock skew or slow I/O.
		leaseStart := time.Now().UnixMilli()

		if rs := data.Zonelet.NewWriter(
			zmLeaderKey, config.Config.Hostlet.HostId).
			SetPrevChecksum(config.Config.Hostlet.HostId).
			SetTTL(status.ZoneletLeaderTTL).Exec(); rs.OK() {

			status.SetZoneletLeader(
				config.Config.Hostlet.HostId,
				rs.Item().Meta.Version,
				leaseStart,
			)

			slog.Debug("zonelet/leader refresh",
				"host_id", config.Config.Hostlet.HostId,
				"version", rs.Item().Meta.Version,
			)

		} else {
			// Step down immediately on renewal failure to prevent split-brain.
			status.ClearZoneletLeader()
			slog.Warn("zonelet/leader refresh failed, stepping down",
				"err", rs.ErrorMessage())
		}

		return false, nil
	}

	if rs := data.Zonelet.NewReader(zmLeaderKey).Exec(); rs.NotFound() {
		leaseStart := time.Now().UnixMilli()

		if rs2 := data.Zonelet.NewWriter(
			zmLeaderKey, config.Config.Hostlet.HostId).
			SetPrevChecksum(config.Config.Hostlet.HostId).
			SetTTL(status.ZoneletLeaderTTL).Exec(); rs2.OK() {

			status.SetZoneletLeader(
				config.Config.Hostlet.HostId,
				rs2.Item().Meta.Version,
				leaseStart,
			)
			forceRefresh = true

			slog.Info("zonelet/leader new",
				"host_id", config.Config.Hostlet.HostId,
				"version", rs2.Item().Meta.Version)

		} else {
			slog.Warn("zonelet/leader new fail",
				"host_id", config.Config.Hostlet.HostId,
				"err", rs2.ErrorMessage(),
			)
		}

	} else if rs.OK() && len(rs.Items) > 0 {

		hostId := rs.Item().StringValue()
		curLeader, curVer, _ := status.GetZoneletLeader()
		if inapi.ObjectIdValid.MatchString(hostId) &&
			(hostId != curLeader ||
				rs.Items[0].Meta.Version > curVer) {

			status.SetZoneletLeader(hostId, rs.Items[0].Meta.Version, int64(rs.Items[0].Meta.Updated))
			forceRefresh = true

			slog.Warn("zonelet leader refresh",
				"host_id", hostId,
				"version", rs.Items[0].Meta.Version,
				"expired", rs.Items[0].Meta.Expired)
		} else {
			status.SetZoneletLeader(curLeader, curVer, int64(rs.Items[0].Meta.Updated))
		}

	} else {
		slog.Warn("zonelet leader refresh fail",
			"err", rs.ErrorMessage())
	}

	if !forceRefresh {
		return false, nil
	}

	if err := auth.AuthMgr.RefreshAccessKeysFromDB(); err != nil {
		slog.Error("zonelet failed to load access keys from db", "error", err)
	}

	return forceRefresh, nil
}
