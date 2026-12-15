package config

import (
	"fmt"
	"regexp"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)

// reservedSlugs rejects Windows device names, MariaDB/system schemas, and internal names.
var reservedSlugs = map[string]struct{}{
	// Windows reserved device names
	"con": {}, "prn": {}, "aux": {}, "nul": {},
	"com0": {}, "com1": {}, "com2": {}, "com3": {}, "com4": {}, "com5": {},
	"com6": {}, "com7": {}, "com8": {}, "com9": {},
	"lpt0": {}, "lpt1": {}, "lpt2": {}, "lpt3": {}, "lpt4": {}, "lpt5": {},
	"lpt6": {}, "lpt7": {}, "lpt8": {}, "lpt9": {},
	// Database and system reserved names
	"mysql": {}, "root": {}, "sys": {}, "admin": {}, "sleek": {},
	"localhost": {}, "information_schema": {}, "performance_schema": {},
	"default": {}, "test": {}, "all": {},
}

// ValidateSlug enforces ^[a-z][a-z0-9-]{1,30}$ and rejects reserved Windows/DB names.
func ValidateSlug(slug string) error {
	if !slugPattern.MatchString(slug) {
		return ipc.NewError(
			ipc.CodeInvalidSlug,
			fmt.Sprintf("Invalid site slug %q: must match ^[a-z][a-z0-9-]{1,30}$ (2-31 chars, lowercase letters, digits, hyphens; must start with a letter).", slug),
			"Choose a lowercase slug like `my-site` or `shop-dev`.",
			false,
		)
	}
	if slug[len(slug)-1] == '-' {
		return ipc.NewError(
			ipc.CodeInvalidSlug,
			fmt.Sprintf("Invalid site slug %q: cannot end with a hyphen.", slug),
			"Choose a slug ending in a letter or digit, like `my-site`.",
			false,
		)
	}
	if _, isReserved := reservedSlugs[slug]; isReserved {
		return ipc.NewError(
			ipc.CodeInvalidSlug,
			fmt.Sprintf("Invalid site slug %q: reserved Windows or database name.", slug),
			"Choose a non-reserved site slug like `my-site`.",
			false,
		)
	}
	return nil
}
