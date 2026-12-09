// Package scripts holds install.sh and install.ps1, which the tower serves at /install.sh
// and /install.ps1.
package scripts

import _ "embed"

//go:embed install.sh
var Install string

//go:embed install.ps1
var InstallPS string
