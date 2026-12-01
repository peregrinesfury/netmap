package main

import (
	"context"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// DeviceStatus is what the last check found. It is kept in memory only.
type DeviceStatus struct {
	State    string          `json:"state"` // up, down, unknown
	RTTms    float64         `json:"rttMs"`
	Checked  time.Time       `json:"checked"`
	LastUp   time.Time       `json:"lastUp,omitempty"`
	Ports    map[string]bool `json:"ports"` // "tcp/22" -> open
	Services map[int]bool    `json:"services"`
}

type Checker struct {
	store *Store
	mu    sync.RWMutex
	stat  map[string]DeviceStatus
	kick  chan struct{}
}

func NewChecker(s *Store) *Checker {
	return &Checker{store: s, stat: map[string]DeviceStatus{}, kick: make(chan struct{}, 1)}
}

func (c *Checker) Snapshot() map[string]DeviceStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]DeviceStatus, len(c.stat))
	for k, v := range c.stat {
		out[k] = v
	}
	return out
}

// Kick asks for a check round right away (after an edit).
func (c *Checker) Kick() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

func (c *Checker) Run(ctx context.Context) {
	for {
		c.round(ctx)
		every := time.Duration(c.store.Get().Settings.CheckSeconds) * time.Second
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		case <-c.kick:
		}
	}
}

func (c *Checker) round(ctx context.Context) {
	d := c.store.Get()
	sem := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for _, dev := range d.Devices {
		if dev.State != "live" || dev.IP == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(dev Device) {
			defer wg.Done()
			defer func() { <-sem }()
			st := checkDevice(ctx, dev)
			c.mu.Lock()
			if prev, ok := c.stat[dev.ID]; ok && st.State != "up" {
				st.LastUp = prev.LastUp
			}
			c.stat[dev.ID] = st
			c.mu.Unlock()
		}(dev)
	}
	wg.Wait()
	// forget devices that were deleted or are no longer live
	c.mu.Lock()
	for id := range c.stat {
		keep := false
		for _, dev := range d.Devices {
			if dev.ID == id && dev.State == "live" && dev.IP != "" {
				keep = true
			}
		}
		if !keep {
			delete(c.stat, id)
		}
	}
	c.mu.Unlock()
}

func checkDevice(ctx context.Context, dev Device) DeviceStatus {
	st := DeviceStatus{State: "unknown", Checked: time.Now().UTC(), Ports: map[string]bool{}, Services: map[int]bool{}}
	anyUp, anyTried := false, false
	var best time.Duration

	tryTCP := func(host string, port int) bool {
		anyTried = true
		ok, rtt := tcpProbe(ctx, host, port, 2*time.Second)
		if ok {
			anyUp = true
			if best == 0 || rtt < best {
				best = rtt
			}
		}
		return ok
	}

	for i, svc := range dev.Services {
		host, port := svc.Target(dev)
		if svc.Kind == "web" {
			host, port = webTarget(svc.URL, dev.IP)
		}
		if host == "" || port == 0 {
			continue
		}
		st.Services[i] = tryTCP(host, port)
	}
	for _, p := range dev.Ports {
		if p.Proto != "tcp" || p.Number == 0 || p.To != 0 {
			continue // UDP can't be checked without the game's own protocol
		}
		st.Ports["tcp/"+strconv.Itoa(p.Number)] = tryTCP(dev.IP, p.Number)
	}
	if !anyUp {
		if ok, rtt, ran := ping(ctx, dev.IP); ran {
			anyTried = true
			if ok {
				anyUp = true
				best = rtt
			}
		}
	}
	switch {
	case anyUp:
		st.State = "up"
		st.LastUp = st.Checked
		st.RTTms = float64(best.Microseconds()) / 1000
	case anyTried:
		st.State = "down"
	}
	return st
}

func tcpProbe(ctx context.Context, host string, port int, timeout time.Duration) (bool, time.Duration) {
	d := net.Dialer{Timeout: timeout}
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false, 0
	}
	conn.Close()
	return true, time.Since(start)
}

// ping uses the system ping command, which works without root on Linux and Windows.
// ran is false when ping isn't available.
func ping(ctx context.Context, ip string) (ok bool, rtt time.Duration, ran bool) {
	if net.ParseIP(ip) == nil {
		return false, 0, false
	}
	var cmd *exec.Cmd
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(cctx, "ping", "-n", "1", "-w", "1000", ip)
	} else {
		cmd = exec.CommandContext(cctx, "ping", "-c", "1", "-W", "1", ip)
	}
	hideWindow(cmd)
	start := time.Now()
	out, err := cmd.Output()
	if err != nil {
		if _, isExit := err.(*exec.ExitError); isExit {
			return false, 0, true
		}
		return false, 0, false
	}
	// Windows ping exits 0 for "Destination host unreachable" replies from the router.
	if runtime.GOOS == "windows" && !containsTTL(out) {
		return false, 0, true
	}
	return true, time.Since(start), true
}

func containsTTL(b []byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if (b[i] == 'T' || b[i] == 't') && (b[i+1] == 'T' || b[i+1] == 't') && (b[i+2] == 'L' || b[i+2] == 'l') && b[i+3] == '=' {
			return true
		}
	}
	return false
}
