package cli

import "github.com/spf13/cobra"

// Flag overrides.
//
// Every option is settable three ways: a config file, an environment variable, or a
// flag -- in increasing precedence. The file and env halves are handled generically by
// config.LoadRole from struct tags; these helpers cover the flag half.
//
// They exist so that adding an option is one line rather than a four-line `if
// cmd.Flags().Changed(...)` block. The Changed check is the important part: a flag
// left unset must NOT overwrite a value that came from the file or the environment,
// and a bare zero value is indistinguishable from "not passed".

// overrideString applies a string flag to dst when it was actually passed.
func overrideString(cmd *cobra.Command, name string, src string, dst *string) {
	if cmd.Flags().Changed(name) {
		*dst = src
	}
}

// overrideBool applies a bool flag to dst when it was actually passed.
func overrideBool(cmd *cobra.Command, name string, src bool, dst *bool) {
	if cmd.Flags().Changed(name) {
		*dst = src
	}
}

// overrideOptionalBool applies a bool flag to a setting whose unset value means
// something of its own, when the flag was actually passed.
func overrideOptionalBool(cmd *cobra.Command, name string, src bool, dst **bool) {
	if cmd.Flags().Changed(name) {
		v := src
		*dst = &v
	}
}

// overrideStrings applies a repeatable flag to dst when it was actually passed.
func overrideStrings(cmd *cobra.Command, name string, src []string, dst *[]string) {
	if cmd.Flags().Changed(name) {
		*dst = src
	}
}
