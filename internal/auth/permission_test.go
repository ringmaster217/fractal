package auth

import (
	"slices"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestResolve(t *testing.T) {
	const (
		read   = fractalv1.Permission_LIBRARY_READ
		tc     = fractalv1.Permission_TRANSCODE_MANAGE
		del    = fractalv1.Permission_MEDIA_DELETE
		edit   = fractalv1.Permission_METADATA_EDIT
		server = fractalv1.Permission_SERVER_MANAGE
	)
	all := AllPermissions()
	for _, tc := range []struct {
		name      string
		role      fractalv1.Role
		overrides []string
		want      []fractalv1.Permission
	}{
		{"owner", fractalv1.Role_OWNER, nil, all},
		{"owner ignores removal", fractalv1.Role_OWNER, []string{"-SERVER_MANAGE", "-LIBRARY_READ"}, all},
		{"admin", fractalv1.Role_ADMIN, nil, all},
		{"admin minus server", fractalv1.Role_ADMIN, []string{"-SERVER_MANAGE"}, []fractalv1.Permission{read, tc, del, edit}},
		{"member", fractalv1.Role_MEMBER, nil, []fractalv1.Permission{read, tc}},
		{"member plus server", fractalv1.Role_MEMBER, []string{"+SERVER_MANAGE"}, []fractalv1.Permission{read, tc, server}},
		{"member minus transcode", fractalv1.Role_MEMBER, []string{"-TRANSCODE_MANAGE"}, []fractalv1.Permission{read}},
		{"guest", fractalv1.Role_GUEST, nil, []fractalv1.Permission{read}},
		{"guest plus edit", fractalv1.Role_GUEST, []string{"+METADATA_EDIT", "+LIBRARY_READ"}, []fractalv1.Permission{read, edit}},
		{"order matters", fractalv1.Role_GUEST, []string{"-LIBRARY_READ", "+LIBRARY_READ"}, []fractalv1.Permission{read}},
		{"removed after added", fractalv1.Role_GUEST, []string{"+SERVER_MANAGE", "-SERVER_MANAGE"}, []fractalv1.Permission{read}},
		{"malformed ignored", fractalv1.Role_GUEST, []string{"SERVER_MANAGE", "+NOPE", "", "+", "-PERMISSION_UNSPECIFIED"}, []fractalv1.Permission{read}},
		{"unspecified", fractalv1.Role_ROLE_UNSPECIFIED, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Resolve(tc.role, tc.overrides)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Resolve = %v, want %v", got, tc.want)
			}
		})
	}
	// Resolving must not change what it was given.
	if got := Resolve(fractalv1.Role_ADMIN, []string{"-SERVER_MANAGE"}); len(got) != 4 || len(AllPermissions()) != 5 {
		t.Error("shared state changed")
	}
}

func TestParseOverride(t *testing.T) {
	p, grant, err := ParseOverride("+METADATA_EDIT")
	if err != nil || !grant || p != fractalv1.Permission_METADATA_EDIT {
		t.Errorf("+METADATA_EDIT = %v, %v, %v", p, grant, err)
	}
	p, grant, err = ParseOverride("-TRANSCODE_MANAGE")
	if err != nil || grant || p != fractalv1.Permission_TRANSCODE_MANAGE {
		t.Errorf("-TRANSCODE_MANAGE = %v, %v, %v", p, grant, err)
	}
	for _, bad := range []string{"", "+", "METADATA_EDIT", "*METADATA_EDIT", "+metadata_edit", "+PERMISSION_UNSPECIFIED", "+NOPE"} {
		if _, _, err := ParseOverride(bad); err == nil {
			t.Errorf("ParseOverride(%q) succeeded", bad)
		}
	}
}

func TestPrincipalHas(t *testing.T) {
	p := &Principal{Permissions: []fractalv1.Permission{fractalv1.Permission_LIBRARY_READ}}
	if !p.Has() || !p.Has(fractalv1.Permission_LIBRARY_READ) || p.Has(fractalv1.Permission_LIBRARY_READ, fractalv1.Permission_SERVER_MANAGE) {
		t.Error("Has")
	}
	if FromContext(t.Context()) != nil || FromContext(NewContext(t.Context(), p)) != p {
		t.Error("context")
	}
}
