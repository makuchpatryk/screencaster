package script

import "regexp"

// NamePattern is the rule for a demo's name, which is also its task folder and
// file names. A test keeps it equal to the schema's name.pattern, so the rule
// has one source (CODE_QUALITY, DRY).
const NamePattern = `^[a-z0-9-]{1,64}$`

var nameRe = regexp.MustCompile(NamePattern)

// ValidName reports whether name follows NamePattern.
func ValidName(name string) bool { return nameRe.MatchString(name) }
