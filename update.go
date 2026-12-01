package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Self-update, the same way Eyrie does it:
//   - Every merge to main publishes a release. CI copies the finished files (no code) to the public
//     downloads repo as a pre-release, so updating needs no key.
//   - Testing takes every build; Stable only takes builds promoted to "latest" in the downloads repo.
//   - Until the downloads repo has builds, a copy with github-token.txt (read-only key for the code
//     repo) in its data folder updates from the private code repo instead.
//   - The new program is checked against SHA256SUMS.txt, the old one is kept as netmap.previous, and
//     if the new one keeps failing to start, the old one is put back.

const (
	downloadsRepo = "peregrinesfury/netmap-releases"
	codeRepo      = "peregrinesfury/netmap"
)

// githubAPI is a variable so the tests can point it at a fake GitHub.
var githubAPI = "https://api.github.com"

var buildRe = regexp.MustCompile(`build\.(\d+)`)

// buildNumber is the CI run number in a version like "0.2.0-build.17"; 0 for a copy built by hand.
func buildNumber(v string) int {
	m := buildRe.FindStringSubmatch(v)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

type Release struct {
	Tag        string    `json:"tag_name"`
	Name       string    `json:"name"`
	Body       string    `json:"body"`
	Prerelease bool      `json:"prerelease"`
	Draft      bool      `json:"draft"`
	Published  time.Time `json:"published_at"`
	HTMLURL    string    `json:"html_url"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"url"` // API URL; download with Accept: application/octet-stream
	} `json:"assets"`
}

type UpdateState struct {
	Current   string    `json:"current"`
	CanUpdate bool      `json:"canUpdate"` // false for a copy built by hand
	Testing   bool      `json:"testing"`
	Source    string    `json:"source"`
	Checked   time.Time `json:"checked"`
	Error     string    `json:"error"`
	Available *struct {
		Version string    `json:"version"`
		Notes   string    `json:"notes"`
		URL     string    `json:"url"`
		Date    time.Time `json:"date"`
	} `json:"available"`
	Busy        string `json:"busy"` // what's happening right now
	HasPrevious bool   `json:"hasPrevious"`
}

type Updater struct {
	mu      sync.Mutex
	dataDir string
	state   UpdateState
	latest  *Release
	repo    string
	token   string
	restart func() // stops the web server and starts the new program
}

func NewUpdater(dataDir string, restart func()) *Updater {
	u := &Updater{dataDir: dataDir, restart: restart}
	u.state.Current = version
	u.state.CanUpdate = buildNumber(version) > 0
	u.token = readToken(dataDir)
	u.state.Testing = u.loadTesting()
	u.state.HasPrevious = fileExists(previousPath())
	return u
}

func readToken(dataDir string) string {
	for _, p := range []string{filepath.Join(dataDir, "github-token.txt"), filepath.Join(exeDir(), "github-token.txt")} {
		if b, err := os.ReadFile(p); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				return t
			}
		}
	}
	return ""
}

func exeDir() string { return filepath.Dir(selfPath) }

// selfPath is where this program was started from. It's read once at start, because on Linux
// os.Executable follows the running file after an update renames it to netmap.previous.
var selfPath = func() string {
	exe, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return exe
}()

func exePath() string { return selfPath }

func previousPath() string {
	p := exePath()
	ext := filepath.Ext(p)
	return strings.TrimSuffix(p, ext) + ".previous" + ext
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func (u *Updater) settingsPath() string { return filepath.Join(u.dataDir, "update.json") }

func (u *Updater) loadTesting() bool {
	var s struct{ Testing *bool }
	if b, err := os.ReadFile(u.settingsPath()); err == nil && json.Unmarshal(b, &s) == nil && s.Testing != nil {
		return *s.Testing
	}
	return u.token != "" // like Eyrie: a PC with the key starts on Testing
}

func (u *Updater) SetTesting(on bool) {
	u.mu.Lock()
	u.state.Testing = on
	u.mu.Unlock()
	b, _ := json.Marshal(map[string]bool{"testing": on})
	_ = os.WriteFile(u.settingsPath(), b, 0o600)
}

func (u *Updater) State() UpdateState {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.state
	s.HasPrevious = fileExists(previousPath())
	return s
}

// Run checks a minute after start and then every 6 hours.
func (u *Updater) Run(ctx context.Context) {
	if !u.State().CanUpdate {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Minute):
	}
	for {
		_ = u.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * time.Hour):
		}
	}
}

