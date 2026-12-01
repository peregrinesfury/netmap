package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ports Discover knocks on. Enough to recognise the usual suspects without a full port scan.
var discoverPorts = []int{22, 53, 80, 443, 445, 3389, 5900, 8006, 8007, 8080, 8096, 8123, 8443, 9000, 21115, 21116}

type Found struct {
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Hostname string `json:"hostname"`
	Vendor   string `json:"vendor"`
	Kind     string `json:"kind"` // guessed device type
	Open     []int  `json:"open"`
}

type Discovery struct {
	mu sync.Mutex
	DiscoveryState
}

type DiscoveryState struct {
	Running  bool      `json:"running"`
	Subnet   string    `json:"subnet"`
	Done     int       `json:"done"`
	Total    int       `json:"total"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Error    string    `json:"error"`
	Found    []Found   `json:"found"`
}

func (d *Discovery) Snapshot() DiscoveryState {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.DiscoveryState
	out.Found = append([]Found{}, d.Found...)
	return out
}

func hostsIn(cidr string) ([]net.IP, error) {
	_, n, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return nil, errors.New("type a range like 192.168.1.0/24")
	}
	ones, bits := n.Mask.Size()
	if bits != 32 {
		return nil, errors.New("only IPv4 ranges can be scanned")
	}
	if ones < 22 {
		return nil, errors.New("that range is too big: use /22 or smaller (1,024 addresses)")
	}
	base := n.IP.To4()
	size := 1 << (32 - ones)
	var out []net.IP
	for i := 0; i < size; i++ {
		ip := make(net.IP, 4)
		v := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
		v += uint32(i)
		ip[0], ip[1], ip[2], ip[3] = byte(v>>24), byte(v>>16), byte(v>>8), byte(v)
		if size > 2 && (i == 0 || i == size-1) {
			continue // network and broadcast addresses
		}
		out = append(out, ip)
	}
	return out, nil
}

// Start scans a subnet in the background. Hosts that answer a ping or any probed port are listed,
// and their MAC addresses are read from this machine's ARP table afterwards, which only knows
// devices on the same network segment (VLAN) as Netmap.
func (d *Discovery) Start(ctx context.Context, cidr string) error {
	ips, err := hostsIn(cidr)
	if err != nil {
		return err
	}
	d.mu.Lock()
	if d.Running {
		d.mu.Unlock()
		return errors.New("a scan is already running")
	}
	d.Running, d.Subnet, d.Done, d.Total, d.Error = true, cidr, 0, len(ips), ""
	d.Started, d.Found = time.Now().UTC(), nil
	d.mu.Unlock()

	go func() {
		sem := make(chan struct{}, 64)
		var wg sync.WaitGroup
		for _, ip := range ips {
			wg.Add(1)
			sem <- struct{}{}
			go func(ip string) {
				defer wg.Done()
				defer func() { <-sem }()
				f, alive := probeHost(ctx, ip)
				d.mu.Lock()
				d.Done++
				if alive {
					d.Found = append(d.Found, f)
				}
				d.mu.Unlock()
			}(ip.String())
		}
		wg.Wait()
		arp := readARP()
		d.mu.Lock()
		// hosts that only show up in the ARP table (firewalled phones, IoT) still count
		known := map[string]bool{}
		for i := range d.Found {
			known[d.Found[i].IP] = true
			if m, ok := arp[d.Found[i].IP]; ok {
				d.Found[i].MAC = m
			}
		}
		for ip, mac := range arp {
			if !known[ip] && inList(ips, ip) {
				d.Found = append(d.Found, Found{IP: ip, MAC: mac, Hostname: reverseName(ip)})
			}
		}
		for i := range d.Found {
			d.Found[i].Vendor = Vendor(d.Found[i].MAC)
			d.Found[i].Kind = vendorType(d.Found[i].Vendor)
		}
		sort.Slice(d.Found, func(a, b int) bool { return ipLess(d.Found[a].IP, d.Found[b].IP) })
		d.Running = false
		d.Finished = time.Now().UTC()
		d.mu.Unlock()
	}()
	return nil
}

func inList(ips []net.IP, s string) bool {
	for _, ip := range ips {
		if ip.String() == s {
			return true
		}
	}
	return false
}

func ipLess(a, b string) bool {
	pa, pb := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if pa == nil || pb == nil {
		return a < b
	}
	return bytes.Compare(pa, pb) < 0
}

func probeHost(ctx context.Context, ip string) (Found, bool) {
	f := Found{IP: ip}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range discoverPorts {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			if ok, _ := tcpProbe(ctx, ip, p, 700*time.Millisecond); ok {
				mu.Lock()
				f.Open = append(f.Open, p)
				mu.Unlock()
			}
		}(p)
	}
	pingOK := false
	wg.Add(1)
	go func() {
		defer wg.Done()
		pingOK, _, _ = ping(ctx, ip)
	}()
	wg.Wait()
	sort.Ints(f.Open)
	alive := pingOK || len(f.Open) > 0
	if alive {
		f.Hostname = reverseName(ip)
	}
	return f, alive
}

func reverseName(ip string) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(ctx, ip)
	if err != nil || len(names) == 0 {
		return ""
	}
	name := strings.TrimSuffix(names[0], ".")
	if net.ParseIP(name) != nil || strings.HasSuffix(name, ".in-addr.arpa") {
		return "" // some routers answer with the address itself
	}
	return name
}

var macRe = regexp.MustCompile(`(?i)([0-9a-f]{1,2}[:-]){5}[0-9a-f]{1,2}`)
var ipRe = regexp.MustCompile(`\b(\d{1,3}\.){3}\d{1,3}\b`)

// readARP returns IP -> MAC from this machine's neighbour table.
func readARP() map[string]string {
	out := map[string]string{}
	if runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/proc/net/arp"); err == nil {
			sc := bufio.NewScanner(bytes.NewReader(b))
			sc.Scan() // header
			for sc.Scan() {
				f := strings.Fields(sc.Text())
				if len(f) >= 4 && f[3] != "00:00:00:00:00:00" && f[2] != "0x0" {
					out[f[0]] = normalizeMAC(f[3])
				}
			}
			return out
		}
	}
	args := []string{"-a"}
	if runtime.GOOS != "windows" {
		args = []string{"-an"}
	}
	cmd := exec.Command("arp", args...)
	hideWindow(cmd)
	b, err := cmd.Output()
	if err != nil {
		return out
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := sc.Text()
		ip := ipRe.FindString(line)
		mac := macRe.FindString(line)
		if ip == "" || mac == "" {
			continue
		}
		mac = normalizeMAC(padMAC(mac))
		if mac == "ff:ff:ff:ff:ff:ff" || strings.HasPrefix(mac, "01:00:5e") {
			continue
		}
		out[ip] = mac
	}
	return out
}

// padMAC turns macOS's "a:b:c:d:e:f" into "0a:0b:0c:0d:0e:0f".
func padMAC(m string) string {
	parts := regexp.MustCompile(`[:-]`).Split(m, -1)
	for i, p := range parts {
		if len(p) == 1 {
			parts[i] = "0" + p
		}
	}
	return strings.Join(parts, ":")
}

// webTarget pulls host and port out of a web URL; a URL with no host uses the device IP.
func webTarget(raw, fallback string) (string, int) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "", 0
	}
	host := u.Hostname()
	if host == "" {
		host = fallback
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if p := u.Port(); p != "" {
		port, _ = strconv.Atoi(p)
	}
	return host, port
}
