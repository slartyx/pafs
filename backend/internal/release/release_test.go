package release

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want Info
	}{
		{"Franky_Carbon-e_and_NaeTek-Title-(SUPDUB893)-WEB-2024-PTC",
			Info{Artist: "Franky Carbon-e and NaeTek", Title: "Title", Cat: "SUPDUB893", Source: "WEB", Year: 2024, Group: "PTC"}},
		// artist library names (rock/pop scene releases)
		{"Welle_Erdball-Der_Sinn_Des_Lebens-(1998)-AMOK_INT",
			Info{Artist: "Welle Erdball", Title: "Der Sinn Des Lebens", Year: 1998, Group: "AMOK_INT"}},
		{"Welle_Erdball-Nyntaendo-Schock-CDM-(1993)-AMOK",
			Info{Artist: "Welle Erdball", Title: "Nyntaendo-Schock", Source: "CDM", Year: 1993, Group: "AMOK"}},
		{"The_Verve-Urban_Hymns-1997-INT-DDZ",
			Info{Artist: "The Verve", Title: "Urban Hymns", Year: 1997, Group: "INT-DDZ"}},
		{"Underworld--Second_Toughest_in_the_Infants-CD1996-SPH",
			Info{Artist: "Underworld", Title: "Second Toughest in the Infants", Source: "CD", Year: 1996, Group: "SPH"}},
		{"thievery_corporation--dj-kicks-3LP1999-kW",
			Info{Artist: "thievery corporation", Title: "dj-kicks", Source: "LP", Year: 1999, Group: "kW"}},
		{"The_Prodigy-Fats_All_Folks-CDS-199x-EViGHET",
			Info{Artist: "The Prodigy", Title: "Fats All Folks", Source: "CDS", Group: "EViGHET"}},
		{"Yann.Tiersen.and.Bastard--Bastard-Tiersen-(1998)-diss",
			Info{Artist: "Yann Tiersen and Bastard", Title: "Bastard-Tiersen", Year: 1998, Group: "diss"}},
		{"The_Doors-Singles_Box_Japan_Edition-2013-14CDS-JUST",
			Info{Artist: "The Doors", Title: "Singles Box Japan Edition", Source: "CDS", Year: 2013, Group: "JUST"}},
		{"The_Doors-Live_In_Boston_1970-3CD-2007-SAW",
			Info{Artist: "The Doors", Title: "Live In Boston 1970", Source: "CD", Year: 2007, Group: "SAW"}},
		{"Underworld_-_Moaner_(eMission)",
			Info{Artist: "Underworld", Title: "Moaner (eMission)"}},
		{"Bonobo-Migration-(ZEN195)-WEB-2017-GRP",
			Info{Artist: "Bonobo", Title: "Migration", Cat: "ZEN195", Source: "WEB", Year: 2017, Group: "GRP"}},
		{"Some_Artist-Some_Album-ZEN123-CD-2019-XYZ",
			Info{Artist: "Some Artist", Title: "Some Album", Cat: "ZEN123", Source: "CD", Year: 2019, Group: "XYZ"}},
		{"VA-DJ-Kicks__Djrum-WEB-2026-GRP",
			Info{Artist: "Various Artists", Title: "DJ-Kicks Djrum", Source: "WEB", Year: 2026, Group: "GRP"}},
		{"Bonobo-Migration-WEB-2017-GRP",
			Info{Artist: "Bonobo", Title: "Migration", Source: "WEB", Year: 2017, Group: "GRP"}},
		{"Daft Punk - Discovery (2001)",
			Info{Artist: "Daft Punk", Title: "Discovery", Year: 2001}},
		// names as found in label libraries
		{"Basic_Channel--Octagon__Octaedre-(BC-07)-WEB-1994-SiBERiA",
			Info{Artist: "Basic Channel", Title: "Octagon Octaedre", Cat: "BC-07", Source: "WEB", Year: 1994, Group: "SiBERiA"}},
		{"Avus-Real-Promo_Vinyl-2004-MNS",
			Info{Artist: "Avus", Title: "Real", Source: "VINYL", Year: 2004, Group: "MNS"}},
		{"Avus-Furry_Hat-Promo_CDM-2007-USF",
			Info{Artist: "Avus", Title: "Furry Hat", Source: "CDM", Year: 2007, Group: "USF"}},
		{"Agustin_Vitale-Lets_Do_it_Baby-(BC2245)-WEB-2019-AFO",
			Info{Artist: "Agustin Vitale", Title: "Lets Do it Baby", Cat: "BC2245", Source: "WEB", Year: 2019, Group: "AFO"}},
		{"F.A.S._-_Superhighway-(MTRE003-Vinyl)-2005-DRUM",
			Info{Artist: "F.A.S.", Title: "Superhighway", Cat: "MTRE003", Source: "VINYL", Year: 2005, Group: "DRUM"}},
		{"Think_Mechanics-DIY_(Incl._Remixes)-(MOD010)-(WEB)-2009-iTS",
			Info{Artist: "Think Mechanics", Title: "DIY (Incl. Remixes)", Cat: "MOD010", Source: "WEB", Year: 2009, Group: "iTS"}},
		{"VA_-_Milkshake_EP_2_(MB011.2)-Vinyl-2008-TR",
			Info{Artist: "Various Artists", Title: "Milkshake EP 2 (MB011.2)", Cat: "MB011.2", Source: "VINYL", Year: 2008, Group: "TR"}},
		{"House_Vibe_Feat._Loleatta_Holloway-Stand_Up_(MMM8)-Vinyl-1998-NRG",
			Info{Artist: "House Vibe Feat. Loleatta Holloway", Title: "Stand Up (MMM8)", Cat: "MMM8", Source: "VINYL", Year: 1998, Group: "NRG"}},
		{"Piek_and_Efron-Una_Mirada_EP-C1LW026-WEB-2010-CopyCAT",
			Info{Artist: "Piek and Efron", Title: "Una Mirada EP", Cat: "C1LW026", Source: "WEB", Year: 2010, Group: "CopyCAT"}},
		{"Mute__and_Metazoo_-_M_Series_Part_2_(C1LW_011-6)-Vinyl-2007-TR",
			Info{Artist: "Mute and Metazoo", Title: "M Series Part 2 (C1LW 011-6)", Cat: "C1LW_011-6", Source: "VINYL", Year: 2007, Group: "TR"}},
		{"Some_Artist-Some_Title_(EP2)-WEB-2020-GRP",
			Info{Artist: "Some Artist", Title: "Some Title (EP2)", Source: "WEB", Year: 2020, Group: "GRP"}},
		{"VA-Warp-(Promo)-2006-ONe",
			Info{Artist: "Various Artists", Title: "Warp-(Promo)", Year: 2006, Group: "ONe"}},
		{"Markus_Lange-Ruhestorung_Plattenbau__Incl_Oxia_Remix-(CRAFT011)-Digital-2006-MPX_iNT",
			Info{Artist: "Markus Lange", Title: "Ruhestorung Plattenbau Incl Oxia Remix", Cat: "CRAFT011", Source: "DIGITAL", Year: 2006, Group: "MPX_iNT"}},
		{"2024-09", Info{Title: "2024-09"}},
		{"Ninja_Tune_(ZEN)", Info{Title: "Ninja Tune (ZEN)"}},
	}
	for _, c := range cases {
		if got := Parse(c.in); got != c.want {
			t.Errorf("Parse(%q)\n got  %+v\n want %+v", c.in, got, c.want)
		}
	}
}

