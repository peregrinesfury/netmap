package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

// rdpFile builds a .rdp file. Windows opens it in Remote Desktop Connection;
// on a Mac, Windows App (Microsoft Remote Desktop) opens it.
func rdpFile(host string, port int, user string) []byte {
	var b strings.Builder
	addr := host
	if port != 0 && port != 3389 {
		addr = net.JoinHostPort(host, strconv.Itoa(port))
	}
	fmt.Fprintf(&b, "full address:s:%s\r\n", addr)
	if user != "" {
		fmt.Fprintf(&b, "username:s:%s\r\n", user)
	}
	b.WriteString("prompt for credentials:i:1\r\n")
	b.WriteString("screen mode id:i:1\r\n")
	b.WriteString("desktopwidth:i:1600\r\ndesktopheight:i:900\r\n")
	b.WriteString("smart sizing:i:1\r\ndynamic resolution:i:1\r\n")
	b.WriteString("authentication level:i:2\r\n")
	b.WriteString("redirectclipboard:i:1\r\n")
	return []byte(b.String())
}

// ---- SSH key: Netmap's own key, so SSH can open without typing a password ----

type KeyPair struct {
	Signer    ssh.Signer
	PublicKey string // authorized_keys line
}

func loadOrCreateKey(dir string) (*KeyPair, error) {
	path := filepath.Join(dir, "id_ed25519")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		_, priv, gerr := ed25519.GenerateKey(rand.Reader)
		if gerr != nil {
			return nil, gerr
		}
		block, merr := ssh.MarshalPrivateKey(priv, "netmap")
		if merr != nil {
			return nil, merr
		}
		raw = pem.EncodeToMemory(block)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, err
	}
	pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " netmap"
	return &KeyPair{Signer: signer, PublicKey: pub}, nil
}

// ---- Browser SSH terminal over a WebSocket ----

var upgrader = websocket.Upgrader{
	ReadBufferSize: 8192, WriteBufferSize: 8192,
	CheckOrigin: sameOrigin,
}

func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	return strings.EqualFold(strings.TrimPrefix(strings.TrimPrefix(o, "https://"), "http://"), r.Host)
}

type termHello struct {
	User     string `json:"user"`
	Password string `json:"password"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
	TrustKey string `json:"trustKey"` // fingerprint the person accepted after a host key change
}

type termMsg struct {
	Type string `json:"type"` // in: data, resize. out: data, info, error, hostkey, closed
	Data string `json:"data,omitempty"`
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
	Old  string `json:"old,omitempty"`
	New  string `json:"new,omitempty"`
}

func (app *App) handleTerminal(w http.ResponseWriter, r *http.Request) {
	dev, ok := app.store.Device(r.URL.Query().Get("device"))
	idx, _ := strconv.Atoi(r.URL.Query().Get("svc"))
	if !ok || idx < 0 || idx >= len(dev.Services) || dev.Services[idx].Kind != "ssh" {
		http.Error(w, "no such SSH connection", http.StatusNotFound)
		return
	}
	svc := dev.Services[idx]
	host, port := svc.Target(dev)
	if host == "" {
		http.Error(w, "this device has no address", http.StatusBadRequest)
		return
	}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	var wmu sync.Mutex
	send := func(m termMsg) {
		wmu.Lock()
		defer wmu.Unlock()
		_ = ws.WriteJSON(m)
	}

	var hello termHello
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Minute))
	if err := ws.ReadJSON(&hello); err != nil {
		return
	}
	_ = ws.SetReadDeadline(time.Time{})
	user := hello.User
	if user == "" {
		user = svc.User
	}
	if user == "" {
		send(termMsg{Type: "error", Data: "No user name. Add one to this SSH connection, or type it when asked."})
		return
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	known := app.store.Get().HostKeys[addr]

	auths := []ssh.AuthMethod{}
	if app.key != nil {
		auths = append(auths, ssh.PublicKeys(app.key.Signer))
	}
	if hello.Password != "" {
		pw := hello.Password
		auths = append(auths, ssh.Password(pw),
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				ans := make([]string, len(qs))
				for i := range qs {
					ans[i] = pw
				}
				return ans, nil
			}))
	}

	var learned string
	cfg := &ssh.ClientConfig{
		User: user,
		Auth: auths,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			switch {
			case known == "":
				learned = fp // first time: remember it
			case fp == known:
			case hello.TrustKey == fp:
				learned = fp // the person accepted the new key
			default:
				send(termMsg{Type: "hostkey", Old: known, New: fp})
				return errors.New("host key changed")
			}
			return nil
		},
		Timeout: 10 * time.Second,
	}
	send(termMsg{Type: "info", Data: fmt.Sprintf("Connecting to %s@%s ...\r\n", user, addr)})
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "unable to authenticate") {
			msg = "The server didn't accept the password or Netmap's key."
		}
		if !strings.Contains(msg, "host key changed") {
			send(termMsg{Type: "error", Data: msg})
		}
		return
	}
	defer client.Close()
	if learned != "" {
		_ = app.store.SetHostKey(addr, learned)
		if known == "" {
			send(termMsg{Type: "info", Data: "First connection: remembered this server's key (" + learned + ").\r\n"})
		}
	}
	sess, err := client.NewSession()
	if err != nil {
		send(termMsg{Type: "error", Data: err.Error()})
		return
	}
	defer sess.Close()
	cols, rows := hello.Cols, hello.Rows
	if cols < 20 {
		cols = 120
	}
	if rows < 5 {
		rows = 32
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		send(termMsg{Type: "error", Data: err.Error()})
		return
	}
	stdin, _ := sess.StdinPipe()
	stdout, _ := sess.StdoutPipe()
	stderr, _ := sess.StderrPipe()
	if err := sess.Shell(); err != nil {
		send(termMsg{Type: "error", Data: err.Error()})
		return
	}
	pump := func(rd io.Reader) {
		buf := make([]byte, 16384)
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				send(termMsg{Type: "data", Data: string(buf[:n])})
			}
			if err != nil {
				return
			}
		}
	}
	go pump(stdout)
	go pump(stderr)
	go func() {
		for {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				sess.Close()
				return
			}
			var m termMsg
			if json.Unmarshal(raw, &m) != nil {
				continue
			}
			switch m.Type {
			case "data":
				_, _ = stdin.Write([]byte(m.Data))
			case "resize":
				if m.Cols > 0 && m.Rows > 0 {
					_ = sess.WindowChange(m.Rows, m.Cols)
				}
			}
		}
	}()
	_ = sess.Wait()
	send(termMsg{Type: "closed", Data: "\r\n[Connection closed]\r\n"})
}
