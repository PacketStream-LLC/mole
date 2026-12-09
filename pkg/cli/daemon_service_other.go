//go:build !linux && !darwin

package cli

import (
	"errors"
	"runtime"
)

// shortcut: Windows has no background setup yet; add a Task Scheduler task when it is asked for.

func serviceCheck() error {
	return errors.New("daemon install knows systemd and launchd, neither of which " + runtime.GOOS + " has; run the daemon under whatever starts your programs there")
}

func serviceWhat(string) string                              { return "" }
func serviceLog(string) string                               { return "" }
func serviceStart(_, _ string, _ []string) ([]string, error) { return nil, serviceCheck() }
func serviceRemove(string) (bool, error)                     { return false, nil }
