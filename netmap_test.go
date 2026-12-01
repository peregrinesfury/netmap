package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSeedLoads(t *testing.T) {
	s, err := OpenStore(t.TempDir(), seedJSON)
	if err != nil {
		t.Fatal(err)
	}
	d := s.Get()
	if len(d.Devices) == 0 || len(d.Links) == 0 {
		t.Fatal("seed is empty")
	}
	ids := map[string]bool{}
	for _, dev := range d.Devices {
		ids[dev.ID] = true
	}
	for _, dev := range d.Devices {
		if dev.Parent != "" && !ids[dev.Parent] {
			t.Errorf("%s runs on missing %s", dev.Name, dev.Parent)
		}
	}
	if len(d.Links) != 16 {
		t.Errorf("links dropped: %d", len(d.Links))
	}
}

func TestNormalize(t *testing.T) {
	s, _ := OpenStore(t.TempDir(), []byte(`{"devices":[]}`))
	err := s.Replace(Data{Devices: []Device{{Name: "a", MAC: "AA-BB-CC-DD-EE-FF", Ports: []Port{{Number: 22, Proto: "TCP"}}}, {Name: "b", MAC: "aabbccddeeff"}},
		Links: []Link{{From: "x", To: "y"}}})
	if err != nil {
		t.Fatal(err)
	}
	d := s.Get()
	if d.Devices[0].MAC != "aa:bb:cc:dd:ee:ff" || d.Devices[1].MAC != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("mac: %q %q", d.Devices[0].MAC, d.Devices[1].MAC)
	}
	if d.Devices[0].ID == "" || d.Devices[0].State != "live" || d.Devices[0].Ports[0].Proto != "tcp" {
		t.Errorf("defaults not filled: %+v", d.Devices[0])
	}
	if len(d.Links) != 0 {
		t.Error("dangling link kept")
	}
	if err := s.Replace(Data{Devices: []Device{{Name: " "}}}); err == nil {
		t.Error("nameless device accepted")
	}
}

func TestHostKeysSurviveReplace(t *testing.T) {
	s, _ := OpenStore(t.TempDir(), []byte(`{"devices":[]}`))
	_ = s.SetHostKey("1.2.3.4:22", "SHA256:x")
	_ = s.Replace(Data{HostKeys: map[string]string{"1.2.3.4:22": "SHA256:evil"}})
	if s.Get().HostKeys["1.2.3.4:22"] != "SHA256:x" {
		t.Error("the page could overwrite a learned host key")
	}
}

func TestWebTarget(t *testing.T) {
	cases := map[string]string{"https://192.168.1.20:8006": "192.168.1.20:8006", "http://192.168.1.1": "192.168.1.1:80", "https://hs.riftkey.net/health": "hs.riftkey.net:443", "nonsense": ":0"}
	for in, want := range cases {
		h, p := webTarget(in, "")
		if got := h + ":" + itoa(p); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestHostsIn(t *testing.T) {
	ips, err := hostsIn("192.168.1.0/24")
	if err != nil || len(ips) != 254 || ips[0].String() != "192.168.1.1" {
		t.Fatalf("%v %d", err, len(ips))
	}
	if _, err := hostsIn("10.0.0.0/8"); err == nil {
		t.Error("huge range accepted")
	}
}

func TestRDPFile(t *testing.T) {
	f := string(rdpFile("192.168.1.150", 3389, "Remote"))
	if !strings.Contains(f, "full address:s:192.168.1.150\r\n") || !strings.Contains(f, "username:s:Remote") {
		t.Error(f)
	}
	if !strings.Contains(string(rdpFile("h", 3390, "")), "full address:s:h:3390") {
		t.Error("custom port missing")
	}
}

func TestMACParsing(t *testing.T) {
	if padMAC("a:b:c:d:e:f") != "0a:0b:0c:0d:0e:0f" {
		t.Error(padMAC("a:b:c:d:e:f"))
	}
}

func TestVendor(t *testing.T) {
	cases := map[string]string{"b8:27:eb:11:22:33": "Raspberry Pi Foundation", "00-15-5D-01-02-03": "Microsoft Hyper-V (virtual machine)",
		"da:a1:19:00:00:01": "Private address (phone, tablet or laptop)", "zz": ""}
	for mac, want := range cases {
		if got := Vendor(mac); got != want {
			t.Errorf("%s: got %q want %q", mac, got, want)
		}
	}
	if vendorType("Ubiquiti") != "ap" || vendorType("Espressif") != "iot" || vendorType("Private address (phone, tablet or laptop)") != "phone" {
		t.Error("vendorType guesses wrong")
	}
}

func TestRenameByMaker(t *testing.T) {
	s, _ := OpenStore(t.TempDir(), []byte(`{"devices":[]}`))
	_ = s.Replace(Data{Devices: []Device{
		{Name: "192.168.1.45", IP: "192.168.1.45", MAC: "fc:ec:da:00:11:22", Type: "other"},
		{Name: "192.168.1.46", IP: "192.168.1.46"},
		{Name: "My AP", IP: "192.168.1.47", MAC: "fc:ec:da:00:11:23"},
	}})
	d := s.Get().Devices
	if d[0].Name != "Ubiquiti .45" || d[0].Type != "ap" {
		t.Errorf("got %q %q", d[0].Name, d[0].Type)
	}
	if d[1].Name != "192.168.1.46" || d[2].Name != "My AP" {
		t.Error("renamed a device it shouldn't have")
	}
}

func TestUpdatePick(t *testing.T) {
	if buildNumber("0.2.0-build.17") != 17 || buildNumber("v0.2.0-build.3") != 3 || buildNumber("dev") != 0 || buildNumber("0.2.0-pr.abc1234") != 0 {
		t.Fatal("buildNumber")
	}
	mk := func(tag string, pre bool, asset string) Release {
		r := Release{Tag: tag, Prerelease: pre}
		r.Assets = append(r.Assets, struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		}{asset, "u"})
		return r
	}
	rs := []Release{mk("v0.2.0-build.5", false, assetName()), mk("v0.2.0-build.9", true, assetName()), mk("v0.2.0-build.12", true, "other-file")}
	if r := pick(rs, false); r == nil || r.Tag != "v0.2.0-build.5" {
		t.Errorf("stable picked %+v", r)
	}
	if r := pick(rs, true); r == nil || r.Tag != "v0.2.0-build.9" {
		t.Errorf("testing picked %+v", r)
	}
}
