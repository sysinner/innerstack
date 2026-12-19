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

package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/sysinner/innerstack/v2/internal/audit"
	"github.com/sysinner/innerstack/v2/internal/auth"
	"github.com/sysinner/innerstack/v2/internal/config"
	"github.com/sysinner/innerstack/v2/internal/data"
	"github.com/sysinner/innerstack/v2/internal/hostlet"
	"github.com/sysinner/innerstack/v2/internal/metrics"
	"github.com/sysinner/innerstack/v2/internal/metricspage"
	"github.com/sysinner/innerstack/v2/internal/server"
	"github.com/sysinner/innerstack/v2/internal/zonelet"
	"github.com/sysinner/innerstack/v2/pkg/inapi"
	"github.com/sysinner/innerstack/v2/pkg/inlog"
	"github.com/sysinner/innerstack/v2/pkg/signals"
)

var (
	version = "dev"
)

func main() {

	if len(os.Args) >= 2 && strings.Contains(os.Args[1], "version") {
		fmt.Println(version)
		return
	}

	inlog.Setup()

	if err := config.Setup(version); err != nil {
		log.Fatalf("config init error %s", err.Error())
	}

	if err := auth.Setup(); err != nil {
		log.Fatalf("auth/setup init error %s", err.Error())
	}

	if err := data.Setup(); err != nil {
		log.Fatalf("data init error %s", err.Error())
	}
	defer data.Close()

	if err := audit.Setup(data.Zonelet, config.Config.Audit); err != nil {
		log.Fatalf("audit setup error %s", err.Error())
	}
	// Deferred LIFO order after signals.Wait() drains all loops:
	// 1. audit.Close() flushes remaining records while DB is still open
	// 2. data.Close() closes kvgo databases cleanly last
	defer audit.Close()

	if err := server.Setup(); err != nil {
		log.Fatalf("server setup error %s", err.Error())
	}

	if err := server.RegisterServer(func(s *server.RpcServer) {
		inapi.RegisterHostInternalServiceServer(s, hostlet.NewInternalServer())
		inapi.RegisterZoneServiceServer(s, zonelet.NewServer())
		inapi.RegisterZoneInternalServiceServer(s, zonelet.NewInternalServer())
	}); err != nil {
		log.Fatalf("server start error %s", err.Error())
	}

	if config.Config.Server.PublicApiEnabled {
		zonelet.RegisterPublicRoutes(server.HttpRouter().Group("/in/api/v2/public"))
	}

	// Hostlet local API (inagent stage-progress reporting), served on the
	// shared HTTP server (ServerConfig.HttpPort).
	hostlet.RegisterHostletRoutes(server.HttpRouter().Group("/in/api/v2/hostlet"))

	// Optional /metrics Prometheus export (default
	// off): nothing is wired unless [metrics] is explicitly enabled - no
	// routes, no sections, no runtime refresh goroutine, no gRPC metrics
	// interceptor (server.Setup applies the same switch to the chain).
	if config.Config.Metrics.On() {
		metricspage.Setup(true, config.Config.Metrics.TokenV())
		metrics.RegisterProcessSection()
		hostlet.RegisterMetricsExport()
		zonelet.RegisterMetricsExport()
		metricspage.RegisterRoutes(server.HttpRouter())

		signals.Go(metrics.RuntimeRefreshLoop, nil)
	}

	// Stop gRPC/HTTP server on shutdown signal; audit.Close and data.Close run
	// via defer only after signals.Wait() confirms all workers have exited.
	signals.Go(server.Run, func() {
		server.Close()
	})

	if err := hostlet.TryRun(); err != nil {
		log.Fatalf("hostlet start error %s", err.Error())
	}
	signals.Go(hostlet.Run, nil)

	signals.Go(zonelet.Run, nil)

	signals.Wait()
}
