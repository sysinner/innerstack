package status

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sysinner/innerstack/v2/internal/config"
)

var (
	leaderMu             sync.RWMutex
	ZoneletLeader        string
	ZoneletLeaderTTL     int64 = 12000 // milliseconds
	ZoneletLeaderUpdated int64
	ZoneletLeaderVersion uint64
)

var (
	Zonelet_HostStatusSet sync.Map

	Zonelet_ForceRefresh atomic.Bool
)

func SetZoneletLeader(hostId string, version uint64, updatedMs int64) {
	leaderMu.Lock()
	ZoneletLeader = hostId
	ZoneletLeaderVersion = version
	ZoneletLeaderUpdated = updatedMs
	leaderMu.Unlock()
}

func ClearZoneletLeader() {
	leaderMu.Lock()
	ZoneletLeader = ""
	ZoneletLeaderUpdated = 0
	leaderMu.Unlock()
}

func GetZoneletLeader() (hostId string, version uint64, updatedMs int64) {
	leaderMu.RLock()
	hostId = ZoneletLeader
	version = ZoneletLeaderVersion
	updatedMs = ZoneletLeaderUpdated
	leaderMu.RUnlock()
	return
}

func IsZonelet() bool {
	if config.Config.Zonelet.ZoneName == "" {
		return false
	}
	for _, v := range config.Config.Server.ZoneHosts {
		if strings.HasPrefix(v, config.Config.Hostlet.LanAddr+":") {
			return true
		}
	}
	return false
}

func IsZoneletLeader() bool {
	tn := time.Now().UnixMilli()
	leaderMu.RLock()
	ok := ZoneletLeader == config.Config.Hostlet.HostId &&
		(ZoneletLeaderUpdated+ZoneletLeaderTTL) > tn
	leaderMu.RUnlock()
	return ok
}
