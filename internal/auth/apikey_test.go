package auth

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestIntersect(t *testing.T) {
	const (
		read   = fractalv1.Permission_LIBRARY_READ
		manage = fractalv1.Permission_SERVER_MANAGE
		edit   = fractalv1.Permission_METADATA_EDIT
	)
	for name, test := range map[string]struct{ user, key, want []fractalv1.Permission }{
		"empty key list is everything": {[]fractalv1.Permission{read, edit}, nil, []fractalv1.Permission{read, edit}},
		"key narrows":                  {[]fractalv1.Permission{read, edit, manage}, []fractalv1.Permission{read}, []fractalv1.Permission{read}},
		"user narrows":                 {[]fractalv1.Permission{read}, []fractalv1.Permission{read, manage}, []fractalv1.Permission{read}},
		"disjoint":                     {[]fractalv1.Permission{read}, []fractalv1.Permission{manage}, []fractalv1.Permission{}},
		"user holds nothing":           {nil, []fractalv1.Permission{read}, []fractalv1.Permission{}},
	} {
		if got := intersect(test.user, test.key); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}

func TestAPIKeySecretFormat(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		s, err := newAPIKeySecret()
		if err != nil {
			t.Fatal(err)
		}
		if len(s) != 4+43 || s[:4] != apiKeyPrefix || seen[s] {
			t.Fatalf("secret %q", s)
		}
		for _, c := range s[4:] {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_", c) {
				t.Fatalf("secret %q has %q", s, c)
			}
		}
		seen[s] = true
	}
}

func TestAPIKeyPrefixIsReserved(t *testing.T) {
	s := &Service{verifiers: map[string]Verifier{}}
	for _, p := range []string{"frk_", "frk_x", "f", "fr", "frk"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("RegisterVerifier(%q) did not panic", p)
				}
			}()
			s.RegisterVerifier(p, nil)
		}()
	}
}

func TestParsePermissions(t *testing.T) {
	got, err := parsePermissions(`["LIBRARY_READ","FROM_THE_FUTURE","PERMISSION_UNSPECIFIED"]`)
	if err != nil || !slices.Equal(got, []fractalv1.Permission{fractalv1.Permission_LIBRARY_READ}) {
		t.Errorf("%v %v", got, err)
	}
	if _, err := parsePermissions(`nonsense`); err == nil {
		t.Error("no error")
	}
}

func TestNormalisePreferences(t *testing.T) {
	prefs := func(resume, played int32) *fractalv1.UserPreferences {
		return &fractalv1.UserPreferences{ResumeThresholdPercent: resume, PlayedThresholdPercent: played}
	}
	for name, test := range map[string]struct {
		in, want *fractalv1.UserPreferences
		field    string
	}{
		"unset played becomes 90":      {prefs(0, 0), prefs(0, 90), ""},
		"resume 0 is kept":             {prefs(0, 50), prefs(0, 50), ""},
		"given values are kept":        {prefs(5, 80), prefs(5, 80), ""},
		"played must exceed resume":    {prefs(90, 90), nil, "p.playedThresholdPercent"},
		"resume of 99 passes 100":      {prefs(99, 100), prefs(99, 100), ""},
		"resume over 99":               {prefs(100, 100), nil, "p.resumeThresholdPercent"},
		"negative resume":              {prefs(-1, 90), nil, "p.resumeThresholdPercent"},
		"played over 100":              {prefs(2, 101), nil, "p.playedThresholdPercent"},
		"negative bitrate":             {&fractalv1.UserPreferences{MaxStreamingBitrateBps: -1}, nil, "p.maxStreamingBitrateBps"},
		"long language":                {&fractalv1.UserPreferences{InterfaceLanguage: string(make([]byte, 36))}, nil, "p.interfaceLanguage"},
		"unset resume with big played": {prefs(0, 100), prefs(0, 100), ""},
	} {
		in := proto.CloneOf(test.in)
		err := normalisePreferences("p", in)
		if test.field == "" {
			if err != nil || !proto.Equal(in, test.want) {
				t.Errorf("%s: %v, %v", name, in, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if got := err.Error(); len(got) < len(test.field) || got[:len(test.field)] != test.field {
			t.Errorf("%s: error %q does not name %s", name, got, test.field)
		}
	}
}

func TestValidatorFieldPaths(t *testing.T) {
	check := func(err error, field string) {
		t.Helper()
		if err == nil || len(err.Error()) < len(field) || err.Error()[:len(field)] != field {
			t.Errorf("error %v does not name %s", err, field)
		}
	}
	_, err := ValidateUsername("user.username", "")
	check(err, "user.username")
	check(ValidatePassword("newPassword", "x", 8), "newPassword")
	_, err = validateEmail("user.email", "nope")
	check(err, "user.email")
	_, err = validateDisplayName("user.displayName", string(make([]byte, 200)))
	check(err, "user.displayName")
}
