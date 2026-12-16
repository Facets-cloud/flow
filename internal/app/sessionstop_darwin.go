package app

import (
	"errors"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func stopProcessStart(pid int) (time.Time, error) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.EIO) {
		// An empty kern.proc.pid result becomes EIO in SysctlKinfoProc.
		// Distinguish absence from a failed/malformed read.
		if errors.Is(unix.Kill(pid, 0), unix.ESRCH) {
			return time.Time{}, nil
		}
	}
	if err != nil {
		return time.Time{}, err
	}
	if p.Proc.P_pid != int32(pid) || p.Proc.P_starttime.Sec <= 0 {
		return time.Time{}, unix.EINVAL
	}
	return time.Unix(p.Proc.P_starttime.Unix()), nil
}

func signalStopProcess(id stopIdentity) error {
	token, err := stopAuditToken(id.PID)
	if err != nil {
		return err
	}
	start, err := stopProcessStart(id.PID)
	if err != nil {
		return err
	}
	if !start.Equal(id.Start) {
		return unix.ESRCH
	}
	return signalAuditToken(token)
}

// The call numbers and layout come from XNU bsd/sys/proc_info_private.h.
// Invoke the same syscall as libproc's proc_signal_with_audittoken, so
// Flow stays CGO-free. Unsupported kernels fail without a PID-only fallback.
const (
	procInfoPIDInfo             = 2
	procPIDUniqueIdentifierInfo = 17
	procInfoSignalAuditToken    = 0x11
)

type darwinPIDIdentity struct {
	ExecutableUUID   [16]byte
	UniqueID         uint64
	ParentUniqueID   uint64
	PIDVersion       uint32
	ParentPIDVersion uint32
	Reserved         [2]uint64
}

func stopAuditToken(pid int) ([8]uint32, error) {
	var p darwinPIDIdentity
	var token [8]uint32
	size, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, procInfoPIDInfo, uintptr(pid),
		procPIDUniqueIdentifierInfo, 0, uintptr(unsafe.Pointer(&p)), unsafe.Sizeof(p))
	if errno != 0 {
		return token, errno
	}
	if size != unsafe.Sizeof(p) || p.PIDVersion == 0 {
		return token, unix.EINVAL
	}
	// The XNU signal operation resolves the process using the PID and
	// pidversion fields of audit_token_t before checking signal permission.
	token[5], token[7] = uint32(pid), p.PIDVersion
	return token, nil
}

func signalAuditToken(token [8]uint32) error {
	_, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, procInfoSignalAuditToken, 0,
		uintptr(unix.SIGTERM), 0, uintptr(unsafe.Pointer(&token)), unsafe.Sizeof(token))
	if errno != 0 {
		return errno
	}
	return nil
}
