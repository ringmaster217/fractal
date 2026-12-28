package auth

import (
	"fmt"
	"slices"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// AllPermissions is every permission, in number order.
func AllPermissions() []fractalv1.Permission {
	return []fractalv1.Permission{
		fractalv1.Permission_LIBRARY_READ,
		fractalv1.Permission_TRANSCODE_MANAGE,
		fractalv1.Permission_MEDIA_DELETE,
		fractalv1.Permission_METADATA_EDIT,
		fractalv1.Permission_SERVER_MANAGE,
	}
}

// ParseOverride reads an override such as "+METADATA_EDIT" or
// "-TRANSCODE_MANAGE".
func ParseOverride(s string) (p fractalv1.Permission, grant bool, err error) {
	if len(s) < 2 || (s[0] != '+' && s[0] != '-') {
		return 0, false, fmt.Errorf("override %q must start with + or -", s)
	}
	n, ok := fractalv1.Permission_value[s[1:]]
	if !ok || n == int32(fractalv1.Permission_PERMISSION_UNSPECIFIED) {
		return 0, false, fmt.Errorf("override %q names no permission", s)
	}
	return fractalv1.Permission(n), s[0] == '+', nil
}

func roleDefaults(role fractalv1.Role) []fractalv1.Permission {
	switch role {
	case fractalv1.Role_OWNER, fractalv1.Role_ADMIN:
		return AllPermissions()
	case fractalv1.Role_MEMBER:
		return []fractalv1.Permission{fractalv1.Permission_LIBRARY_READ, fractalv1.Permission_TRANSCODE_MANAGE}
	case fractalv1.Role_GUEST:
		return []fractalv1.Permission{fractalv1.Permission_LIBRARY_READ}
	}
	return nil
}

// Resolve returns the permissions of a role after applying overrides in order,
// sorted by number and without duplicates. The OWNER's are not removable, so
// its overrides are ignored. A malformed override is ignored too: it is
// rejected when written, with ParseOverride.
func Resolve(role fractalv1.Role, overrides []string) []fractalv1.Permission {
	set := roleDefaults(role)
	if role == fractalv1.Role_OWNER {
		return set
	}
	for _, o := range overrides {
		p, grant, err := ParseOverride(o)
		if err != nil {
			continue
		}
		if grant && !slices.Contains(set, p) {
			set = append(set, p)
		} else if !grant {
			set = slices.DeleteFunc(set, func(x fractalv1.Permission) bool { return x == p })
		}
	}
	set = slices.Clone(set)
	slices.Sort(set)
	return slices.Compact(set)
}
