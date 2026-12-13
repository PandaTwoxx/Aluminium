package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/PandaTwoxx/Aluminium"
	"github.com/PandaTwoxx/Aluminium/internal/container"
	"github.com/PandaTwoxx/Aluminium/internal/prompt"
	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "aluminium",
	Short: "Aluminium is a CLI tool for downloading system packages.",
	Long:  `Aluminium is a powerful command-line interface (CLI) tool that helps you download and manage system packages efficiently.`,
	Run: func(cmd *cobra.Command, args []string) {
		if val, _ := cmd.Flags().GetBool("version"); val {
			version := strings.TrimSpace(aluminium.Version)
			color.Cyan("Aluminium version %s\n", version)
			return
		}
		if len(args) == 0 && prompt.InteractiveByDefault(cmd) {
			runInteractiveView(cmd)
			return
		}
		cmd.Help()
	},
}

// runInteractiveView is the default view for a bare `aluminium` invocation:
// interactive mode defaults to on when no parameters are given.
func runInteractiveView(cmd *cobra.Command) {
	_ = cmd.Root().PersistentFlags().Set("interactive", "true")
	for {
		choice, err := prompt.MainMenu()
		if err != nil {
			return
		}
		switch choice {
		case "install":
			installCmd.Run(installCmd, nil)
		case "upgrade":
			alumUpgradeCmd.Run(alumUpgradeCmd, nil)
		case "list":
			packageListCmd.Run(packageListCmd, nil)
		case "get":
			packageGetCmd.Run(packageGetCmd, nil)
		case "containers":
			runContainerMenu()
		case "help":
			cmd.Help()
			return
		default:
			return
		}
	}
}

// runContainerMenu is the containers submenu of the interactive view,
// including container tools setup (colima/nerdctl via container-tools).
func runContainerMenu() {
	for {
		choice, err := prompt.ContainerMenu()
		if err != nil {
			return
		}
		switch choice {
		case "launch":
			containerLaunchSubCmd.Run(containerLaunchSubCmd, nil)
		case "ps":
			containerPsCmd.Run(containerPsCmd, nil)
		case "publish":
			containerPublishSubCmd.Run(containerPublishSubCmd, nil)
		case "setup":
			if err := container.EnsureContainerTools(); err == nil {
				color.Green("Container tools are already set up.\n")
			} else {
				color.Cyan("Setting up container tools...\n")
				installCmd.Run(installCmd, []string{"container-tools"})
			}
		default:
			return
		}
	}
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func init() {
	rootCmd.Flags().BoolP("version", "v", false, "Print version number")
	rootCmd.PersistentFlags().Bool("interactive", false, "Force interactive mode for this command")
	rootCmd.PersistentFlags().Bool("no-interactive", false, "Disable interactive mode for this command")
}