func TestLabelFolder(t *testing.T) {
	l, c := LabelFolder("Superordinate_Dub_Waves_(SUPDUB)")
	if l != "Superordinate Dub Waves" || c != "SUPDUB" {
		t.Errorf("got %q %q", l, c)
	}
	l, c = LabelFolder("Kompakt")
	if l != "Kompakt" || c != "" {
		t.Errorf("got %q %q", l, c)
	}
}

func TestTagDirLabel(t *testing.T) {
	if l, ok := TagDirLabel("[ZS] - ( Label - Ninja Tune ) - [ZS]"); !ok || l != "Ninja Tune" {
		t.Errorf("got %q %v", l, ok)
	}
	if _, ok := TagDirLabel("[ZS] - ( 12F - 98.5MB - COMPLETE ) - [ZS]"); ok {
		t.Error("status dir must not be a label")
	}
}

func TestTagDirGenre(t *testing.T) {
	cases := map[string]string{
		"[ZS] - ( 85MB 5F - COMPLETE - House 2019 ) - [ZS]":       "House",
		"[ZS] - ( 43MB 3F - COMPLETE - Techno 2008 ) - [ZS]":      "Techno",
		"[ZS] - ( 12MB 2F - COMPLETE - Drum & Bass 2020 ) - [ZS]": "Drum & Bass",
		"[ZS] - ( 12MB 2F - COMPLETE - Electronic ) - [ZS]":       "Electronic",
	}
	for in, want := range cases {
		if g, ok := TagDirGenre(in); !ok || g != want {
			t.Errorf("TagDirGenre(%q) = %q, %v; want %q", in, g, ok, want)
		}
	}
	if _, ok := TagDirGenre("[ZS] - ( Label - Ninja Tune ) - [ZS]"); ok {
		t.Error("label dir is not a genre")
	}
}

