package auth

import (
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Limits on what a user may hold.
const (
	maxOverrides   = 16
	maxLibraryIDs  = 1000
	maxDisplayName = 128
	maxEmailBytes  = 254
	maxLanguageTag = 35
)

// Every validator takes the path of the request field it reports, so that an
// error names the field the client sent: "email" for Setup, "user.email" for
// CreateUser and UpdateUser.

// validateDisplayName returns s trimmed, if it is valid text.
func validateDisplayName(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxDisplayName || !utf8.ValidString(s) {
		return "", apierr.InvalidField(field, "must be valid text of at most %d characters", maxDisplayName)
	}
	return s, nil
}

// validateEmail returns s trimmed, if it is empty or looks like an address.
func validateEmail(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s != "" && (len(s) > maxEmailBytes || !strings.Contains(s, "@") || !utf8.ValidString(s)) {
		return "", apierr.InvalidField(field, "must be an email address")
	}
	return s, nil
}

// defaultPreferences are the preferences of a user who has not set any.
func defaultPreferences() *fractalv1.UserPreferences {
	return &fractalv1.UserPreferences{ResumeThresholdPercent: 2, PlayedThresholdPercent: 90}
}

// normalisePreferences fills in what proto3 cannot tell from unset, then checks
// p. prefix is the path of the preferences message, for example
// "user.preferences". Create and update both use it, so that the same body is
// stored the same way by both.
func normalisePreferences(prefix string, p *fractalv1.UserPreferences) error {
	if p.PlayedThresholdPercent == 0 {
		p.PlayedThresholdPercent = defaultPreferences().PlayedThresholdPercent
	}
	for _, l := range []struct{ name, tag string }{
		{"interfaceLanguage", p.InterfaceLanguage},
		{"preferredAudioLanguage", p.PreferredAudioLanguage},
		{"preferredSubtitleLanguage", p.PreferredSubtitleLanguage},
	} {
		if len(l.tag) > maxLanguageTag || !utf8.ValidString(l.tag) {
			return apierr.InvalidField(prefix+"."+l.name, "must be a language tag of at most %d bytes", maxLanguageTag)
		}
	}
	switch {
	case p.MaxStreamingBitrateBps < 0:
		return apierr.InvalidField(prefix+".maxStreamingBitrateBps", "must not be negative")
	case p.ResumeThresholdPercent < 0 || p.ResumeThresholdPercent > 99:
		return apierr.InvalidField(prefix+".resumeThresholdPercent", "must be from 0 to 99")
	case p.PlayedThresholdPercent < 1 || p.PlayedThresholdPercent > 100:
		return apierr.InvalidField(prefix+".playedThresholdPercent", "must be from 1 to 100")
	case p.PlayedThresholdPercent <= p.ResumeThresholdPercent:
		return apierr.InvalidField(prefix+".playedThresholdPercent", "must be greater than resumeThresholdPercent")
	}
	return nil
}

// validateUser checks and normalises the writable fields of u. prefix is the
// path of the user in the request, "user.". The password is not among them.
// The OWNER rules are not checked here: they depend on what is stored.
func validateUser(prefix string, u *User) error {
	var err error
	if u.Username, err = ValidateUsername(prefix+"username", u.Username); err != nil {
		return err
	}
	if u.DisplayName, err = validateDisplayName(prefix+"displayName", u.DisplayName); err != nil {
		return err
	}
	if u.Email, err = validateEmail(prefix+"email", u.Email); err != nil {
		return err
	}
	switch u.Role {
	case fractalv1.Role_OWNER, fractalv1.Role_ADMIN, fractalv1.Role_MEMBER, fractalv1.Role_GUEST:
	default:
		return apierr.InvalidField(prefix+"role", "must be ADMIN, MEMBER or GUEST")
	}
	if len(u.PermissionOverrides) > maxOverrides {
		return apierr.InvalidField(prefix+"permissionOverrides", "must have at most %d entries", maxOverrides)
	}
	for _, o := range u.PermissionOverrides {
		if _, _, err := ParseOverride(o); err != nil {
			return apierr.InvalidField(prefix+"permissionOverrides", "%v", err)
		}
	}
	u.PermissionOverrides = dedupe(u.PermissionOverrides)
	if len(u.LibraryIDs) > maxLibraryIDs {
		return apierr.InvalidField(prefix+"libraryIds", "must have at most %d entries", maxLibraryIDs)
	}
	for _, id := range u.LibraryIDs {
		if !store.ValidID(id) {
			return apierr.InvalidField(prefix+"libraryIds", "%q is not a library ID", id)
		}
	}
	u.LibraryIDs = dedupe(u.LibraryIDs)
	if u.MaxConcurrentStreams < -1 {
		return apierr.InvalidField(prefix+"maxConcurrentStreams", "must be -1 (unlimited), 0 (the server default) or more")
	}
	if u.Preferences == nil {
		u.Preferences = defaultPreferences()
	}
	return normalisePreferences(prefix+"preferences", u.Preferences)
}

// dedupe removes repeats and keeps the order. It never returns nil, so that a
// list is stored as [].
func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// ownerViolation is FAILED_PRECONDITION for a change the OWNER's account may not
// undergo.
func ownerViolation(id, format string, args ...any) *apierr.Error {
	msg := fmt.Sprintf(format, args...)
	return apierr.FailedPrecondition(msg, &errdetails.PreconditionFailure_Violation{
		Type: "OWNER", Subject: "users/" + id, Description: msg,
	})
}
