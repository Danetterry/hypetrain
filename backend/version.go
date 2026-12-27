package main

import (
	"net/http"
	"regexp"
)

// Set by the Docker build from the checkout revision. No git data in the
// image and no guessed revision for other builds.
var buildVersion = "unknown"
var validVersion = regexp.MustCompile(`^[a-f0-9]{7,40}$`)

func shortVersion(value string) string {
	if !validVersion.MatchString(value) {
		return "unknown"
	}
	return value[:7]
}
func versionHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	reply(w, struct {
		Version string `json:"version"`
	}{shortVersion(buildVersion)}, nil)
}
