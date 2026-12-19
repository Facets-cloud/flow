package app

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func stopProcessStart(pid int) (time.Time, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		if errors.Is(unix.Kill(pid, 0), unix.ESRCH) {
			return time.Time{}, nil
		}
	}
	if err != nil {
		return time.Time{}, err
	}
	// comm (field 2) may contain spaces and closing parentheses.
	stat := string(data)
	end := strings.LastIndexByte(stat, ')')
	fields := strings.Fields(stat[end+1:])
	if end < 0 || len(fields) < 20 {
		return time.Time{}, unix.EINVAL
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	// Store kernel ticks as an opaque token. Wall-clock comparison
	// against hook time is done separately with ps lstart.
	return time.Unix(ticks, 0), nil
}

func signalStopProcess(id stopIdentity) error {
	fd, err := unix.PidfdOpen(id.PID, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	start, err := stopProcessStart(id.PID)
	if err != nil {
		return err
	}
	if !start.Equal(id.Start) {
		return unix.ESRCH
	}
	return unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
}
