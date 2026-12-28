//go:build windows

package osport

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows Job Object breakaway.
//
// When bxw is launched by an agent/CI harness, the launching shell is often
// assigned to a Job Object created with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
// Every process in that job — including any daemon or browser bxw spawns — is
// terminated the moment the job handle closes (i.e. when the agent's shell
// command returns). Neither DETACHED_PROCESS nor CREATE_NEW_PROCESS_GROUP
// escapes a job; only CREATE_BREAKAWAY_FROM_JOB does, and only when the job was
// created with JOB_OBJECT_LIMIT_BREAKAWAY_OK. If breakaway is not permitted,
// passing the flag makes CreateProcess fail with ERROR_ACCESS_DENIED.
//
// We therefore detect the job's breakaway policy at runtime and add the flag
// only when it will succeed, with a defensive fallback if the policy changes
// between query and spawn. When breakaway is impossible the process stays in the
// job and bxw relies on its lazy daemon relaunch/reconnect path instead.

// jobBreakawayMode describes how (or whether) a detached child can escape the
// current process's Job Object.
type jobBreakawayMode int

const (
	breakawayNotInJob jobBreakawayMode = iota // not running under any job
	breakawaySilent                           // job auto-breaks children away (SILENT_BREAKAWAY_OK)
	breakawayExplicit                         // must pass CREATE_BREAKAWAY_FROM_JOB (BREAKAWAY_OK)
	breakawayBlocked                          // in a job that forbids breakaway
)

// needsBreakawayFlag reports whether CREATE_BREAKAWAY_FROM_JOB must be passed
// explicitly for a child to escape the job.
func (m jobBreakawayMode) needsBreakawayFlag() bool { return m == breakawayExplicit }

// breakawayModeForLimits is the pure decision function mapping a job's
// LimitFlags to a breakaway strategy. It performs no syscalls so it can be
// exhaustively unit tested. inJob=false means the process is not under any job.
func breakawayModeForLimits(inJob bool, limitFlags uint32) jobBreakawayMode {
	if !inJob {
		return breakawayNotInJob
	}
	// Silent breakaway takes precedence: children already escape automatically,
	// and passing the explicit flag on top is unnecessary.
	if limitFlags&windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK != 0 {
		return breakawaySilent
	}
	if limitFlags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0 {
		return breakawayExplicit
	}
	return breakawayBlocked
}

// IsProcessInJob is not exported by golang.org/x/sys/windows v0.50, so bind it
// lazily from the already-loaded kernel32 handle (see overlay_windows.go).
var procIsProcessInJob = kernel32.NewProc("IsProcessInJob")

// processInJob reports whether the current process runs under any Job Object.
func processInJob() (bool, error) {
	var result int32 // BOOL
	r1, _, e1 := procIsProcessInJob.Call(
		uintptr(windows.CurrentProcess()),
		0, // NULL job handle: test membership in any job
		uintptr(unsafe.Pointer(&result)),
	)
	if r1 == 0 {
		return false, e1
	}
	return result != 0, nil
}

// currentBreakawayMode detects the breakaway policy of the job the current
// process belongs to. Any detection error is treated conservatively as
// breakawayBlocked so we never pass a creation flag that would fail the spawn.
func currentBreakawayMode() jobBreakawayMode {
	inJob, err := processInJob()
	if err != nil {
		return breakawayBlocked
	}
	if !inJob {
		return breakawayNotInJob
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(
		0, // NULL: the job associated with the calling process
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	); err != nil {
		return breakawayBlocked
	}
	return breakawayModeForLimits(true, info.BasicLimitInformation.LimitFlags)
}

// isAccessDenied reports whether err is a Windows ERROR_ACCESS_DENIED, which is
// what CreateProcess returns when CREATE_BREAKAWAY_FROM_JOB is passed to a job
// that does not permit breakaway.
func isAccessDenied(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, os.ErrPermission)
}

// startDetached starts cmd so that it survives bxw and the (possibly
// job-wrapped) shell that launched bxw. extraFlags carries call-site-specific
// creation flags (e.g. DETACHED_PROCESS). It adds CREATE_BREAKAWAY_FROM_JOB when
// the ambient job permits it, and if the job revokes that permission between the
// policy query and the spawn (ERROR_ACCESS_DENIED), it retries once without the
// flag so the child still launches in-job rather than failing outright.
func startDetached(cmd *exec.Cmd, extraFlags uint32) error {
	base := uint32(windows.CREATE_NEW_PROCESS_GROUP) | extraFlags
	mode := currentBreakawayMode()

	flags := base
	if mode.needsBreakawayFlag() {
		flags |= uint32(windows.CREATE_BREAKAWAY_FROM_JOB)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}

	err := cmd.Start()
	if err != nil && mode.needsBreakawayFlag() && isAccessDenied(err) {
		// The job revoked breakaway between query and spawn. Fall back to an
		// in-job launch; the daemon relaunch/reconnect path is the safety net.
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: base}
		err = cmd.Start()
	}
	return err
}
