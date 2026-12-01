package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Data is everything Netmap remembers. It is saved as one JSON file (data.json)
// in the data folder, with the previous copy kept as data.json.bak.
type Data struct {
	Version  int               `json:"version"`
	Settings Settings          `json:"settings"`
	Devices  []Device          `json:"devices"`
	Links    []Link            `json:"links"`
	HostKeys map[string]string `json:"hostKeys,omitempty"` // "host:port" -> SSH host key fingerprint, learned on first connect
	Updated  time.Time         `json:"updated"`
}

type Settings struct {
	Title        string   `json:"title"`
	ScanSubnets  []string `json:"scanSubnets"`  // what Discover offers, e.g. 192.168.1.0/24
	CheckSeconds int      `json:"checkSeconds"` // how often status checks run
}

type Device struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Type     string    `json:"type"`  // internet, router, firewall, switch, ap, server, vm, container, pc, nas, iot, tv, phone, other
	State    string    `json:"state"` // live, planned, retired
	IP       string    `json:"ip"`    // address Netmap checks and connects to
	MAC      string    `json:"mac"`
	Hostname string    `json:"hostname"`
	Zone     string    `json:"zone"`   // e.g. "Flat LAN", "VLAN 20 Servers"
	Parent   string    `json:"parent"` // ID of the host this VM/container runs on
	Model    string    `json:"model"`
	Location string    `json:"location"`
	Notes    string    `json:"notes"`
	Ports    []Port    `json:"ports"`
	Services []Service `json:"services"`
	X        float64   `json:"x"`
	Y        float64   `json:"y"`
}

type Port struct {
	Number int    `json:"number"`
	To     int    `json:"to,omitempty"` // end of a range, e.g. 21115-21119
	Proto  string `json:"proto"`        // tcp or udp
	Name   string `json:"name"`
	Public bool   `json:"public"` // forwarded from the internet
}

// Service is a one-click way in: a web page, SSH, RDP, RustDesk, VNC or a plain TCP port.
type Service struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // web, ssh, rdp, rustdesk, vnc, tcp
	URL  string `json:"url"`  // web: full URL. rustdesk: the RustDesk ID
	Host string `json:"host"` // overrides the device IP
	Port int    `json:"port"`
	User string `json:"user"`
}

type Link struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Label   string `json:"label"`
	Kind    string `json:"kind"` // ethernet, wifi, virtual, vpn, wan
	Planned bool   `json:"planned"`
}

type Store struct {
	mu   sync.RWMutex
	path string
	data Data
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func OpenStore(dir string, seed []byte) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "data.json")}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		raw = seed
	} else if err != nil {
		return nil, err
	}
	var d Data
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("reading %s: %w", s.path, err)
	}
	if err := s.replace(d); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Get() Data {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return clone(s.data)
}

func clone(d Data) Data {
	b, _ := json.Marshal(d)
	var out Data
	_ = json.Unmarshal(b, &out)
	return out
}

// Replace swaps in a whole new document (the web page sends the full list on each save).
func (s *Store) Replace(d Data) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := s.data.HostKeys
	if err := s.normalize(&d); err != nil {
		return err
	}
	d.HostKeys = keys // host keys are only ever learned by the server
	s.data = d
	return s.saveLocked()
}

func (s *Store) replace(d Data) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.normalize(&d); err != nil {
		return err
	}
	s.data = d
	return s.saveLocked()
}

func (s *Store) SetHostKey(addr, fp string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.HostKeys == nil {
		s.data.HostKeys = map[string]string{}
	}
	s.data.HostKeys[addr] = fp
	return s.saveLocked()
}

func (s *Store) normalize(d *Data) error {
	d.Version = 1
	if d.Settings.Title == "" || d.Settings.Title == "Eyrie home network" { // first test build used the wrong name
		d.Settings.Title = "Home network"
	}
	if d.Settings.Title == "" {
		d.Settings.Title = "Netmap"
	}
	if d.Settings.CheckSeconds < 15 {
		d.Settings.CheckSeconds = 60
	}
	seen := map[string]bool{}
	for i := range d.Devices {
		dev := &d.Devices[i]
		if dev.ID == "" || seen[dev.ID] {
			dev.ID = newID()
		}
		seen[dev.ID] = true
		dev.Name = strings.TrimSpace(dev.Name)
		if dev.Name == "" {
			return fmt.Errorf("device %d has no name", i+1)
		}
		if dev.State == "" {
			dev.State = "live"
		}
		dev.MAC = normalizeMAC(dev.MAC)
		renameByMaker(dev)
		for j := range dev.Ports {
			p := &dev.Ports[j]
			p.Proto = strings.ToLower(p.Proto)
			if p.Proto != "udp" {
				p.Proto = "tcp"
			}
			if p.Number < 0 || p.Number > 65535 || p.To < 0 || p.To > 65535 {
				return fmt.Errorf("%s: port %d is out of range", dev.Name, p.Number)
			}
		}
		sort.SliceStable(dev.Ports, func(a, b int) bool { return dev.Ports[a].Number < dev.Ports[b].Number })
	}
	links := d.Links[:0]
	for _, l := range d.Links {
		if !seen[l.From] || !seen[l.To] || l.From == l.To {
			continue // drop links to deleted devices
		}
		if l.ID == "" {
			l.ID = newID()
		}
		links = append(links, l)
	}
	d.Links = links
	if d.Devices == nil {
		d.Devices = []Device{}
	}
	if d.Links == nil {
		d.Links = []Link{}
	}
	return nil
}

func normalizeMAC(m string) string {
	m = strings.TrimSpace(strings.ToLower(m))
	m = strings.NewReplacer("-", ":", ".", "").Replace(m)
	if len(m) == 12 && !strings.Contains(m, ":") {
		var parts []string
		for i := 0; i < 12; i += 2 {
			parts = append(parts, m[i:i+2])
		}
		m = strings.Join(parts, ":")
	}
	return m
}

func (s *Store) saveLocked() error {
	s.data.Updated = time.Now().UTC()
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(s.path); err == nil {
		_ = os.WriteFile(s.path+".bak", old, 0o600)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) Device(id string) (Device, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.data.Devices {
		if d.ID == id {
			return d, true
		}
	}
	return Device{}, false
}

// Target returns the host and port a service connects to.
func (svc Service) Target(dev Device) (string, int) {
	host := svc.Host
	if host == "" {
		host = dev.IP
	}
	port := svc.Port
	if port == 0 {
		switch svc.Kind {
		case "ssh":
			port = 22
		case "rdp":
			port = 3389
		case "vnc":
			port = 5900
		}
	}
	return host, port
}

// renameByMaker gives a device that is only named by its IP address (added by the first
// test build's Discover) a name from its maker, such as "Ubiquiti .45", and a type guess.
func renameByMaker(dev *Device) {
	if dev.IP == "" || dev.Name != dev.IP || dev.MAC == "" {
		return
	}
	v := Vendor(dev.MAC)
	if v == "" {
		return
	}
	short := v
	if i := strings.Index(short, " ("); i > 0 {
		short = short[:i]
	}
	if f := strings.Fields(short); len(f) > 2 {
		short = strings.Join(f[:2], " ")
	}
	dev.Name = short + " ." + dev.IP[strings.LastIndex(dev.IP, ".")+1:]
	if dev.Type == "" || dev.Type == "other" {
		if t := vendorType(v); t != "" {
			dev.Type = t
		}
	}
}
