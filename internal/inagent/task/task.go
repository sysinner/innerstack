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

package task

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sysinner/innerstack/v2/internal/config"
	"github.com/sysinner/innerstack/v2/internal/hostlet/hostapi"
	"github.com/sysinner/innerstack/v2/pkg/inapi"
	"github.com/sysinner/innerstack/v2/pkg/inconf"
)

const minRetryIntervalSeconds int64 = 10

var (
	appReplicaInstance *inapi.AppReplicaInstance
	execStatuses       = map[string]*executorStatus{}
	cmdMu              sync.Mutex
)

func dependAllow(task *inapi.AppSpecTask) bool {
	for _, name := range task.DependsOn {
		es, ok := execStatuses[name]
		if !ok || es.shared().DoneUpdated < es.ExecWindow {
			return false
		}
	}
	return true
}

func Kill() error {
	if appReplicaInstance == nil || len(appReplicaInstance.App.Spec.Tasks) == 0 {
		return nil
	}

	params := inconf.VarParams(appReplicaInstance)

	for _, task := range appReplicaInstance.App.Spec.Tasks {

		if es, ok := execStatuses[task.Name]; ok {
			killAndWaitReap(es, task.Name)
		}
	}

	for _, task := range appReplicaInstance.App.Spec.Tasks {

		if !task.GetOnShutdown() {
			continue
		}

		if err := taskSyncAction(task, params); err != nil {
			slog.Info(fmt.Sprintf("task [%s] kill failed, err %s", task.Name, err.Error()))
		} else {
			slog.Info(fmt.Sprintf("task [%s] kill ok", task.Name))
		}
	}

	return nil
}

func Run(app *inapi.AppReplicaInstance) error {

	if len(app.App.Spec.Tasks) == 0 {
		return nil
	}

	appReplicaInstance = app

	var (
		params map[string]string

		tn = time.Now().Unix()
	)

	for _, task := range app.App.Spec.Tasks {

		if task.GetOnShutdown() {
			continue
		}

		es, ok := execStatuses[task.Name]
		if !ok {
			es = &executorStatus{
				Updated: time.Now().Unix(),
			}
			if task.GetOnStartup() ||
				task.GetIntervalSeconds() > 0 {
				es.ExecWindow = tn
			}
			execStatuses[task.Name] = es
		}

		// Snapshot of the Wait-goroutine-shared fields (see types.go);
		// ExecWindow is engine-only and read live.
		st := es.shared()

		switch {
		case task.GetOnStartup():

			if es.ExecWindow > 0 &&
				st.DoneUpdated == 0 &&
				st.FailUpdated >= es.ExecWindow {
				// fail and retry
				es.ExecWindow = max(es.ExecWindow+minRetryIntervalSeconds, tn)
			}

		case task.GetIntervalSeconds() > 0:
			lastUpdated := max(st.DoneUpdated, st.FailUpdated)
			if lastUpdated+task.GetIntervalSeconds() <= tn {
				es.ExecWindow = max(es.ExecWindow+minRetryIntervalSeconds, tn)
			}

		case task.Cron != "":
			lastUpdated := max(st.DoneUpdated, st.FailUpdated)
			if es.ExecWindow == 0 || es.ExecWindow <= lastUpdated {
				if sched, err := CronParse(task.Cron); err == nil {
					t := sched.Next(time.Now())
					es.ExecWindow = max(t.Unix(), lastUpdated)
				} else {
					slog.Warn(fmt.Sprintf("task [%s] parse faild, err %s", task.Name, err.Error()))
				}
			}

		default:
			continue
		}

		if es.ExecWindow == 0 || es.ExecWindow > tn {
			continue
		}

		if st.DoneUpdated >= es.ExecWindow {
			continue
		}

		if !dependAllow(task) {
			continue
		}

		if params == nil {
			params = inconf.VarParams(app)
		}

		if err := taskAsyncAction(task, es, st, params); err != nil {
			cmdMu.Lock()
			es.DoneUpdated = 0
			es.FailUpdated = max(time.Now().Unix(), es.ExecWindow)
			cmdMu.Unlock()
			slog.Info(fmt.Sprintf("task [%s] stats, msg %s", task.Name, err.Error()))
		}

		time.Sleep(10e6)
	}

	return nil
}

