package api

import "testing"

// The rules that turn a report into a listening position.
func TestNextProgress(t *testing.T) {
	const min = 60_000
	id := func(v int64) *int64 { return &v }
	at := func(track, pos, before int64, finished bool) *BookProgress {
		return &BookProgress{TrackID: id(track), PositionMs: pos, ElapsedMs: before + pos, Finished: finished}
	}
	for _, c := range []struct {
		name       string
		old        *BookProgress
		track, pos int64
		dur        int64
		before     int64
		last       bool
		ended      bool
		mode       progressMode
		wantPos    int64
		wantDone   bool
		wantOK     bool
	}{
		{"heartbeat", nil, 2, 2 * min, 10 * min, 10 * min, false, false, progressExact, 2 * min, false, true},
		{"position past the end is the end", nil, 2, 11 * min, 10 * min, 10 * min, false, false, progressExact, 10 * min, false, true},
		{"a chapter ended, not the last", nil, 2, 9 * min, 10 * min, 10 * min, false, true, progressExact, 10 * min, false, true},
		{"the last track ended", nil, 3, 10*min - 400, 10 * min, 20 * min, true, true, progressExact, 10 * min, true, true},
		{"last track, 5 s before the end", nil, 3, 10*min - 5000, 10 * min, 20 * min, true, false, progressExact, 10*min - 5000, true, true},
		{"last track, 20 s before the end", nil, 3, 10*min - 20_000, 10 * min, 20 * min, true, false, progressExact, 10*min - 20_000, false, true},
		{"late pause after the end keeps finished", at(3, 10*min, 20*min, true), 3, 10*min - 20_000, 10 * min, 20 * min, true, false, progressExact, 10*min - 20_000, true, true},
		{"listening again un-finishes", at(3, 10*min, 20*min, true), 3, 2 * min, 10 * min, 20 * min, true, false, progressExact, 2 * min, false, true},
		{"from the start un-finishes", at(3, 10*min, 20*min, true), 1, 0, 10 * min, 0, false, false, progressExact, 0, false, true},
		{"length not known: only the end counts", nil, 3, 5 * min, 0, 20 * min, true, false, progressExact, 5 * min, false, true},
		{"length not known, ended", nil, 3, 5 * min, 0, 20 * min, true, true, progressExact, 5 * min, true, true},

		{"now playing, a new track", at(1, 3*min, 0, false), 2, 0, 10 * min, 10 * min, false, false, progressStarted, 0, false, true},
		{"now playing, the same track keeps the position", at(2, 3*min, 10*min, false), 2, 0, 10 * min, 10 * min, false, false, progressStarted, 3 * min, false, true},
		{"now playing, the first report", nil, 1, 0, 10 * min, 0, false, false, progressStarted, 0, false, true},

		{"scrobble, the same track", at(2, 3*min, 10*min, false), 2, 0, 10 * min, 10 * min, false, false, progressScrobbled, 3 * min, false, true},
		{"scrobble, a later track", at(1, 3*min, 0, false), 2, 0, 10 * min, 10 * min, false, false, progressScrobbled, 0, false, true},
		{"scrobble, an earlier track reported late", at(2, 3*min, 10*min, false), 1, 0, 10 * min, 0, false, false, progressScrobbled, 0, false, false},
		{"scrobble on a long last track after 4 minutes", at(3, 0, 20*min, false), 3, 0, 60 * min, 20 * min, true, false, progressScrobbled, 0, false, true},
		{"scrobble on a long last track near its end", at(3, 52*min, 20*min, false), 3, 0, 60 * min, 20 * min, true, false, progressScrobbled, 52 * min, true, true},
		{"scrobble on a long last track at 80 %", at(3, 48*min, 20*min, false), 3, 0, 60 * min, 20 * min, true, false, progressScrobbled, 48 * min, false, true},
		{"scrobble on a short last track", at(2, 3*min, 10*min, false), 3, 0, 4 * min, 20 * min, true, false, progressScrobbled, 0, true, true},
		{"scrobble on a one file book, first report", nil, 1, 0, 8 * 60 * min, 0, true, false, progressScrobbled, 0, false, true},
		{"scrobble on a short track that is not the last", nil, 1, 0, 2 * min, 0, false, false, progressScrobbled, 0, false, true},

		{"bookmark deleted: back to the start of the chapter", at(2, 3*min, 10*min, false), 2, 0, 10 * min, 10 * min, false, false, progressRewind, 0, false, true},
		{"bookmark of another track deleted", at(2, 3*min, 10*min, false), 1, 0, 10 * min, 0, false, false, progressRewind, 0, false, false},
		{"bookmark deleted, no position yet", nil, 1, 0, 10 * min, 0, false, false, progressRewind, 0, false, false},
	} {
		pos, done, ok := nextProgress(c.old, c.track, c.pos, c.dur, c.before, c.last, c.ended, c.mode)
		if pos != c.wantPos || done != c.wantDone || ok != c.wantOK {
			t.Errorf("%s: pos %d finished %v ok %v, want %d %v %v", c.name, pos, done, ok, c.wantPos, c.wantDone, c.wantOK)
		}
	}
}

