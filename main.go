// Netmap: a small, self-hosted map and inventory of a home network, with one-click
// connections (web, SSH in the browser, RDP, RustDesk) and live up/down status.
// One program, one data file, no database.
package main

import (
	"context"
	"embed"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed web
var webFS embed.FS

//go:embed seed.json
var seedJSON []byte

var version = "dev"

type App struct {
	store     *Store
	auth      *Auth
	checker   *Checker
	discovery *Discovery
	key       *KeyPair
	updater   *Updater
	ctx       context.Context
}

func defaultDataDir() string {
	if v := os.Getenv("NETMAP_DATA"); v != "" {
		return v
	}
	if runtime.GOOS == "windows" {
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			return filepath.Join(base, "Netmap")
		}
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return "/var/lib/netmap"
	}
	return "netmap-data"
}

func main() {
	listen := flag.String("listen", ":8090", "address and port to serve the web page on")
	dataDir := flag.String("data", defaultDataDir(), "folder for data.json, auth.json and Netmap's SSH key")
	reset := flag.Bool("reset-password", false, "forget the password; the next visit to the page asks for a new one")
	openBrowser := flag.Bool("open", runtime.GOOS == "windows", "open the page in the browser on start")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("netmap", version)
		return
	}
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		log.Fatalf("can't create the data folder %s: %v", *dataDir, err)
	}
	if *reset {
		err := os.Remove(filepath.Join(*dataDir, "auth.json"))
		if err != nil && !os.IsNotExist(err) {
			log.Fatal(err)
		}
		fmt.Println("Password cleared. Open the page to choose a new one.")
		return
	}

	if startupTrial(*dataDir) {
		relaunch() // this version kept failing after an update: the previous one is back
	}

	store, err := OpenStore(*dataDir, seedJSON)
	if err != nil {
		log.Fatal(err)
	}
	auth, err := OpenAuth(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	key, err := loadOrCreateKey(*dataDir)
	if err != nil {
		log.Printf("SSH key unavailable (%v); SSH will ask for a password", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := &App{store: store, auth: auth, checker: NewChecker(store), discovery: &Discovery{}, key: key, ctx: ctx}
	go app.checker.Run(ctx)

	srv := &http.Server{Addr: *listen, ReadHeaderTimeout: 10 * time.Second}
	app.updater = NewUpdater(*dataDir, func() {
		time.Sleep(500 * time.Millisecond) // let the page get its answer
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx) // free the port for the new version
		relaunch()
	})
	go app.updater.Run(ctx)
	srv.Handler = app.routes()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("can't listen on %s: %v", *listen, err)
	}
	log.Printf("Netmap %s on http://%s  (data in %s)", version, displayAddr(ln.Addr()), *dataDir)
	if *openBrowser {
		go openURL("http://" + displayAddr(ln.Addr()))
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func displayAddr(a net.Addr) string {
	host, port, _ := net.SplitHostPort(a.String())
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}

func openURL(u string) {
	time.Sleep(500 * time.Millisecond)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	_ = cmd.Start()
}

func (app *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	files := http.FileServer(http.FS(static))
	mux.Handle("/", securityHeaders(files))

	// open endpoints
	mux.HandleFunc("GET /api/auth", app.handleAuthState)
	mux.HandleFunc("POST /api/setup", app.handleSetup)
	mux.HandleFunc("POST /api/login", app.handleLogin)
	mux.HandleFunc("POST /api/logout", app.handleLogout)

	// signed-in endpoints
	mux.Handle("GET /api/data", app.private(app.handleGetData))
	mux.Handle("PUT /api/data", app.private(app.handlePutData))
	mux.Handle("GET /api/status", app.private(app.handleStatus))
	mux.Handle("POST /api/check", app.private(func(w http.ResponseWriter, r *http.Request) {
		app.checker.Kick()
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.Handle("GET /api/discover", app.private(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, app.discovery.Snapshot())
	}))
	mux.Handle("POST /api/discover", app.private(app.handleDiscover))
	mux.Handle("GET /api/rdp", app.private(app.handleRDP))
	mux.Handle("GET /api/terminal", app.private(app.handleTerminal))
	mux.Handle("GET /api/info", app.private(app.handleInfo))
	mux.Handle("GET /api/export.csv", app.private(app.handleCSV))
	mux.Handle("POST /api/password", app.private(app.handlePassword))
	mux.Handle("GET /api/update", app.private(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, app.updater.State())
	}))
	mux.Handle("POST /api/update/check", app.private(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		_ = app.updater.Check(ctx)
		writeJSON(w, app.updater.State())
	}))
	mux.Handle("POST /api/update/testing", app.private(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Testing bool }
		if err := readJSON(r, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		app.updater.SetTesting(body.Testing)
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		_ = app.updater.Check(ctx)
		writeJSON(w, app.updater.State())
	}))
	mux.Handle("POST /api/update/install", app.private(func(w http.ResponseWriter, r *http.Request) {
		if err := app.updater.Install(app.ctx); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	mux.Handle("POST /api/update/rollback", app.private(func(w http.ResponseWriter, r *http.Request) {
		if err := app.updater.Rollback(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	return mux
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
		h.ServeHTTP(w, r)
	})
}

// private requires a signed-in session. Changes must also come from this page
// (same Origin, JSON body), which blocks other websites from sending them.
func (app *App) private(h http.HandlerFunc) http.Handler {
	return securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !app.auth.Valid(r) {
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && !sameOrigin(r) {
			http.Error(w, "wrong origin", http.StatusForbidden)
			return
		}
		h(w, r)
	}))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return fmt.Errorf("send JSON")
	}
	return json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(v)
}

func (app *App) handleAuthState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"setup": app.auth.NeedsSetup(), "signedIn": app.auth.Valid(r), "version": version})
}

