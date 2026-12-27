package api_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"testing"
)

func TestPlays(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)
	e.json("POST", "/api/admin/users", map[string]any{"username": "anna", "password": "anna-password", "isAdmin": false}, 201, nil)
	jar, _ := cookiejar.New(nil)
	anna := &env{t: t, pool: e.pool, sc: e.sc, srv: e.srv, client: &http.Client{Jar: jar}, root: e.root}
	anna.json("POST", "/api/auth/login", map[string]string{"username": "anna", "password": "anna-password"}, 200, nil)

	var ids []int64
	rows, _ := e.pool.Query(ctx, `SELECT id FROM tracks ORDER BY id LIMIT 3`)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	a, b, c := ids[0], ids[1], ids[2]

	var counted struct {
		Counted bool `json:"counted"`
	}
	e.json("POST", "/api/plays", map[string]any{"trackId": a}, 201, &counted)
	if !counted.Counted {
		t.Fatal("first play not counted")
	}
	e.json("POST", "/api/plays", map[string]any{"trackId": a}, 201, &counted)
	if counted.Counted {
		t.Fatal("same track within a minute counted twice")
	}
	e.json("POST", "/api/plays", map[string]any{"trackId": 99999999}, 201, &counted)
	if counted.Counted {
		t.Fatal("unknown track counted")
	}
	e.json("POST", "/api/plays", map[string]any{"trackId": b}, 201, nil)
	// older plays: track a twice more 10 days ago, c once 40 days ago (tester); anna plays c 4 times
	e.pool.Exec(ctx, `INSERT INTO plays (user_id, track_id, played_at) SELECT id, $1, now() - interval '10 days' FROM users WHERE username = 'tester'`, a)
	e.pool.Exec(ctx, `INSERT INTO plays (user_id, track_id, played_at) SELECT id, $1, now() - interval '10 days' FROM users WHERE username = 'tester'`, a)
	e.pool.Exec(ctx, `INSERT INTO plays (user_id, track_id, played_at) SELECT id, $1, now() - interval '40 days' FROM users WHERE username = 'tester'`, c)
	for range 4 {
		e.pool.Exec(ctx, `INSERT INTO plays (user_id, track_id, played_at) SELECT id, $1, now() - interval '2 days' FROM users WHERE username = 'anna'`, c)
	}

	type tr struct {
		ID       int64   `json:"id"`
		PlayedAt *string `json:"playedAt"`
		Plays    *int64  `json:"plays"`
		UserID   *int64  `json:"userId"`
		UserName *string `json:"userName"`
	}
	var recent []tr
	e.json("GET", "/api/plays/recent", nil, 200, &recent)
	if len(recent) != 5 || recent[0].ID != b || recent[1].ID != a || recent[0].PlayedAt == nil || recent[0].UserID == nil || recent[0].UserName == nil || *recent[0].UserName != "tester" {
		t.Fatalf("recent: %+v", recent)
	}
	var recentAll []tr
	e.json("GET", "/api/plays/recent?scope=all", nil, 200, &recentAll)
	if len(recentAll) != 9 || recentAll[2].UserName == nil || *recentAll[2].UserName != "anna" {
		t.Fatalf("recent all: %+v", recentAll)
	}
	var top []tr
	e.json("GET", "/api/plays/top", nil, 200, &top) // mine, all time
	if len(top) != 3 || top[0].ID != a || *top[0].Plays != 3 {
		t.Fatalf("top mine: %+v", top)
	}
	e.json("GET", "/api/plays/top?days=7", nil, 200, &top)
	if len(top) != 2 || *top[0].Plays != 1 {
		t.Fatalf("top mine 7 days: %+v", top)
	}
	e.json("GET", "/api/plays/top?scope=all&days=30", nil, 200, &top)
	if top[0].ID != c || *top[0].Plays != 4 {
		t.Fatalf("top all 30 days: %+v", top)
	}
	var rel []struct {
		ID    int64  `json:"id"`
		Plays *int64 `json:"plays"`
	}
	e.json("GET", "/api/plays/top?scope=all&kind=releases", nil, 200, &rel)
	var sum int64
	for _, r := range rel {
		sum += *r.Plays
	}
	if len(rel) == 0 || sum != 9 {
		t.Fatalf("top releases: %+v (sum %d, want 9)", rel, sum)
	}
	e.json("GET", "/api/plays/top?days=3", nil, 400, nil)

	// anna's history is her own; clearing mine leaves hers
	anna.json("GET", "/api/plays/recent", nil, 200, &recent)
	if len(recent) != 4 {
		t.Fatalf("anna recent: %d", len(recent))
	}
	e.json("DELETE", "/api/plays", nil, 200, nil)
	e.json("GET", "/api/plays/recent", nil, 200, &recent)
	anna.json("GET", "/api/plays/top", nil, 200, &top)
	if len(recent) != 0 || len(top) != 1 {
		t.Fatalf("after clearing: mine %d, anna top %d", len(recent), len(top))
	}
}
