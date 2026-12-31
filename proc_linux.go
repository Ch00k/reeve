package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const getTermios = unix.TCGETS

// terminalProcesses lists the running processes that have a terminal.
func terminalProcesses() ([]process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}

	var processes []process
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}

		p, ok, err := readProcess(filepath.Join("/proc", entry.Name()))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) || errors.Is(err, fs.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if ok {
			processes = append(processes, p)
		}
	}

	return processes, nil
}

// readProcess reads a process from its directory in /proc. ok is false when it
// has no terminal or has exited.
func readProcess(dir string) (p process, ok bool, err error) {
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return process{}, false, err
	}

	// The line is "pid (name) state parent group session terminal foreground-group ...",
	// where the name can contain spaces and parentheses.
	start, end := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if start < 0 || end < start {
		return process{}, false, fmt.Errorf("unexpected %s/stat: %q", dir, stat)
	}
	kernelName := string(stat[start+1 : end])

	var state string
	var terminal, foregroundGroup int
	_, err = fmt.Sscan(string(stat[end+1:]), &state, &p.parent, &p.group, &p.session, &terminal, &foregroundGroup)
	if err != nil {
		return process{}, false, fmt.Errorf("unexpected %s/stat: %w", dir, err)
	}
	if terminal == 0 || state == "Z" || state == "X" {
		return process{}, false, nil
	}

	commandLine, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return process{}, false, err
	}
	command, _, _ := strings.Cut(string(commandLine), "\x00")

	p.pid, err = strconv.Atoi(filepath.Base(dir))
	p.foreground = p.group == foregroundGroup
	p.suspended = state == "T"
	p.name = programName(command, kernelName)
	return p, err == nil, err
}
