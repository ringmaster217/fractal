package transfer

// The records of an archive. Configuration (settings, libraries, storage
// locations, profiles) is the protojson of the API's own messages; these are
// the rest. Times are Unix microseconds.

// FormatVersion is the format this server writes and reads.
const FormatVersion = "mediaserver-export-1"

type manifest struct {
	FormatVersion      string           `json:"formatVersion"`
	CreateTime         int64            `json:"createTime"`
	Scopes             []string         `json:"scopes"`
	IncludeCredentials bool             `json:"includeCredentials"`
	RecordCounts       map[string]int64 `json:"recordCounts"`
}

// itemRecord says which file an item ID was.
type itemRecord struct {
	ID      string `json:"id"`
	Movie   bool   `json:"movie,omitempty"`
	Library string `json:"library"`
	Path    string `json:"path"`             // below its library directory, with "/"
	TmdbID  int64  `json:"tmdbId,omitempty"` // of the movie, or of the episode's show
	ShowID  string `json:"showId,omitempty"`
	Season  int    `json:"season,omitempty"`
	Episode int    `json:"episode,omitempty"`
}

type showRecord struct {
	ID      string `json:"id"`
	Library string `json:"library"`
	TmdbID  int64  `json:"tmdbId,omitempty"`
	Title   string `json:"title"`
}

type apiKeyRecord struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Permissions string `json:"permissions"`
	Prefix      string `json:"prefix"`
	SecretHash  string `json:"secretHash"`
	ExpireTime  *int64 `json:"expireTime,omitempty"`
	CreateTime  int64  `json:"createTime"`
}

type userRecord struct {
	ID          string         `json:"id"`
	Username    string         `json:"username"`
	DisplayName string         `json:"displayName"`
	Email       string         `json:"email,omitempty"`
	Role        int32          `json:"role"`
	Overrides   string         `json:"permissionOverrides"`
	LibraryIDs  string         `json:"libraryIds"`
	Enabled     bool           `json:"enabled"`
	Preferences string         `json:"preferences"`
	Streams     int32          `json:"maxConcurrentStreams,omitempty"`
	Password    string         `json:"passwordHash,omitempty"`
	APIKeys     []apiKeyRecord `json:"apiKeys,omitempty"`
}

type watchRecord struct {
	UserID          string `json:"userId"`
	Username        string `json:"username"`
	ItemID          string `json:"itemId,omitempty"`
	ShowID          string `json:"showId,omitempty"`
	Position        int64  `json:"position,omitempty"`
	Played          bool   `json:"played,omitempty"`
	PlayCount       int64  `json:"playCount,omitempty"`
	Counted         bool   `json:"counted,omitempty"`
	Favorite        bool   `json:"favorite,omitempty"`
	AudioLanguage   string `json:"audioLanguageCode,omitempty"`
	SubtitleTrackID string `json:"subtitleTrackId,omitempty"`
	Subtitles       bool   `json:"subtitlesEnabled,omitempty"`
	ProfileID       string `json:"lastProfileId,omitempty"`
	DeviceID        string `json:"lastDeviceId,omitempty"`
	DeviceName      string `json:"lastDeviceName,omitempty"`
	FirstPlayed     *int64 `json:"firstPlayedTime,omitempty"`
	LastPlayed      *int64 `json:"lastPlayedTime,omitempty"`
	PlayedTime      *int64 `json:"playedTime,omitempty"`
	UpdateTime      int64  `json:"updateTime"`
}

type subtitleRecord struct {
	ID          string  `json:"id"`
	ItemID      string  `json:"itemId"`
	Language    string  `json:"languageCode"`
	Label       string  `json:"displayLabel,omitempty"`
	Format      int32   `json:"format"`
	Origin      int32   `json:"origin"`
	Stream      int32   `json:"sourceStreamIndex,omitempty"`
	Sidecar     string  `json:"sidecarName,omitempty"`
	SourceSize  int64   `json:"sourceSize,omitempty"`
	SourceMtime int64   `json:"sourceMtime,omitempty"`
	Forced      bool    `json:"isForced,omitempty"`
	Hearing     bool    `json:"isHearingImpaired,omitempty"`
	Default     bool    `json:"isDefault,omitempty"`
	Enabled     bool    `json:"enabled"`
	OffsetUs    int64   `json:"offsetUs,omitempty"`
	Rate        float64 `json:"rateFactor"`
	AnchorUs    int64   `json:"anchorUs,omitempty"`
	SyncState   int32   `json:"syncState"`
	Cues        int32   `json:"cueCount"`
	Encoding    string  `json:"characterEncoding"`
	FirstCueUs  int64   `json:"firstCueUs"`
	LastCueUs   int64   `json:"lastCueUs"`
	CreateTime  int64   `json:"createTime"`
}

type markerRecord struct {
	ItemID     string  `json:"itemId"`
	Type       int32   `json:"type"`
	StartUs    int64   `json:"startUs"`
	EndUs      int64   `json:"endUs"`
	SkipToUs   *int64  `json:"skipToUs,omitempty"`
	Source     int32   `json:"source"`
	Confidence float64 `json:"confidence,omitempty"`
	Enabled    bool    `json:"enabled"`
}

// row is a row of a table whose columns are copied as they are: catalog
// metadata, worker configuration and job history.
type row = map[string]any

type jobRecord struct {
	Job   row   `json:"job"`
	Tasks []row `json:"tasks"`
}

type metadataRecord struct {
	ID     string `json:"id"` // of the item or show
	Season *int   `json:"season,omitempty"`
	Values row    `json:"values"`
}
