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

package signals

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
)

var (
	mu sync.Mutex

	wg sync.WaitGroup

	done atomic.Bool

	doneOnce sync.Once
	doneCh   = make(chan struct{})

	shutdowns = []func(){}
)

func Go(start, shutdown func()) {

	mu.Lock()
	defer mu.Unlock()

	if (start == nil && shutdown == nil) || done.Load() {
		return
	}

	if shutdown != nil {
		shutdowns = append(shutdowns, shutdown)
	}

	if start == nil {
		return
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		start()
	}()
}

func Done() <-chan struct{} {
	return doneCh
}

func Quit() bool {
	return done.Load()
}

func Wait() {
	quit := make(chan os.Signal, 2)

	signal.Notify(quit,
		syscall.SIGHUP,
		syscall.SIGINT,
		syscall.SIGTERM,
		syscall.SIGQUIT)
	sg := <-quit
	slog.Warn(fmt.Sprintf("Signal %s ...", sg.String()))

	mu.Lock()
	done.Store(true)
	doneOnce.Do(func() {
		close(doneCh)
	})
	fns := append([]func(){}, shutdowns...)
	mu.Unlock()

	for _, shutdown := range fns {
		shutdown()
	}

	wg.Wait()

	slog.Warn(fmt.Sprintf("Signal %s ... Done", sg.String()))
}
