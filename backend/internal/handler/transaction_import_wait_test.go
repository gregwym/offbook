package handler

import (
	"os"
	"regexp"
	"testing"
	"time"
)

// A web server that stops waiting before the backend does turns a slow but good
// preview into an error page.
func TestWebServerWaitsForTheWholeCSVPreview(t *testing.T) {
	conf, err := os.ReadFile("../../../frontend/nginx.conf")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)location ~ \^/api/v1/imports/\?\$ \{(.*?)\}`).FindSubmatch(conf)
	if block == nil {
		t.Fatal("nginx.conf needs its own location for the CSV preview")
	}
	wait := regexp.MustCompile(`proxy_read_timeout (\S+);`).FindSubmatch(block[1])
	if wait == nil {
		t.Fatal("the CSV preview needs its own proxy_read_timeout")
	}
	limit, err := time.ParseDuration(string(wait[1]))
	if err != nil {
		t.Fatal(err)
	}
	if most := csvMappingTimeout + csvFileTimeout; limit <= most {
		t.Fatalf("nginx waits %s, but a CSV preview can take %s", limit, most)
	}
}
