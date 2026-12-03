// Package skill holds the text of the mt agent skill: the short entry file
// that gets installed next to an agent, and the manual `mt skill` prints for
// someone working with the board from another repository. The manual for a
// bot inside a run's worktree is brief.Skill.
package skill

import _ "embed"

// Entry is the SKILL.md that `mt skill install` writes. It only points at
// `mt skill`, so upgrading mt never needs the file written again.
//
//go:embed SKILL.md
var Entry string

// Manual is what `mt skill` prints outside a run's worktree.
//
//go:embed manual.md
var Manual string