func TestIsDisc(t *testing.T) {
	for _, s := range []string{"CD1", "cd 2", "Disc_3", "DISK-04", "Vinyl A"} {
		if !IsDisc(s) {
			t.Errorf("IsDisc(%q) = false", s)
		}
	}
	for _, s := range []string{"CDs", "Discovery", "2024-09"} {
		if IsDisc(s) {
			t.Errorf("IsDisc(%q) = true", s)
		}
	}
}

func TestNFOLabel(t *testing.T) {
	nfo := []byte("\xb3  Artist.....: Bonobo                Genre......: Electronic   \xb3\r\n" +
		"\xb3  Label......: Ninja Tune             Size.......: 98,5 MB      \xb3\r\n")
	if got := NFOLabel(nfo); got != "Ninja Tune" {
		t.Errorf("got %q", got)
	}
	if got := NFOLabel([]byte("Label: !K7 Records\n")); got != "!K7 Records" {
		t.Errorf("got %q", got)
	}
	if got := NFOLabel([]byte("Label ......... n/a\nLabel: Kompakt\n")); got != "Kompakt" {
		t.Errorf("got %q", got)
	}
	if got := NFOLabel([]byte("Labelcode: LC 12345\n")); got != "" {
		t.Errorf("label code must not match, got %q", got)
	}
}

func TestFolderNames(t *testing.T) {
	for in, want := range map[string]string{"The_Doors": "The Doors", "The_Clash_CLOSED": "The Clash", "The_Clash_CLOSED_": "The Clash"} {
		if got := ArtistFolder(in); got != want {
			t.Errorf("ArtistFolder(%q) = %q, want %q", in, got, want)
		}
	}
	if n, c := LabelFolder("Ninja_Tune_(ZEN)_CLOSED"); n != "Ninja Tune" || c != "ZEN" {
		t.Errorf("LabelFolder with _CLOSED: %q %q", n, c)
	}
	for in, want := range map[string]bool{"_CLOSED_": true, "CLOSED": true, "_CLOSED": true, "The_Clash_CLOSED": false, "Closed_Doors": false} {
		if IsClosedMarker(in) != want {
			t.Errorf("IsClosedMarker(%q) = %v", in, !want)
		}
	}
	g, ok := ZipscriptGenre("-[100%]-[12.10MB in 3 files with 3 tracks - Brit Pop 2006 214kbps VBR]-[race won by someone]-")
	if !ok || g != "Brit Pop" {
		t.Errorf("ZipscriptGenre = %q, %v", g, ok)
	}
	if _, ok := ZipscriptGenre("Approved_By_Someone"); ok {
		t.Error("not a zipscript dir")
	}
}
