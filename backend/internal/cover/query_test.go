package cover

import "testing"

func TestCleanTitle(t *testing.T) {
	for _, c := range []struct {
		in   string
		drop []string
		want string
	}{
		{"Hydro-(Shitkatapult)", []string{"Shitkatapult", "STRIKE"}, "Hydro"},
		{"Hydro Vinyl", []string{"Shitkatapult"}, "Hydro"},
		{"Multifunktionsebene_-_Tttrial_And_Error_-_Duplex", nil, "Multifunktionsebene-Tttrial And Error-Duplex"},
		{"Homogenic (Remastered)", nil, "Homogenic (Remastered)"},
		{"Fabric 101 (FABRIC101)", []string{"fabric", "FABRIC101"}, "Fabric 101"},
		{"Some Title (Retail) CD", nil, "Some Title"},
		{"Vinyl", nil, "Vinyl"}, // nothing would be left
		{"Selected Ambient Works 85-92", nil, "Selected Ambient Works 85-92"},
	} {
		if got := CleanTitle(c.in, c.drop...); got != c.want {
			t.Errorf("CleanTitle(%q, %v) = %q, want %q", c.in, c.drop, got, c.want)
		}
	}
}