func (u *Updater) get(ctx context.Context, url, token, accept string) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "netmap-updater")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	return client.Do(req)
}

func (u *Updater) releases(ctx context.Context, repo, token string) ([]Release, error) {
	resp, err := u.get(ctx, githubAPI+"/repos/"+repo+"/releases?per_page=30", token, "application/vnd.github+json")
	if err != nil {
		return nil, fmt.Errorf("can't reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 401:
		return nil, errors.New("GitHub didn't accept the key in github-token.txt (expired?)")
	case 404:
		return nil, errNoRepo
	default:
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var rs []Release
	if err := json.NewDecoder(resp.Body).Decode(&rs); err != nil {
		return nil, err
	}
	return rs, nil
}

var errNoRepo = errors.New("no releases found")

func assetName() string {
	n := "netmap-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

// pick returns the newest usable release: Stable skips pre-releases.
func pick(rs []Release, testing bool) *Release {
	var best *Release
	for i := range rs {
		r := &rs[i]
		if r.Draft || (r.Prerelease && !testing) || buildNumber(r.Tag) == 0 {
			continue
		}
		has := false
		for _, a := range r.Assets {
			if a.Name == assetName() {
				has = true
			}
		}
		if has && (best == nil || buildNumber(r.Tag) > buildNumber(best.Tag)) {
			best = r
		}
	}
	return best
}

func (u *Updater) Check(ctx context.Context) error {
	u.mu.Lock()
	testing := u.state.Testing
	u.mu.Unlock()

	repo, token := downloadsRepo, ""
	rs, err := u.releases(ctx, repo, "")
	if (err != nil || pick(rs, testing) == nil) && u.token != "" {
		repo, token = codeRepo, u.token
		rs, err = u.releases(ctx, repo, token)
		testing = true // every build in the code repo is a test build
	}
	if errors.Is(err, errNoRepo) {
		err = errors.New("no builds published yet")
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	u.state.Checked = time.Now().UTC()
	u.state.Source = repo
	u.state.Available = nil
	u.latest = nil
	if err != nil {
		u.state.Error = err.Error()
		return err
	}
	u.state.Error = ""
	u.repo, u.token = repo, token
	if r := pick(rs, testing); r != nil && buildNumber(r.Tag) > buildNumber(version) {
		u.latest = r
		u.state.Available = &struct {
			Version string    `json:"version"`
			Notes   string    `json:"notes"`
			URL     string    `json:"url"`
			Date    time.Time `json:"date"`
		}{strings.TrimPrefix(r.Tag, "v"), r.Body, r.HTMLURL, r.Published}
	}
	return nil
}

func (u *Updater) setBusy(s string) {
	u.mu.Lock()
	u.state.Busy = s
	u.mu.Unlock()
}

// Install downloads the available release, checks it, swaps it in and restarts.
func (u *Updater) Install(ctx context.Context) error {
	u.mu.Lock()
	r, token := u.latest, u.token
	if u.repo == downloadsRepo {
		token = ""
	}
	u.mu.Unlock()
	if r == nil {
		return errors.New("no update to install")
	}
	defer u.setBusy("")
	u.setBusy("Downloading " + r.Tag)

	var binURL, sumURL string
	for _, a := range r.Assets {
		switch a.Name {
		case assetName():
			binURL = a.URL
		case "SHA256SUMS.txt":
			sumURL = a.URL
		}
	}
	if binURL == "" || sumURL == "" {
		return errors.New("that release is missing " + assetName() + " or SHA256SUMS.txt")
	}
	sums, err := u.download(ctx, sumURL, token, 1<<20)
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == assetName() {
			want = strings.ToLower(f[0])
		}
	}
	if want == "" {
		return errors.New("SHA256SUMS.txt doesn't list " + assetName())
	}
	bin, err := u.download(ctx, binURL, token, 200<<20)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(bin)
	if hex.EncodeToString(sum[:]) != want {
		return errors.New("the download doesn't match its checksum, so it wasn't installed")
	}

	u.setBusy("Installing " + r.Tag)
	exe := exePath()
	newPath := exe + ".new"
	if err := os.WriteFile(newPath, bin, 0o755); err != nil {
		return fmt.Errorf("can't write next to %s: %w", exe, err)
	}
	prev := previousPath()
	_ = os.Remove(prev)
	if err := os.Rename(exe, prev); err != nil {
		os.Remove(newPath)
		return fmt.Errorf("can't move the running program aside: %w", err)
	}
	if err := os.Rename(newPath, exe); err != nil {
		_ = os.Rename(prev, exe)
		return err
	}
	writeTrial(u.dataDir, version)
	log.Printf("updated to %s; restarting", r.Tag)
	go u.restart()
	return nil
}

func (u *Updater) download(ctx context.Context, url, token string, limit int64) ([]byte, error) {
	resp, err := u.get(ctx, url, token, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("download failed: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// Rollback puts netmap.previous back and restarts.
func (u *Updater) Rollback() error {
	exe, prev := exePath(), previousPath()
	if !fileExists(prev) {
		return errors.New("there's no previous version to go back to")
	}
	tmp := exe + ".rolledback"
	_ = os.Remove(tmp)
	if err := os.Rename(exe, tmp); err != nil {
		return err
	}
	if err := os.Rename(prev, exe); err != nil {
		_ = os.Rename(tmp, exe)
		return err
	}
	_ = os.Rename(tmp, prev) // so you can go forward again
	clearTrial(u.dataDir)
	go u.restart()
	return nil
}

// ---- making sure a new version really works ----

type trial struct {
	From  string `json:"from"`
	Tries int    `json:"tries"`
}

func trialPath(dir string) string { return filepath.Join(dir, "update-trial.json") }

func writeTrial(dir, from string) {
	b, _ := json.Marshal(trial{From: from})
	_ = os.WriteFile(trialPath(dir), b, 0o600)
}

func clearTrial(dir string) { _ = os.Remove(trialPath(dir)) }

// startupTrial runs first thing after an update. If this version has already failed to stay up
// three times, the previous one goes back. Otherwise, after a minute of running, it counts as good.
// It returns true when the program should restart into the previous version right away.
func startupTrial(dir string) bool {
	b, err := os.ReadFile(trialPath(dir))
	if err != nil {
		return false
	}
	var t trial
	_ = json.Unmarshal(b, &t)
	t.Tries++
	if t.Tries > 3 && fileExists(previousPath()) {
		log.Printf("this version failed to start %d times; going back to %s", t.Tries-1, t.From)
		exe, prev := exePath(), previousPath()
		bad := exe + ".failed"
		_ = os.Remove(bad)
		if os.Rename(exe, bad) == nil && os.Rename(prev, exe) == nil {
			clearTrial(dir)
			return true
		}
	}
	b, _ = json.Marshal(t)
	_ = os.WriteFile(trialPath(dir), b, 0o600)
	go func() {
		time.Sleep(time.Minute)
		clearTrial(dir)
	}()
	return false
}

// relaunch starts the program again with the same arguments. Under systemd (Linux) it just exits
// and systemd starts it again (the unit has Restart=always).
func relaunch() {
	if os.Getenv("INVOCATION_ID") != "" {
		os.Exit(0)
	}
	args := []string{"-open=false"} // the page is already open
	for _, a := range os.Args[1:] {
		if !strings.HasPrefix(a, "-open") && !strings.HasPrefix(a, "--open") {
			args = append(args, a)
		}
	}
	cmd := exec.Command(exePath(), args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	detach(cmd)
	if err := cmd.Start(); err != nil {
		log.Printf("couldn't start the new version: %v", err)
	}
	os.Exit(0)
}
