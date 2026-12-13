package prompt

import (
	"os"

	"github.com/PandaTwoxx/Aluminium/internal/config"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// IsInteractive returns true when interactive prompts should be used.
// Priority: --no-interactive > --interactive > config.interactive (all require a TTY).
func IsInteractive(cmd *cobra.Command, cfg *config.Config) bool {
	if !isTerminal() {
		return false
	}
	root := cmd.Root()
	if root != nil {
		if noInteractive, _ := root.PersistentFlags().GetBool("no-interactive"); noInteractive {
			return false
		}
		if interactive, _ := root.PersistentFlags().GetBool("interactive"); interactive {
			return true
		}
	}
	if cfg != nil && cfg.Interactive {
		return true
	}
	return false
}

// FromConfig returns true when interactive mode is enabled in config and stdin is a TTY.
func FromConfig(cfg *config.Config) bool {
	return cfg != nil && cfg.Interactive && isTerminal()
}

func isTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// InteractiveByDefault reports whether a bare invocation (no parameters)
// should open the interactive view. It requires a TTY and honors
// --no-interactive, but unlike IsInteractive it does not require the config
// opt-in: interactive defaults to on when no parameters are given.
func InteractiveByDefault(cmd *cobra.Command) bool {
	if !isTerminal() {
		return false
	}
	if root := cmd.Root(); root != nil {
		if noInteractive, _ := root.PersistentFlags().GetBool("no-interactive"); noInteractive {
			return false
		}
	}
	return true
}
