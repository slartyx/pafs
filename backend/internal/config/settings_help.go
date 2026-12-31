package config

// details: the longer explanation of a setting, shown when the pointer rests on it (the short
// help stays on the page). Keys without one show their short help only.
var details = map[string]string{
	"DOWNLOAD_MB_PER_SEC": "How fast a download may read from the music share, in megabytes per second. Lower it to spare a weak share or disk; " +
		"only one download runs at a time on the whole server anyway. 0 removes the limit. Takes effect for the next read.",
	"DOWNLOAD_MAX_TRACKS": "How many single tracks one user may download within an hour. The download past this number is refused and the user " +
		"gets a download ban (see download_ban). Admins are never limited. 0 = no limit.",
	"DOWNLOAD_MAX_RELEASES": "How many releases (zip downloads) one user may download within an hour before the ban. Admins are never limited. 0 = no limit.",
	"DOWNLOAD_MAX_GB":       "How many gigabytes one user may download within a day (tracks and zips together) before the ban. 0 = no limit.",
	"DOWNLOAD_BAN": "How long a user who went past a limit cannot download, e.g. 24h or 90m (days as hours: a week is 168h). " +
		"Admins can lift a ban early under settings > users. 0 = refuse the download but never ban.",
	"COVER_ONLINE": "Where covers are looked up when a release has none on the share: true = all sources (musicbrainz, deezer, itunes, discogs) in this order, " +
		"false = no online search, or your own list like musicbrainz,deezer. Only artist, album name and catalog number are sent. " +
		"Also used by 'other covers' in the cover view.",
	"COVER_DISCOGS_TOKEN": "Personal access token of a Discogs account: discogs.com > settings > developers > generate new token. " +
		"Without it Discogs is skipped as a cover source and for label facts and logos. Use the test button to check it before or after saving.",
	"INFO_ONLINE": "The 'about' line of the release view: date, label, genres, links and an intro for album and artist from MusicBrainz and the " +
		"English Wikipedia (Last.fm with a key), and the same for labels (label folders and label pages) with their logo from Wikidata or Discogs (with a token). " +
		"Fetched once when a release or label is first shown, kept for 30 days. Off: nothing is asked.",
	"LASTFM_KEY": "API key of a Last.fm API account (last.fm/api/account/create). Used for the album and artist intros Wikipedia has none of. " +
		"Without it Last.fm is not asked. Use the test button to check it.",
	"SCAN_INTERVAL_QUICK": "How often the quick scan runs on its own, e.g. 6h. It finds new and removed releases, and changed ones that are younger than 30 days. " +
		"Counted from the last scan of all libraries; during the ai analysis it waits. " +
		"0 = only when started by hand. The scan reads the music shares, so keep it rare on a weak share.",
	"SCAN_INTERVAL_FULL": "How often a full scan runs on its own, e.g. 168h for once a week. It also checks the date of every known release and reads the changed ones. " +
		"0 = never on its own. Every single file (also changed tags) is only compared by the complete scan, started by hand.",
	"SCAN_MAX_FILES_PER_SEC": "Brake for the scan: at most this many audio files have their tags read per second. Protects a weak share or a failing disk. " +
		"0 = as fast as it goes. Applies from the next scan.",
	"SCAN_IO_TIMEOUT": "Longest wait for one access to the share (listing a dir, reading a file). A slower one is skipped and counted as hung. " +
		"Also used by covers, nfo and downloads. E.g. 1m.",
	"SCAN_MAX_HUNG": "The scan gives up after this many accesses that ran into the IO timeout: the share is probably not responding. " +
		"Nothing is deleted after read errors. 0 = never give up. Applies from the next scan.",
	"SCAN_DIR_CONCURRENCY": "How many dirs the scan lists at the same time. More is faster on a good network share (16-32), fewer spares a weak one. Applies from the next scan.",
	"SCAN_TAG_WORKERS":     "How many audio files have their tags read at the same time. Applies from the next scan.",
	"SCAN_ON_START":        "Scan when the server starts: off, quick or full. Environment only.",
	"HIDE_DIRS":            "Dirs whose names match this regular expression are not shown and not scanned (zipscript dirs, recycle bins, ...). Environment only.",
	"DATABASE_URL":         "Where the PostgreSQL database is. The password is not shown. Environment only.",
	"LISTEN_ADDR":          "Address and port the server listens on. Environment only (a change needs a restart).",
	"CACHE_DIR":            "Local folder for scaled covers, thumbnails and the nfo cache, so the shares are read once per cover. Environment only.",
	"AUTH_MODE":            "users = login with user accounts, none = no login at all (LAN only!). Environment only.",
	"ALLOWED_HOSTS": "Only with auth_mode none: host names under which the server may be opened, besides addresses, single names (nas) and " +
		"names ending in .local, .lan, .internal, .home.arpa. Keeps websites from using the server through a browser in the network. Environment only.",
	"TRANSCODE_MAX": "How many ffmpeg processes may convert audio for playback at the same time. Environment only.",
	"EMBED_AUTO": "On: the server analyses every track without a vector by itself, but only in the allowed hours (embed_hours), " +
		"night after night until all are done; a scan has priority. Switched by start / stop under settings > ai search.",
	"EMBED_PER_SEC": "How many 30 s audio excerpts (about 1 MB each) the analysis reads from the share per second. " +
		"The model needs about 0.7 s per track anyway, so more than 2 gains little; lower it to spare a weak share. Applies from the next run.",
	"EMBED_HOURS": "Hours in which the analysis may read from the shares, e.g. 1-7 = 01:00 to 06:59, 22-6 over midnight. " +
		"A run stops at the end of the window and goes on in the next one. Empty = any time. Applies from the next run.",
	"EMBED_URL": "Address of the embedder service for the ai sound search; empty = ai search off. Environment only.",
}

// testable: the settings with a test button (an API key tried with its service).
var testable = map[string]bool{"COVER_DISCOGS_TOKEN": true, "LASTFM_KEY": true}
