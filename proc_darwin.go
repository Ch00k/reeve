package main

import (
	"bytes"
	"errors"

	"golang.org/x/sys/unix"
)

const getTermios = unix.TIOCGETA

// Values of p_stat and of e_tdev, from sys/proc.h and sys/param.h.
const (
	stopped    = 4  // SSTOP
	exited     = 5  // SZOMB
	noTerminal = -1 // NODEV
)

// terminalProcesses lists the running processes that have a terminal.
func terminalProcesses() ([]process, error) {
	list, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}

	var processes []process
	for _, info := range list {
		if info.Eproc.Tdev == noTerminal || info.Proc.P_stat == exited {
			continue
		}

		pid := int(info.Proc.P_pid)
		session, err := unix.Getsid(pid)
		if errors.Is(err, unix.ESRCH) {
			continue
		}
		if err != nil {
			return nil, err
		}

		processes = append(processes, process{
			pid:        pid,
			parent:     int(info.Eproc.Ppid),
			group:      int(info.Eproc.Pgid),
			session:    session,
			foreground: info.Eproc.Pgid == info.Eproc.Tpgid,
			suspended:  info.Proc.P_stat == stopped,
			name:       programName(startCommand(pid), unix.ByteSliceToString(info.Proc.P_comm[:])),
		})
	}

	return processes, nil
}

// startCommand returns the first argument a process was started with, or ""
// when it can't be read, as for a process of another user.
func startCommand(pid int) string {
	// The number of arguments is followed by the path of the program's file,
	// zero bytes up to an aligned address, and the arguments.
	const countSize = 4
	data, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(data) < countSize {
		return ""
	}

	_, arguments, _ := bytes.Cut(data[countSize:], []byte{0})
	command, _, _ := bytes.Cut(bytes.TrimLeft(arguments, "\x00"), []byte{0})
	return string(command)
}
