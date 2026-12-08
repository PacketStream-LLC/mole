package cli

import "github.com/spf13/cobra"

// Flag overrides. A flag applies only when it was passed, so an unset one does not
// overwrite a value from the config file or the environment.

func overrideString(cmd *cobra.Command, name string, src string, dst *string) {
	if cmd.Flags().Changed(name) {
		*dst = src
	}
}

func overrideBool(cmd *cobra.Command, name string, src bool, dst *bool) {
	if cmd.Flags().Changed(name) {
		*dst = src
	}
}

// overrideOptionalBool is for a setting whose unset value has a meaning of its own.
func overrideOptionalBool(cmd *cobra.Command, name string, src bool, dst **bool) {
	if cmd.Flags().Changed(name) {
		v := src
		*dst = &v
	}
}

func overrideStrings(cmd *cobra.Command, name string, src []string, dst *[]string) {
	if cmd.Flags().Changed(name) {
		*dst = src
	}
}
