package cover

import "testing"

func TestTermMatchesResult(t *testing.T) {
	for _, c := range []struct {
		term, cand string
		want       bool
	}{
		{"ALF", "Alfred Adler Der Sinn des Lebens", false}, // whole words only
		{"ALF", "ALF Folge 1: Hallo, da bin ich", true},
		{"Ralf", "Alfred Adler", false},
		{"Sebastian Fitzek Passagier 23", "Sebastian Fitzek Passagier 23", true},
		{"Fitzek", "Fitzeks Thriller", true}, // 5+ letters may start a longer word
		{"Arno Strobel Offline", "Arno Strobel Fake", true},
		{"Arno Strobel Offline", "Strobel Kochbuch", false}, // one of three words
		{"ab", "ab", false}, // no word of 3+ letters
		{"Unicorn Academy", "", false},
	} {
		if got := termMatchesResult(c.term, c.cand); got != c.want {
			t.Errorf("termMatchesResult(%q, %q) = %v, want %v", c.term, c.cand, got, c.want)
		}
	}
}