// OnStartupAggregate reports the aggregate state of OnStartup tasks for
// stage reporting. Returns one of inapi.AppStageState* (success/running/
// failed) and a short summary message. With no OnStartup tasks the result
// is success (nothing to run).
func OnStartupAggregate(app *inapi.AppReplicaInstance) (string, string) {
	if app == nil || app.App == nil || app.App.Spec == nil {
		return inapi.AppStageStateSuccess, ""
	}
	var (
		pending, running, failed int
		failedName               string
		names                    []string
	)
	for _, t := range app.App.Spec.Tasks {
		if t == nil || !t.GetOnStartup() {
			continue
		}
		names = append(names, t.Name)
		es, ok := execStatuses[t.Name]
		if !ok {
			pending++
			continue
		}
		st := es.shared()
		switch {
		case st.FailUpdated > 0 && st.DoneUpdated < st.FailUpdated:
			failed++
			if failedName == "" {
				failedName = t.Name
			}
		case st.DoneUpdated > 0:
			// succeeded
		case st.State == execRunning:
			running++
		default:
			pending++
		}
	}
	if len(names) == 0 {
		return inapi.AppStageStateSuccess, ""
	}
	switch {
	case failed > 0:
		return inapi.AppStageStateFailed, fmt.Sprintf("%d/%d tasks failed (first: %s)",
			failed, len(names), failedName)
	case running > 0 || pending > 0:
		return inapi.AppStageStateRunning, fmt.Sprintf(
			"%d/%d tasks running",
			len(names)-pending,
			len(names),
		)
	default:
		return inapi.AppStageStateSuccess, fmt.Sprintf("%d/%d tasks done", len(names), len(names))
	}
}

func taskSyncAction(
	task *inapi.AppSpecTask,
	dms map[string]string,
) error {

	script := strings.TrimSpace(task.Script)
	if script == "" {
		return nil
	}

	//
	script = inconf.RenderWithExpand(script, dms)

	// The rendered script can grow past the spec bound via template
	// expansion; reject it instead of running the oversized payload.
	if err := inapi.ValidateTaskScript(script); err != nil {
		return err
	}

	// setup bounded thread-safe stdout/stderr capture
	outBuf := newOutputBuffer(maxTaskOutputBytes)

	cmd := newTaskShellCmd(task, "set -e\n"+script+"\nexit\n", outBuf)

	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	trackChildPid(pid)

	// waitDone carries the final ProcessState from the Wait goroutine, so
	// the select below never reads cmd.ProcessState while Wait writes it.
	waitDone := make(chan *os.ProcessState, 1)
	go func() {
		cmd.Wait()
		waitDone <- cmd.ProcessState
	}()

	select {
	case ps := <-waitDone:
		reaped, hasReaped := finishChildPid(pid)
		ok := (ps != nil && ps.Success()) || (ps == nil && hasReaped && reaped.Exited() && reaped.ExitStatus() == 0)
		if ok {
			slog.Info(fmt.Sprintf("task [%s] success", task.Name))
		} else {
			slog.Error(fmt.Sprintf("task [%s] failed, err %s", task.Name, outBuf.String()))
		}

	case <-time.After(5 * time.Second):
		slog.Warn(fmt.Sprintf("task [%s] ttl", task.Name))
		killProcessGroup(cmd)

		// Ensure the child is reaped by waiting for the Wait goroutine
		select {
		case <-waitDone:
		case <-time.After(3 * time.Second):
			slog.Warn(fmt.Sprintf("task [%s] wait timeout", task.Name))
		}
		finishChildPid(pid)
	}

	return nil
}

func taskAsyncAction(
	task *inapi.AppSpecTask,
	es *executorStatus,
	st sharedStatus,
	dms map[string]string,
) error {

	tn := time.Now().Unix()

	//
	if st.Busy {

		if st.Updated+60 < tn {
			duration := time.Duration(tn-es.ExecWindow) * time.Second
			slog.Info(fmt.Sprintf("task [%s] running, duration %s", task.Name, duration))
			cmdMu.Lock()
			es.Updated = tn
			cmdMu.Unlock()
		}

		return nil
	}

	// TODO: Interval-based and cron-based scheduling with retry logic
	// This section is reserved for future implementation of:
	// - interval_seconds trigger
	// - cron trigger
	// - max_attempts and retry_backoff_seconds

	//
	script := strings.TrimSpace(task.Script)
	if len(script) == 0 {
		return nil
	}

	//
	cmdMu.Lock()
	es.State = execRunning
	es.Updated = tn
	cmdMu.Unlock()

	//
	script = inconf.RenderWithExpand(script, dms)

	slog.Info("inagent/exec run",
		"name", task.Name,
		"user", task.RunUser,
		"script", script)

	//
	if err := taskCmd(task, es, script); err != nil {
		slog.Error(fmt.Sprintf("task [%s] CMD, err %s", task.Name, err.Error()))
		return err
	}

	return nil
}

