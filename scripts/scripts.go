// Package scripts holds the script that is built into Rusticle.
package scripts

import _ "embed"

// Thaw is printed in the recovery kit.
//
//go:embed thaw.sh
var Thaw string
