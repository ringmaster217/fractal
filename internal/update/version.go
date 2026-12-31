package update

import "golang.org/x/mod/semver"

// IsRelease reports whether v names a release: vMAJOR.MINOR.PATCH and nothing
// more. A build from a commit between releases, such as v0.1.0-3-gabc123, a
// dirty one and "dev" are not.
func IsRelease(v string) bool {
	return semver.IsValid(v) && semver.Canonical(v) == v && semver.Prerelease(v) == ""
}

// newer reports whether the release a comes after the release b.
func newer(a, b string) bool { return semver.Compare(a, b) > 0 }