func TestBookSeries(t *testing.T) {
	for _, c := range []struct {
		dir, artist, title string
		wantDisp, wantKey  string
	}{
		{
			"Die_drei_Fragezeichen_-_045_-_Botschaft_aus_der_Unterwelt-(WEB)-DE-2020-GRP",
			"Die drei ???",
			"045 - Botschaft aus der Unterwelt",
			"Die drei ???", "diedreifragezeichen",
		},
		{
			"Alfred_Hitchcock_-_Die_drei_Fragezeichen_-_012_-_Der_seltsame_Wecker-DE-2001-GRP",
			"Alfred Hitchcock",
			"Die drei ??? - 012 - Der seltsame Wecker",
			"Die drei ???", "diedreifragezeichen",
		},
		{
			"Die_drei_Fragezeichen_Kids-F089-Im_Geistergarten-DE-2022-GRP",
			"Die drei ???",
			"Folge 89 - Im Geistergarten",
			"Die drei ??? Kids", "diedreifragezeichenkids",
		},
		{
			"Die.drei.Fragezeichen.Folge.135.Fluch.des.Piraten.Hoerspiel",
			"",
			"",
			"Die drei ???", "diedreifragezeichen",
		},
		{
			"TKKG-002-Der_blinde_Hellseher-DE-2005-GRP",
			"Stefan Wolf",
			"002 - Der blinde Hellseher",
			"TKKG", "tkkg",
		},
		{
			"TKKG_Junior_-_015_-_Giftige_Schokolade-DE-2021-GRP",
			"TKKG Junior",
			"015 - Giftige Schokolade",
			"TKKG Junior", "tkkgjunior",
		},
		{
			"Geisterjaeger_John_Sinclair_-_F120_-_Das_Horror-Schloss-DE-2018-GRP",
			"Jason Dark",
			"Folge 120 - Das Horror-Schloss",
			"John Sinclair", "johnsinclair",
		},
		{
			"John_Sinclair_Classics_-_010_-_Das_Leichenhaus-DE-2012-GRP",
			"Jason Dark",
			"Classics 010",
			"John Sinclair Classics", "johnsinclairclassics",
		},
		{
			"Perry_Rhodan_-_Silber_Edition_042_-_Die_Zeitpolizei-DE-2015-GRP",
			"Perry Rhodan",
			"Silber Edition 42",
			"Perry Rhodan", "perryrhodan",
		},
		{
			"Terry_Pratchett_-_Scheibenwelt_-_Gevatter_Tod-DE-2005-GRP",
			"Pratchett, Terry",
			"Scheibenwelt - Gevatter Tod",
			"Terry Pratchett", "terrypratchett",
		},
		{
			"Peer_Augustinski_liest_Terry_Pratchett_-_Total_verhext-DE-2007-GRP",
			"Peer Augustinski",
			"Total verhext",
			"Terry Pratchett", "terrypratchett",
		},
		{
			"Sebastian_Fitzek-Der_Seelenbrecher-DE-2010-GRP",
			"Fitzek, Sebastian, Thriller, Krimi, Hörbücher",
			"Der Seelenbrecher",
			"Sebastian Fitzek", "sebastianfitzek",
		},
		{
			"Der_kleine_Hui_Buh_-_005_-_Schatzjagd-DE-2019-GRP",
			"Der kleine Hui Buh",
			"005 - Schatzjagd",
			"Der kleine Hui Buh", "derkleinehuibuh",
		},
		{
			"Hui_Buh_-_015_-_Im_dunklen_Schloss-DE-2019-GRP",
			"Hui Buh Neue Welt",
			"015 - Im dunklen Schloss",
			"Hui Buh Neue Welt", "huibuhneuewelt",
		},
		{
			"Insel-Krimi-F03_Eisenhut_Und_Sylter_Spitze-Audiobook-DE-2018-VOiCE",
			"Insel-Krimi",
			"F03 Eisenhut Und Sylter Spitze",
			"Insel-Krimi", "inselkrimi",
		},
		{
			"BLITZ_Hoerbuecher_-_Zwischen_Apachen_und_Comanchen-Audiobook-WEB-DE-2020-AUDiAL",
			"BLITZ Hörbücher",
			"Zwischen Apachen und Comanchen",
			"BLITZ Hörbücher", "blitzhoerbuecher",
		},
		{
			"Mark_Dawson-Der_Dschungel-ABOOK-DE-WEB-2026-FLUiD",
			"Mark Dawson Thriller, Krimi und Thriller Hörbücher, Hörbuch Bestseller",
			"Der Dschungel",
			"Mark Dawson", "markdawson",
		},
	} {
		disp, key := bookSeries(c.dir, c.artist, c.title)
		if disp != c.wantDisp || key != c.wantKey {
			t.Errorf("bookSeries(%q, %q, %q) = (%q, %q), want (%q, %q)",
				c.dir, c.artist, c.title, disp, key, c.wantDisp, c.wantKey)
		}
	}
}

