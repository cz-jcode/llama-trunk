package main

import (
	"encoding/json"
	"net"
	"regexp"
	"strconv"
	"time"
)

// No underscore: it would collide with a hyphen in the derived token variable.
var discoveryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,62}$`)
var discoveryGroup = &net.UDPAddr{IP: net.IPv4(239, 255, 42, 17), Port: 41808}

const discoveryProtocol = "llama-trunk/1"

type announcement struct {
	Protocol string `json:"protocol"`
	Name     string `json:"name"`
	Port     int    `json:"port"`
}

func advertise(listener *net.TCPAddr, name string, stop <-chan struct{}, log *CondLogger) {
	if !listener.IP.IsUnspecified() && (listener.IP.To4() == nil || listener.IP.IsLoopback()) {
		log.Printf("discovery requires a LAN IPv4 listener")
		return
	}
	conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: listener.IP.To4()}, discoveryGroup)
	if err != nil {
		log.Printf("discovery: %v", err)
		return
	}
	defer conn.Close()
	packet, _ := json.Marshal(announcement{discoveryProtocol, name, listener.Port})
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	log.Printf("advertising %s at https://%s:%d", name, conn.LocalAddr().(*net.UDPAddr).IP, listener.Port)
	for {
		if _, err := conn.Write(packet); err != nil {
			log.Printf("discovery: %v", err)
			return
		}
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

// Only the sender address can become the target. Never accept a URL from UDP.
func discoveredNode(packet []byte, ip net.IP) (UpstreamConfig, bool) {
	var a announcement
	if json.Unmarshal(packet, &a) != nil || a.Protocol != discoveryProtocol || !discoveryName.MatchString(a.Name) || a.Port < 1 || a.Port > 65535 || !ip.IsGlobalUnicast() {
		return UpstreamConfig{}, false
	}
	return UpstreamConfig{Name: a.Name, URL: "https://" + net.JoinHostPort(ip.String(), strconv.Itoa(a.Port))}, true
}

func discover(localPort int) ([]UpstreamConfig, error) {
	conn, err := net.ListenMulticastUDP("udp4", nil, discoveryGroup)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		if network, ok := addr.(*net.IPNet); ok {
			seen["https://"+net.JoinHostPort(network.IP.String(), strconv.Itoa(localPort))] = true
		}
	}
	var nodes []UpstreamConfig
	var buf [513]byte
	for len(nodes) < 64 {
		n, src, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			if e, ok := err.(net.Error); ok && e.Timeout() {
				break
			}
			return nil, err
		}
		if n == len(buf) {
			continue
		}
		node, ok := discoveredNode(buf[:n], src.IP)
		if ok && !seen[node.URL] {
			seen[node.URL] = true
			nodes = append(nodes, node)
		}
	}
	return nodes, nil
}
