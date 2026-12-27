package cover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// TestDiscogs checks a Discogs token: the name of the account it belongs to, or why not.
func (o *Online) TestDiscogs(ctx context.Context, token string) (string, error) {
	if strings.TrimSpace(token) == "" {
		return "", errors.New("no token")
	}
	if !o.wait(ctx, "discogs") {
		return "", ctx.Err()
	}
	body, _, status, err := o.get(ctx, o.Discogs+"/oauth/identity", 1<<16, "Authorization", "Discogs token="+strings.TrimSpace(token))
	if err != nil {
		return "", err
	}
	var res struct {
		Username string `json:"username"`
		Message  string `json:"message"` // the error text of Discogs
	}
	json.Unmarshal(body, &res)
	if status != http.StatusOK {
		return "", fmt.Errorf("discogs answered %d: %s", status, firstOf(res.Message, strings.TrimSpace(string(body))))
	}
	return "works · account " + res.Username, nil
}

// TestLastFM checks a Last.fm API key with one artist lookup, or tells why it does not work.
func (o *Online) TestLastFM(ctx context.Context, key string) (string, error) {
	if strings.TrimSpace(key) == "" {
		return "", errors.New("no key")
	}
	if !o.wait(ctx, "lastfm") {
		return "", ctx.Err()
	}
	params := url.Values{"method": {"artist.getinfo"}, "artist": {"Kraftwerk"}, "api_key": {strings.TrimSpace(key)}, "format": {"json"}}
	body, _, status, err := o.get(ctx, o.LastFM+"/2.0/?"+params.Encode(), 1<<20)
	if err != nil {
		return "", err
	}
	var res struct {
		Error   int    `json:"error"`
		Message string `json:"message"`
		Artist  *struct {
			Name string `json:"name"`
		} `json:"artist"`
	}
	json.Unmarshal(body, &res)
	if res.Error != 0 {
		return "", fmt.Errorf("last.fm error %d: %s", res.Error, res.Message)
	}
	if status != http.StatusOK || res.Artist == nil {
		return "", fmt.Errorf("last.fm answered %d: %.200s", status, strings.TrimSpace(string(body)))
	}
	return "works · found " + res.Artist.Name, nil
}
