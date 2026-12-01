package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

// fakeSSH answers one shell that greets and echoes input.
func fakeSSH(t *testing.T) (port int, fp string) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if c.User() == "u" && string(pw) == "pw" {
			return nil, nil
		}
		return nil, fmt.Errorf("no")
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, _ := nc.Accept()
					go func() {
						for r := range creqs {
							r.Reply(true, nil)
							if r.Type == "shell" {
								ch.Write([]byte("hello from fake\r\n"))
								go func() {
									buf := make([]byte, 100)
									for {
										n, err := ch.Read(buf)
										if err != nil {
											return
										}
										if strings.Contains(string(buf[:n]), "exit") {
											ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
											ch.Close()
											return
										}
										ch.Write([]byte("echo:" + string(buf[:n])))
									}
								}()
							}
						}
					}()
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, ssh.FingerprintSHA256(signer.PublicKey())
}

func termApp(t *testing.T, port int) (*App, *httptest.Server) {
	s, _ := OpenStore(t.TempDir(), []byte(`{"devices":[]}`))
	_ = s.Replace(Data{Devices: []Device{{ID: "d1", Name: "box", IP: "127.0.0.1", Services: []Service{{Kind: "ssh", Port: port, User: "u"}}}}})
	app := &App{store: s}
	srv := httptest.NewServer(http.HandlerFunc(app.handleTerminal))
	t.Cleanup(srv.Close)
	return app, srv
}

func dialTerm(t *testing.T, srv *httptest.Server, hello termHello) *websocket.Conn {
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/?device=d1&svc=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.WriteJSON(hello)
	return ws
}

func readUntil(t *testing.T, ws *websocket.Conn, want string) []termMsg {
	var got []termMsg
	var all strings.Builder
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var m termMsg
		if err := ws.ReadJSON(&m); err != nil {
			t.Fatalf("waiting for %q, got %q (%v)", want, all.String(), err)
		}
		got = append(got, m)
		all.WriteString(m.Type + ":" + m.Data + "|")
		if strings.Contains(all.String(), want) {
			return got
		}
	}
}

func TestTerminal(t *testing.T) {
	port, fp := fakeSSH(t)
	app, srv := termApp(t, port)

	ws := dialTerm(t, srv, termHello{Password: "pw", Cols: 80, Rows: 24})
	readUntil(t, ws, "hello from fake")
	ws.WriteJSON(termMsg{Type: "data", Data: "ls"})
	readUntil(t, ws, "echo:ls")
	ws.WriteJSON(termMsg{Type: "data", Data: "exit"})
	readUntil(t, ws, "closed:")
	ws.Close()
	if got := app.store.Get().HostKeys[fmt.Sprintf("127.0.0.1:%d", port)]; got != fp {
		t.Fatalf("host key not learned: %q", got)
	}

	// wrong password
	ws = dialTerm(t, srv, termHello{Password: "nope"})
	readUntil(t, ws, "didn't accept")
	ws.Close()

	// a changed host key is refused until accepted
	_ = app.store.SetHostKey(fmt.Sprintf("127.0.0.1:%d", port), "SHA256:old")
	ws = dialTerm(t, srv, termHello{Password: "pw"})
	msgs := readUntil(t, ws, "hostkey:")
	ws.Close()
	last := msgs[len(msgs)-1]
	if last.Old != "SHA256:old" || last.New != fp {
		t.Fatalf("hostkey msg %+v", last)
	}
	ws = dialTerm(t, srv, termHello{Password: "pw", TrustKey: fp})
	readUntil(t, ws, "hello from fake")
	ws.Close()
	b, _ := json.Marshal(app.store.Get().HostKeys)
	if !strings.Contains(string(b), fp) {
		t.Fatal("accepted key not saved")
	}
}
