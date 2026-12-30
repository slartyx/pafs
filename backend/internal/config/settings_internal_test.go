package config

import (
	"strings"
	"testing"
)

func TestNoPassword(t *testing.T) {
	for _, dsn := range []string{
		"postgres://pafs:s3cret@db:5432/music",
		"postgres://pafs@db:5432/music?password=s3cret",
		"host=db port=5432 user=pafs password=s3cret dbname=music",
		"host=db user=pafs password = 's3cret' dbname=music",
	} {
		if got := noPassword(dsn); got != "postgres://pafs:xxxxx@db:5432/music" {
			t.Errorf("%s: %s", dsn, got)
		}
	}
	if got := noPassword("host=db password=s3cret port=x"); strings.Contains(got, "s3cret") {
		t.Errorf("not readable: %s", got)
	}
}
