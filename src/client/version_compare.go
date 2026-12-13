package main

import (
	"regexp"
	"strings"
	"time"
)

type cliVersionFormat uint8

const (
	cliVersionInvalid cliVersionFormat = iota
	cliVersionStable
	cliVersionBeta
	cliVersionDevel
)

var (
	stableCLIVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	betaCLIVersionPattern   = regexp.MustCompile(`^[0-9]{14}-beta$`)
	develCLIVersionPattern  = regexp.MustCompile(`(?i)^[0-9a-f]{7,12}$`)
)

func classifyCLIVersion(version string) cliVersionFormat {
	switch {
	case stableCLIVersionPattern.MatchString(version):
		return cliVersionStable
	case betaCLIVersionPattern.MatchString(version):
		if _, err := time.Parse("20060102150405", strings.TrimSuffix(version, "-beta")); err == nil {
			return cliVersionBeta
		}
		return cliVersionInvalid
	case develCLIVersionPattern.MatchString(version):
		return cliVersionDevel
	default:
		return cliVersionInvalid
	}
}

// cliVersionOutdated follows the stable, beta, and devel comparison contract
// from AI.md PART 32. Unknown or cross-format versions require the published
// artifact; devel IDs are exact-match only.
func cliVersionOutdated(current, published string) bool {
	currentFormat, publishedFormat := classifyCLIVersion(current), classifyCLIVersion(published)
	if currentFormat == cliVersionInvalid || publishedFormat == cliVersionInvalid || currentFormat != publishedFormat {
		return current != published
	}
	switch currentFormat {
	case cliVersionStable:
		currentParts := stableCLIVersionPattern.FindStringSubmatch(current)[1:]
		publishedParts := stableCLIVersionPattern.FindStringSubmatch(published)[1:]
		for i := range currentParts {
			if len(currentParts[i]) != len(publishedParts[i]) {
				return len(currentParts[i]) < len(publishedParts[i])
			}
			if currentParts[i] != publishedParts[i] {
				return currentParts[i] < publishedParts[i]
			}
		}
		return false
	case cliVersionBeta:
		return strings.TrimSuffix(current, "-beta") < strings.TrimSuffix(published, "-beta")
	case cliVersionDevel:
		return !strings.EqualFold(current, published)
	default:
		return current != published
	}
}