func (app *App) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !app.auth.NeedsSetup() {
		http.Error(w, "a password is already set", http.StatusConflict)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "wrong origin", http.StatusForbidden)
		return
	}
	var body struct{ Password string }
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := app.auth.SetPassword(body.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	app.auth.NewSession(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct{ Password string }
	if err := readJSON(r, &body); err != nil || !sameOrigin(r) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !app.auth.Check(body.Password) {
		time.Sleep(time.Second) // slow down guessing
		http.Error(w, "wrong password", http.StatusUnauthorized)
		return
	}
	app.auth.NewSession(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	app.auth.EndSession(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (app *App) handlePassword(w http.ResponseWriter, r *http.Request) {
	var body struct{ Current, New string }
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !app.auth.Check(body.Current) {
		time.Sleep(time.Second)
		http.Error(w, "the current password is wrong", http.StatusUnauthorized)
		return
	}
	if err := app.auth.SetPassword(body.New); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	app.auth.NewSession(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// dataView is what the page gets: the data plus the maker of each MAC address.
type dataView struct {
	Data
	Vendors map[string]string `json:"vendors"`
}

func viewOf(d Data) dataView {
	d.HostKeys = nil
	v := dataView{Data: d, Vendors: map[string]string{}}
	for _, dev := range d.Devices {
		if dev.MAC != "" {
			v.Vendors[dev.MAC] = Vendor(dev.MAC)
		}
	}
	return v
}

func (app *App) handleGetData(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, viewOf(app.store.Get()))
}

func (app *App) handlePutData(w http.ResponseWriter, r *http.Request) {
	var d Data
	if err := readJSON(r, &d); err != nil {
		http.Error(w, "that isn't a Netmap file: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := app.store.Replace(d); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	app.checker.Kick()
	writeJSON(w, viewOf(app.store.Get()))
}

func (app *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, app.checker.Snapshot())
}

func (app *App) handleDiscover(w http.ResponseWriter, r *http.Request) {
	var body struct{ Subnet string }
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := app.discovery.Start(app.ctx, body.Subnet); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (app *App) handleRDP(w http.ResponseWriter, r *http.Request) {
	dev, ok := app.store.Device(r.URL.Query().Get("device"))
	idx, _ := strconv.Atoi(r.URL.Query().Get("svc"))
	if !ok || idx < 0 || idx >= len(dev.Services) || dev.Services[idx].Kind != "rdp" {
		http.NotFound(w, r)
		return
	}
	svc := dev.Services[idx]
	host, port := svc.Target(dev)
	name := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
			return c
		}
		return '-'
	}, dev.Name)
	w.Header().Set("Content-Type", "application/x-rdp")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.rdp"`, name))
	_, _ = w.Write(rdpFile(host, port, svc.User))
}

func (app *App) handleInfo(w http.ResponseWriter, r *http.Request) {
	info := map[string]any{"version": version, "os": runtime.GOOS}
	if app.key != nil {
		info["publicKey"] = app.key.PublicKey
	}
	writeJSON(w, info)
}

func (app *App) handleCSV(w http.ResponseWriter, r *http.Request) {
	d := app.store.Get()
	names := map[string]string{}
	for _, dev := range d.Devices {
		names[dev.ID] = dev.Name
	}
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", `attachment; filename="netmap-inventory.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"Name", "Type", "State", "IP", "MAC", "Maker", "Hostname", "Zone", "Runs on", "Model", "Location", "Ports", "Connections", "Notes"})
	for _, dev := range d.Devices {
		var ports, svcs []string
		for _, p := range dev.Ports {
			s := strconv.Itoa(p.Number)
			if p.To != 0 {
				s += "-" + strconv.Itoa(p.To)
			}
			s += "/" + p.Proto
			if p.Name != "" {
				s += " " + p.Name
			}
			if p.Public {
				s += " (public)"
			}
			ports = append(ports, s)
		}
		for _, s := range dev.Services {
			svcs = append(svcs, s.Kind+": "+s.Name)
		}
		_ = cw.Write([]string{dev.Name, dev.Type, dev.State, dev.IP, dev.MAC, Vendor(dev.MAC), dev.Hostname, dev.Zone, names[dev.Parent],
			dev.Model, dev.Location, strings.Join(ports, "; "), strings.Join(svcs, "; "), dev.Notes})
	}
	cw.Flush()
}
