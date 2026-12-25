// Package docs holds the documentation that is built into Rusticle.
package docs

import _ "embed"

// RestoreGuide is also the source of the recovery kit's restore steps.
//
//go:embed restore-without-rusticle.md
var RestoreGuide string
