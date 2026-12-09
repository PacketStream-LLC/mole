package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/PacketStream-LLC/mole/pkg/config"
)

// `daemon install` hands the daemon to whatever starts programs on this system, so it runs
// in the background and comes back after a reboot. Each system's way is in
// daemon_service_<os>.go: serviceCheck, serviceStart, serviceRemove, serviceWhat, serviceLog.

func newDaemonInstallCmd() *cobra.Command {
	var cfgPath string
	cmd := &cobra.Command{
		Use:   "install [-- flags for the daemon]",
		Short: "Run the daemon in the background, now and after every reboot",
		Long: "Sets the daemon up to run in the background and start again after a reboot: a " +
			"systemd user service on Linux, a launchd agent on macOS. It runs this binary, " +
			"as you. Run it again to set it up afresh, such as after moving the binary. " +
			"Flags after -- are passed to the daemon, such as -- --auto-export. MOLE_ " +
			"variables set in this shell are not taken along (they may be secrets); put " +
			"those settings in the config file.",
		RunE: func(cmd *cobra.Command, extra []string) error {
			name := cmd.Root().Name()
			if cmd.ArgsLenAtDash() != 0 && len(extra) > 0 {
				return fmt.Errorf("flags for the daemon go after --, such as %s daemon install -- --auto-export", name)
			}
			if err := serviceCheck(); err != nil {
				return err
			}
			if os.Getenv("SUDO_USER") != "" {
				return errors.New("this runs through sudo, but the daemon is set up for the user running it: run it as yourself, without sudo")
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if exe, err = filepath.EvalSymlinks(exe); err != nil {
				return err
			}
			if strings.Contains(exe, "go-build") {
				return fmt.Errorf("%s is a temporary build from go run; build or install %s first", exe, name)
			}
			// A daemon that cannot sign in would be restarted by the system forever.
			cfg := config.DefaultClient()
			if err := config.LoadRole(cfgPath, config.ClientConfigPaths(), &cfg); err != nil {
				return err
			}
			applyStoredTowerURL(&cfg, false)
			applyDefaultTowerURL(&cfg)
			if cfg.Token == "" && loadSession(cfg.TowerURL) == nil {
				return fmt.Errorf("this machine is not signed in to %s: run %s login first", cfg.TowerURL, name)
			}
			args := []string{"daemon"}
			if cfgPath != "" {
				// The service starts elsewhere, so a relative path would not be found.
				abs, err := filepath.Abs(cfgPath)
				if err != nil {
					return err
				}
				args = append(args, "--config", abs)
			}
			args = append(args, extra...)
			for _, kv := range os.Environ() {
				if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "MOLE_") {
					fmt.Fprintf(os.Stderr, "%s is set in this shell but not taken along; put it in the config file if the daemon needs it.\n", k)
				}
			}
			notes, err := serviceStart(name, exe, args)
			if err != nil {
				return err
			}
			fmt.Printf("The daemon runs in the background now, from %s.\n", serviceWhat(name))
			for _, n := range notes {
				fmt.Println(n)
			}
			fmt.Printf("Its log: %s\nTo stop it for good: %s daemon uninstall\n", serviceLog(name), name)
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", config.ConfigPathHelp(config.ClientConfigFile))
	return cmd
}

func newDaemonUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Stop the background daemon, and stop it starting by itself",
		Long:  "Stops what daemon install set up and removes that setup. The sign-in and the config file stay.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			name := cmd.Root().Name()
			if err := serviceCheck(); err != nil {
				return err
			}
			removed, err := serviceRemove(name)
			if err != nil {
				return err
			}
			if !removed {
				fmt.Println("The daemon is not set up to run in the background here, so there is nothing to remove.")
				return nil
			}
			fmt.Printf("Removed %s.\n", serviceWhat(name))
			return nil
		},
	}
}

// runTool runs a system tool, its output in the error when it fails.
func runTool(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		if msg := bytes.TrimSpace(out); len(msg) > 0 {
			return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), msg)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}