// newTaskShellCmd assembles the `sh` child for a task: script on stdin (as
// a reader, so exec itself owns the pipe and its copy goroutine -- the
// engine can never block on a full pipe), joined stdout/stderr capture into
// out, working-directory default and run-user credentials. It does not
// start the process.
func newTaskShellCmd(task *inapi.AppSpecTask, stdin string, out *outputBuffer) *exec.Cmd {
	cmd := exec.Command("sh")
	cmd.Stdin = strings.NewReader(stdin)

	// setup stdout/stderr capture
	cmd.Stdout = out
	cmd.Stderr = out

	// Set working directory, default to HomeDir(/home/action)
	if task.WorkingDir == "" {
		task.WorkingDir = hostapi.HomeDir
	}
	cmd.Dir = task.WorkingDir

	// Set user credentials: only support "root" and "action" (default)
	// - root: uid=0, gid=0
	// - action (default): uid=2048, gid=2048 (/home/action)
	uid := config.DefaultUserID
	gid := config.DefaultGroupID
	if task.RunUser == "root" {
		uid = 0
		gid = 0
	} else if task.RunUser != "" && task.RunUser != "action" {
		slog.Warn(
			fmt.Sprintf(
				"task [%s] user invalid (%s), using default 'action'",
				task.Name,
				task.RunUser,
			),
		)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
		Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		},
	}

	return cmd
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if pid := cmd.Process.Pid; pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = cmd.Process.Kill()
}

// killAndWaitReap kills the executor's live process group and waits for its Wait
// goroutine to reap the child and clear the handle, bounded at 3 seconds.
func killAndWaitReap(es *executorStatus, taskName string) {
	// The handle is stable once read under cmdMu; act on it outside the
	// lock so the Wait goroutine is never blocked.
	cmd := es.activeCmd()
	if cmd == nil || cmd.Process == nil {
		return
	}
	killProcessGroup(cmd)
	slog.Info(fmt.Sprintf("task [%s] kill", taskName))
	deadline := time.Now().Add(3 * time.Second)
	for es.activeCmd() != nil && time.Now().Before(deadline) {
		time.Sleep(10e6)
	}
}

