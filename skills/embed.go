package skills

import "embed"

// Decisions is the sdf-decisions skill stored in the sdf binary.
//
//go:embed sdf-decisions
var Decisions embed.FS
