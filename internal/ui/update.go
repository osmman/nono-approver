package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const projectURL = "https://github.com/osmman/nono-approver"

// Only compare stable versions. Never open a URL supplied by the response.
var stable = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func compareRelease(installed, tag string) string {
	if !stable.MatchString("v"+installed) || !stable.MatchString(tag) {
		return "Could not compare release versions."
	}
	a, b := strings.Split(installed, "."), strings.Split(tag[1:], ".")
	for i := range a {
		x, err := strconv.Atoi(a[i])
		y, other := strconv.Atoi(b[i])
		if err != nil || other != nil {
			return "Could not compare release versions."
		}
		if y > x {
			return fmt.Sprintf("Update available · %s", tag)
		}
		if y < x {
			return "This build is newer than the latest release."
		}
	}
	return "You have the latest stable version."
}

func checkForUpdates(installed string) string {
	const failed = "Could not check GitHub. Try again later."
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("https://api.github.com/repos/osmman/nono-approver/releases/latest")
	if err != nil {
		return failed
	}
	defer resp.Body.Close()
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool
		Prerelease bool
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release) != nil || release.Draft || release.Prerelease {
		return failed
	}
	return compareRelease(installed, release.Tag)
}