func taskCmd(task *inapi.AppSpecTask, es *executorStatus, script string) error {

	// Re-check the rendered script against the global bound: template
	// expansion can grow a spec-valid script past the limit.
	if err := inapi.ValidateTaskScript(script); err != nil {
		return err
	}

	// A live previous process is killed and reaped before relaunching.
	killAndWaitReap(es, task.Name)

	// Per-command bounded, mutex-guarded output buffer avoids races across
	// relaunches and prevents OOM on chatty long-running tasks.
	outBuf := newOutputBuffer(maxTaskOutputBytes)

	cmd := newTaskShellCmd(task,
		"set -e\nset -o pipefail\n"+script+"\nexit\n", outBuf)

	execStarted := time.Now()

	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid

	// Publish the handle only after a successful Start: a failed setup
	// leaves the executor without a live process, nothing to clear.
	cmdMu.Lock()
	es.Cmd = cmd
	trackedPids[pid] = struct{}{}
	cmdMu.Unlock()

	// Capture the launch window here: reading es.ExecWindow from the Wait
	// goroutine below would race with the engine loop bumping it.
	execWindow := es.ExecWindow

	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error(fmt.Sprintf("task [%s] wait goroutine panic: %v", task.Name, r))
				cmdMu.Lock()
				delete(trackedPids, pid)
				delete(reapedStatus, pid)
				if es.Cmd == cmd {
					es.Cmd = nil
				}
				cmdMu.Unlock()
			}
		}()

		waitErr := cmd.Wait()

		// Mutate the shared fields under cmdMu; format and log outside the
		// lock so a chatty task cannot hold up the engine tick.
		var (
			recorded bool
			success  bool
			output   string
			failMsg  string
		)

		cmdMu.Lock()
		reaped, hasReaped := reapedStatus[pid]
		delete(trackedPids, pid)
		delete(reapedStatus, pid)

		if es.Cmd != cmd {
			cmdMu.Unlock()
			return
		}

		output = strings.TrimSpace(outBuf.String())
		es.State = execExited

		var procDesc string
		switch {
		case cmd.ProcessState != nil:
			success = cmd.ProcessState.Success()
			procDesc = cmd.ProcessState.String()
		case hasReaped:
			success = reaped.Exited() && reaped.ExitStatus() == 0
			if reaped.Signaled() {
				procDesc = fmt.Sprintf("signal: %s", reaped.Signal())
			} else {
				procDesc = fmt.Sprintf("exit status %d", reaped.ExitStatus())
			}
		default:
			success = false
			if waitErr != nil {
				procDesc = waitErr.Error()
			} else {
				procDesc = "unknown exit state"
			}
		}

		if success {
			es.DoneUpdated = max(time.Now().Unix(), execWindow)
			es.FailUpdated = 0
		} else {
			if output != "" {
				failMsg = fmt.Sprintf("process error %s, output: %s",
					procDesc, output)
			} else {
				failMsg = "process error " + procDesc
			}
			es.Output = output
			es.FailMessage = failMsg
			es.DoneUpdated = 0
			es.FailUpdated = max(time.Now().Unix(), execWindow)
		}
		es.Cmd = nil
		es.Updated = time.Now().Unix()
		recorded = true

		cmdMu.Unlock()

		if !recorded {
			return
		}

		if success {
			slog.Info(fmt.Sprintf("task [%s] success, duration %v",
				task.Name, time.Since(execStarted)))
		} else {
			slog.Error(
				fmt.Sprintf("task [%s] failed, duration %v, err %s, output %s, script %s",
					task.Name, time.Since(execStarted), failMsg, output, script),
			)
		}
	}()

	return nil
}

const maxTaskOutputBytes = 64 << 10

// outputBuffer captures up to maxBytes of trailing task output safely across
// goroutines.
type outputBuffer struct {
	mu       sync.Mutex
	maxBytes int
	buf      []byte
}

func newOutputBuffer(maxBytes int) *outputBuffer {
	return &outputBuffer{
		maxBytes: maxBytes,
		buf:      make([]byte, 0, min(4096, maxBytes)),
	}
}

func (ob *outputBuffer) Write(p []byte) (int, error) {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	if ob.maxBytes <= 0 {
		return len(p), nil
	}
	if len(p) >= ob.maxBytes {
		ob.buf = append(ob.buf[:0], p[len(p)-ob.maxBytes:]...)
		return len(p), nil
	}
	if overflow := len(ob.buf) + len(p) - ob.maxBytes; overflow > 0 {
		copy(ob.buf, ob.buf[overflow:])
		ob.buf = ob.buf[:len(ob.buf)-overflow]
	}
	ob.buf = append(ob.buf, p...)
	return len(p), nil
}

func (ob *outputBuffer) String() string {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	return string(ob.buf)
}

var (
	trackedPids  = map[int]struct{}{}
	reapedStatus = map[int]syscall.WaitStatus{}
)

func trackChildPid(pid int) {
	cmdMu.Lock()
	trackedPids[pid] = struct{}{}
	cmdMu.Unlock()
}

func finishChildPid(pid int) (syscall.WaitStatus, bool) {
	cmdMu.Lock()
	st, ok := reapedStatus[pid]
	delete(trackedPids, pid)
	delete(reapedStatus, pid)
	cmdMu.Unlock()
	return st, ok
}

// ReapOrphans reaps any zombie child processes. If a tracked task child is
// reaped here before its cmd.Wait goroutine runs, its WaitStatus is stashed
// under cmdMu so the Wait goroutine still observes the true exit status.
func ReapOrphans() {
	var (
		status syscall.WaitStatus
		usage  syscall.Rusage
	)
	for {
		pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, &usage)
		if pid <= 0 || err != nil {
			break
		}
		cmdMu.Lock()
		if _, tracked := trackedPids[pid]; tracked {
			reapedStatus[pid] = status
		}
		cmdMu.Unlock()
	}
}
