package api_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"plainaudiofs/internal/auth"
)

type systemResp struct {
	Version   string `json:"version"`
	Source    string `json:"source"`
	Libraries []struct {
		Name       string     `json:"name"`
		Dirs       int64      `json:"dirs"`
		Releases   int64      `json:"releases"`
		Tracks     int64      `json:"tracks"`
		DurationMs int64      `json:"durationMs"`
		SizeBytes  int64      `json:"sizeBytes"`
		UpdatedAt  *time.Time `json:"updatedAt"`
	} `json:"libraries"`
	Totals struct {
		ID        int64 `json:"id"`
		Tracks    int64 `json:"tracks"`
		Releases  int64 `json:"releases"`
		SizeBytes int64 `json:"sizeBytes"`
	} `json:"totals"`
	System *struct {
		UptimeSec   int64      `json:"uptimeSec"`
		DBSizeBytes int64      `json:"dbSizeBytes"`
		LastScan    *time.Time `json:"lastScan"`
	} `json:"system"`
}

func TestSystemStats(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.json("GET", "/api/system", nil, 401, nil)
	e.json("POST", "/api/auth/login", map[string]string{"username": "tester", "password": "tester-password"}, 200, nil)

	var tracks, size int64
	if err := e.pool.QueryRow(ctx, `SELECT count(*), sum(size) FROM tracks`).Scan(&tracks, &size); err != nil {
		t.Fatal(err)
	}
	var st systemResp
	e.json("GET", "/api/system", nil, 200, &st)
	if st.Version == "" || st.Source == "" || len(st.Libraries) != 2 || st.Totals.ID != 2 {
		t.Fatalf("response %+v", st)
	}
	if st.Totals.Tracks != tracks || st.Totals.SizeBytes != size || st.Totals.Releases != 6 {
		t.Fatalf("totals %+v, want %d tracks, %d bytes, 6 releases", st.Totals, tracks, size)
	}
	for _, l := range st.Libraries {
		if l.UpdatedAt == nil || l.Dirs == 0 {
			t.Errorf("library %+v: not counted by the scan", l)
		}
	}
	if st.System == nil || st.System.DBSizeBytes <= 0 || st.System.LastScan == nil {
		t.Fatalf("admin view: %+v", st.System)
	}

	// totals missing (first start after the update): counted on demand
	if _, err := e.pool.Exec(ctx, `DELETE FROM library_stats`); err != nil {
		t.Fatal(err)
	}
	e.json("GET", "/api/system", nil, 200, &st)
	if st.Totals.Tracks != tracks {
		t.Fatalf("on demand: %+v", st.Totals)
	}

	// a user who is no admin sees the library totals only
	if _, err := auth.NewStore(e.pool, time.Hour).CreateUser(ctx, "guest", "guest-password", false); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	g := &env{t: t, pool: e.pool, srv: e.srv, client: &http.Client{Jar: jar}}
	g.json("POST", "/api/auth/login", map[string]string{"username": "guest", "password": "guest-password"}, 200, nil)
	var gs systemResp
	g.json("GET", "/api/system", nil, 200, &gs)
	if gs.System != nil || gs.Totals.Tracks != tracks {
		t.Fatalf("non-admin: %+v", gs)
	}
}
