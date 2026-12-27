package api_test

import "testing"

func TestPrefs(t *testing.T) {
	e := setup(t)
	e.json("PUT", "/api/me/prefs", map[string]string{"theme": "oled-black"}, 401, nil)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	type prefs struct {
		Theme     string `json:"theme"`
		DarkTheme string `json:"darkTheme"`
		Quality   string `json:"quality"`
	}
	var me struct {
		Prefs prefs `json:"prefs"`
	}
	e.json("GET", "/api/auth/me", nil, 200, &me)
	if me.Prefs != (prefs{}) {
		t.Fatalf("new user: %+v", me.Prefs)
	}
	e.json("PUT", "/api/me/prefs", map[string]string{"theme": "oled-black", "darkTheme": "oled-black"}, 200, nil)
	e.json("PUT", "/api/me/prefs", map[string]string{"quality": "opus128"}, 200, nil) // other fields stay
	e.json("GET", "/api/auth/me", nil, 200, &me)
	if me.Prefs != (prefs{"oled-black", "oled-black", "opus128"}) {
		t.Fatalf("after put: %+v", me.Prefs)
	}
	for _, bad := range []map[string]string{{"theme": "neon"}, {"quality": "flac"}, {"darkTheme": "paper-light"}} {
		e.json("PUT", "/api/me/prefs", bad, 400, nil)
	}
	e.json("PUT", "/api/me/prefs", map[string]string{"quality": ""}, 200, nil) // cleared
	me.Prefs = prefs{}
	e.json("GET", "/api/auth/me", nil, 200, &me)
	if me.Prefs.Quality != "" || me.Prefs.Theme != "oled-black" {
		t.Fatalf("after clear: %+v", me.Prefs)
	}
}
