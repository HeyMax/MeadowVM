// Package scripts embeds the audited first-boot recipe in release binaries.
package scripts

import _ "embed"

//go:embed linux-desktop.sh
var Desktop []byte