func TestEpisodeNum(t *testing.T) {
	for _, c := range []struct {
		dir, title string
		want       int
	}{
		{"Die_drei_Fragezeichen_-_045_-_Botschaft_aus_der_Unterwelt-DE-2020", "", 45},
		{"Die_drei_Fragezeichen_Kids-F089-Im_Geistergarten-DE-2022", "", 89},
		{"Die.drei.Fragezeichen.Folge.135.Fluch.des.Piraten", "", 135},
		{"Perry_Rhodan-SE042-Die_Zeitpolizei-DE-2015", "", 42},
		{"TKKG-002-Der_blinde_Hellseher-DE-2005", "", 2},
		{"Terry_Pratchett_-_Der_fuenfte_Elefant_(Scheibenwelt_24)-DE-2008", "", 24},
		{"Terry_Pratchett-Gevatter_Tod-DE-2005-GRP", "Gevatter Tod", 0},
		{"Jules_Verne-20000_Meilen_unter_dem_Meer-DE-2010", "", 0},
		{"Offenbarung 23_-_Sonderfolge_Coronavirus_COVID-19_und_die_Welt_danach", "", 0},
	} {
		if got := episodeNum(c.dir, c.title); got != c.want {
			t.Errorf("episodeNum(%q, %q) = %d, want %d", c.dir, c.title, got, c.want)
		}
	}
}

// Names and titles only count with their specific cues; genre fields also with the broad words.
func TestClassifyAudiobookGenre(t *testing.T) {
	for _, c := range []struct{ in, field, name string }{
		{"Das geheime Wissen der Ahnen", "Sachbuch & Ratgeber", ""},
		{"Schlechte Gesellschaft", "Sachbuch & Ratgeber", ""},
		{"Erinnerungen", "Biografie", ""},
		{"Der ultimative Ratgeber für alles", "Sachbuch & Ratgeber", "Sachbuch & Ratgeber"},
		{"Neuromancer", "", ""}, // "roman" only at a word start
		{"Kinderlieder", "Kinder & Jugend", "Kinder & Jugend"},
		{"Krimis & Thriller|Thriller", "Thriller", "Thriller"},
		{"Krimis & Thriller", "Krimi", "Thriller"}, // a name: the word counts
		{"Captain Future", "Sci-Fi", "Sci-Fi"},
		{"Speech", "", ""},
	} {
		if got := classifyAudiobookGenre(c.in); got != c.field {
			t.Errorf("classifyAudiobookGenre(%q) = %q, want %q", c.in, got, c.field)
		}
		if got := classifyBookName(c.in); got != c.name {
			t.Errorf("classifyBookName(%q) = %q, want %q", c.in, got, c.name)
		}
	}
	for _, g := range []string{"Speech", "Speech 2006", "Hrspiel", "Hörbüch", "Trip-Hop 0000", "Unknown 0000", "Hörspiel", "Pop"} {
		if !isBogusAudiobookGenre(g) {
			t.Errorf("isBogusAudiobookGenre(%q) = false", g)
		}
	}
	for _, g := range []string{"Krimi", "Mystery", "Sachbuch & Ratgeber"} {
		if isBogusAudiobookGenre(g) {
			t.Errorf("isBogusAudiobookGenre(%q) = true", g)
		}
	}
}

