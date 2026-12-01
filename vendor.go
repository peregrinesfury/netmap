package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"strings"
	"sync"
)

// oui.txt.gz maps MAC prefixes to the company that registered them (IEEE list, via the
// oui-data package, BSD-2-Clause). Rebuild it with tools/make-oui.py.
//
//go:embed oui.txt.gz
var ouiGz []byte

var (
	ouiOnce sync.Once
	ouiMap  map[string]string
)

func loadOUI() {
	ouiMap = map[string]string{}
	zr, err := gzip.NewReader(bytes.NewReader(ouiGz))
	if err != nil {
		return
	}
	sc := bufio.NewScanner(zr)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "\t"); ok {
			ouiMap[k] = v
		}
	}
}

// Vendor names the maker of a network card from its MAC address. Phones and newer laptops
// use a random ("private") MAC per Wi-Fi network, which has no maker.
func Vendor(mac string) string {
	hex := strings.ToUpper(strings.NewReplacer(":", "", "-", "", ".", "").Replace(mac))
	if len(hex) != 12 {
		return ""
	}
	ouiOnce.Do(loadOUI)
	for _, n := range []int{9, 7, 6} { // longest (most specific) block first
		if v, ok := ouiMap[hex[:n]]; ok {
			if hex[:6] == "00155D" {
				return "Microsoft Hyper-V (virtual machine)"
			}
			return v
		}
	}
	if strings.ContainsRune("26AE", rune(hex[1])) {
		return "Private address (phone, tablet or laptop)"
	}
	return ""
}

// vendorType guesses what kind of device a maker usually means, for new devices found by Discover.
func vendorType(vendor string) string {
	v := strings.ToLower(vendor)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(v, w) {
				return true
			}
		}
		return false
	}
	switch {
	case v == "":
		return ""
	case has("private address"):
		return "phone"
	case has("hyper-v", "vmware", "proxmox", "qemu", "xensource", "parallels", "virtualbox", "pcs systemtechnik"):
		return "vm"
	case has("ubiquiti", "ruckus", "aruba", "cambium", "engenius"):
		return "ap"
	case has("watchguard", "fortinet", "palo alto", "sonicwall", "netgate", "protectli"):
		return "firewall"
	case has("hewlett packard enterprise", "procurve", "cisco", "juniper", "mikrotik", "zyxel", "d-link", "tp-link", "netgear", "arris", "sagemcom", "technicolor", "altice", "askey", "sercomm", "hitron"):
		return "router"
	case has("synology", "qnap", "western digital", "seagate", "buffalo", "asustor", "terramaster"):
		return "nas"
	case has("brother", "canon", "epson", "lexmark", "xerox", "kyocera", "ricoh", "hp inc", "hewlett"):
		return "printer"
	case has("roku", "vizio", "tcl", "hisense", "lg electronics", "samsung", "sony", "sonos", "amazon", "google", "nvidia", "apple tv", "chromecast", "tivo"):
		return "tv"
	case has("espressif", "tuya", "shelly", "allterco", "philips lighting", "signify", "ecobee", "nest", "ring", "wyze", "tp-link smart", "lifx", "eufy", "anker", "texas instruments", "silicon labs", "murata", "azurewave", "particle", "itead", "sonoff", "lutron", "ezviz", "hikvision", "dahua", "reolink", "amcrest", "arlo", "blink", "chamberlain", "myq", "rachio", "ikea"):
		return "iot"
	case has("raspberry pi", "supermicro", "asrock", "gigabyte", "dell", "lenovo", "intel", "micro-star", "asustek", "realtek", "acer", "framework"):
		return "pc"
	case has("apple", "oneplus", "xiaomi", "motorola", "huawei", "oppo", "vivo", "zte", "nokia"):
		return "phone"
	case has("nintendo", "microsoft", "valve"):
		return "pc"
	}
	return ""
}
