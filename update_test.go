package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// TestUpdateInstall runs a whole update against a fake GitHub: check, download, checksum, swap,
// then going back. It swaps the test binary itself, and puts it back at the end.
func TestUpdateInstall(t *testing.T) {
	exe := exePath()
	orig, err := os.ReadFile(exe)
	if err != nil {
		t.Skip("can't read the test binary")
	}
	t.Cleanup(func() {
		_ = os.WriteFile(exe, orig, 0o755)
		_ = os.Remove(previousPath())
	})

	newBin := []byte("#!/bin/sh\necho new netmap\n")
	sum := sha256.Sum256(newBin)
	good := true
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + downloadsRepo + "/releases":
			rel := []map[string]any{{"tag_name": "v0.2.0-build.7", "prerelease": true, "body": "notes", "assets": []map[string]string{
				{"name": assetName(), "url": srv.URL + "/bin"}, {"name": "SHA256SUMS.txt", "url": srv.URL + "/sums"}}}}
			_ = json.NewEncoder(w).Encode(rel)
		case "/bin":
			w.Write(newBin)
		case "/sums":
			h := hex.EncodeToString(sum[:])
			if !good {
				h = "00" + h[2:]
			}
			fmt.Fprintf(w, "%s  %s\nabc  other\n", h, assetName())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	githubAPI = srv.URL
	defer func() { githubAPI = "https://api.github.com" }()
	oldVersion := version
	version = "0.2.0-build.3"
	defer func() { version = oldVersion }()

	restarted := 0
	u := NewUpdater(t.TempDir(), func() { restarted++ })
	if !u.State().CanUpdate {
		t.Fatal("a CI build should update")
	}
	u.SetTesting(false)
	_ = u.Check(context.Background())
	if u.State().Available != nil {
		t.Fatal("Stable offered a pre-release")
	}
	u.SetTesting(true)
	if err := u.Check(context.Background()); err != nil || u.State().Available == nil {
		t.Fatalf("no update found: %v %+v", err, u.State())
	}

	good = false
	if err := u.Install(context.Background()); err == nil {
		t.Fatal("installed a download with the wrong checksum")
	}
	if b, _ := os.ReadFile(exe); string(b) != string(orig) {
		t.Fatal("bad download touched the program")
	}

	good = true
	if err := u.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(newBin) {
		t.Fatal("new version not in place")
	}
	if b, _ := os.ReadFile(previousPath()); string(b) != string(orig) {
		b, err := os.ReadFile(previousPath())
		t.Fatalf("old version not kept: %s %d %v", previousPath(), len(b), err)
	}
	if err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(orig) {
		t.Fatal("rollback didn't restore the old version")
	}
}