// The cases that went wrong in 0.5.9: a stored genre is never a source, a title word does not decide
// a series, the series majority and known series do.
func TestDecideBookGenres(t *testing.T) {
	row := func(name, artist, stored, tags string) *bookGenreRow {
		return &bookGenreRow{name: name, artist: artist, stored: stored, tags: tags}
	}
	rows := []*bookGenreRow{
		row("ALF_-_F01_-_Hallo_Da_Bin_Ich-TAPE-DE-1988-GRP", "ALF", "Sachbuch & Ratgeber", "Speech"),
		row("5_Geschwister_-_F01_Auf_Der_Abenteuerburg-AUDiOBOOK-DE-2006-GRP", "5 Geschwister", "Abenteuer", "Speech"),
		row("5_Geschwister_-_F03_Im_unheimlichen_Schloss-AUDiOBOOK-DE-2006-GRP", "5 Geschwister", "Sachbuch & Ratgeber", "Speech"),
		row("Arno_Strobel-Die_APP-Sie_Kennen_Dich_Sie_Wissen_Wo_Du_Wohnst-MP3CD-DE-2020-GRP", "Arno Strobel", "Sachbuch & Ratgeber", "Speech"),
		row("Arno_Strobel-Offline-MP3CD-DE-2019-GRP", "Arno Strobel", "Sachbuch & Ratgeber", "Speech"),
		row("Captain_Future-F12_Das_Geheime_Wissen_Der_Ahnen-Audiobook-DE-2015-GRP", "Captain Future", "Sachbuch & Ratgeber", "Speech"),
		row("Dieter_Nuhr-Der_ultimative_Ratgeber_fuer_alles-4CD-DE-2011-GRP", "Dieter Nuhr", "Sachbuch & Ratgeber", "Speech"),
		row("Dieter_Nuhr-Kein_Scherz-2CD-DE-2019-GRP", "Dieter Nuhr", "Sachbuch & Ratgeber", "Speech"),
		row("Dieter_Nuhr_-_Www.Nuhr.De-2000-GRP", "Dieter Nuhr", "Comedy & Humor", "Comedy"),
		row("Jane_Doe-A_Quiet_Case-WEB-2020-GRP", "Jane Doe", "Sachbuch & Ratgeber", "Mystery"),
		row("John_Roe-Unknown_Book-WEB-2019-GRP", "John Roe", "Sachbuch & Ratgeber", "Speech"),
	}
	decideBookGenres(rows, false, nil)
	want := []string{"Kinder & Jugend", "Kinder & Jugend", "Kinder & Jugend", "Thriller", "Thriller", "Sci-Fi",
		"Comedy & Humor", "Comedy & Humor", "Comedy & Humor", "Mystery", ""}
	for i, r := range rows {
		if r.genre != want[i] || r.pending {
			t.Errorf("%s: genre %q (pending %v), want %q", r.name, r.genre, r.pending, want[i])
		}
	}

	// online on: a book without any cue waits for iTunes, an asked one takes its answer
	open := row("John_Roe-Unknown_Book-WEB-2019-GRP", "John Roe", "Krimi", "Speech")
	asked := row("John_Roe-Other_Book-WEB-2019-GRP", "John Roe", "", "Speech")
	asked.asked, asked.online = true, "Sci-Fi und Fantasy"
	nothing := row("John_Roe-Third_Book-WEB-2019-GRP", "John Roe", "Krimi", "Speech")
	nothing.asked = true
	decideBookGenres([]*bookGenreRow{open, asked, nothing}, true, nil)
	if !open.pending || open.genre != "" {
		t.Errorf("not asked yet: genre %q, pending %v", open.genre, open.pending)
	}
	if asked.genre != "Sci-Fi" || asked.pending {
		t.Errorf("asked: genre %q, pending %v", asked.genre, asked.pending)
	}
	if nothing.genre != "" || nothing.pending {
		t.Errorf("asked, nothing found: genre %q, pending %v", nothing.genre, nothing.pending)
	}
}

func TestBookSeriesArtistDash(t *testing.T) {
	disp, key := bookSeries("Dieter_Nuhr-Die_Rettung_der_Welt_-_Meine_Autobiografie-ABOOK-WEB-DE-2017-GRP", "Dieter Nuhr", "")
	if disp != "Dieter Nuhr" || key != "dieternuhr" {
		t.Errorf("bookSeries = (%q, %q), want (Dieter Nuhr, dieternuhr)", disp, key)
	}
}

// A genre set by hand wins over everything else, for the whole series.
func TestDecideBookGenresManual(t *testing.T) {
	rows := []*bookGenreRow{
		{name: "Captain_Future-F01_Erde_In_Gefahr-DE-2015-GRP", artist: "Captain Future", tags: "Thriller"},
		{name: "Captain_Future-F02_Der_Weg_Zum_Mond-DE-2015-GRP", artist: "Captain Future", tags: "Speech"},
	}
	decideBookGenres(rows, false, map[string]string{"captainfuture": "Abenteuer"})
	for _, r := range rows {
		if r.genre != "Abenteuer" || r.level != 5 {
			t.Errorf("%s: %q level %d, want Abenteuer by hand", r.name, r.genre, r.level)
		}
	}
}
