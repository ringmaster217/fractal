package store

import (
	"crypto/rand"
	"regexp"
	"strings"
)

// Prefix says what kind of resource an ID names (spec section 1.3).
type Prefix string

// The prefixes of server-assigned IDs. Season IDs are season numbers and image
// IDs are content hashes, so neither has one here.
const (
	PrefixMovie           Prefix = "m_"
	PrefixTvShow          Prefix = "tv_"
	PrefixEpisode         Prefix = "ep_"
	PrefixPerson          Prefix = "p_"
	PrefixJob             Prefix = "j_"
	PrefixTask            Prefix = "t_"
	PrefixBatch           Prefix = "b_"
	PrefixUser            Prefix = "u_"
	PrefixSession         Prefix = "s_"
	PrefixAPIKey          Prefix = "ak_"
	PrefixSubtitle        Prefix = "sub_"
	PrefixMarker          Prefix = "mk_"
	PrefixWorker          Prefix = "w_"
	PrefixLease           Prefix = "l_"
	PrefixOperation       Prefix = "op_"
	PrefixPlaybackSession Prefix = "ps_"
	PrefixExport          Prefix = "ex_"
	PrefixImport          Prefix = "im_"
	PrefixStorageLocation Prefix = "sl_"
)

// NewID makes a random ID of 80 bits after the prefix.
func NewID(p Prefix) string {
	return string(p) + strings.ToLower(rand.Text()[:16])
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)

// ValidID reports whether id has the form of an ID, which client-assigned ones
// must. Words that a resource reserves are for it to check.
func ValidID(id string) bool { return idPattern.MatchString(id) }
