// Package network announces the panel on the local network (mDNS) and loads optional TLS.
package network

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/grandcat/zeroconf"
)

// ServiceType is the DNS-SD type for the panel: a standard HTTP service.
const ServiceType = "_http._tcp"

// Announcement describes what the panel publishes on the local network.
type Announcement struct {
	Name      string // instance and host: "lab-carga" announces lab-carga.local
	Address   string // listen address of the panel, as in -endereco
	TLS       bool
	Version   string
	Interface string // announces only on this interface; empty selects active LAN interfaces
}

var dnsLabel = regexp.MustCompile(`(?i)^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidName reports whether name is a valid DNS label: letters, digits, and hyphens, up to 63 chars.
func ValidName(name string) bool { return dnsLabel.MatchString(name) }

// Announce publishes the panel via mDNS until the returned function is called. Empty name: no-op.
func Announce(a Announcement) (func(), error) {
	if a.Name == "" {
		return func() {}, nil
	}
	if !ValidName(a.Name) {
		return nil, fmt.Errorf("nome mDNS %q inválido: use letras, dígitos e hífens (até 63 caracteres)", a.Name)
	}
	host, port, err := splitAddress(a.Address)
	if err != nil {
		return nil, err
	}
	if listensLocalOnly(host) {
		return nil, fmt.Errorf("o painel escuta só em %s: nada a anunciar na rede", a.Address)
	}
	ifaces, ips, err := announceableInterfaces(a.Interface)
	if err != nil {
		return nil, err
	}
	text := []string{"versao=" + a.Version, "tls=" + strconv.FormatBool(a.TLS)}
	server, err := zeroconf.RegisterProxy(a.Name, ServiceType, "local", port, a.Name, ips, text, ifaces)
	if err != nil {
		return nil, err
	}
	return server.Shutdown, nil
}

func splitAddress(address string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		return "", 0, fmt.Errorf("endereço do painel inválido %q: %w", address, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return "", 0, fmt.Errorf("porta inválida no endereço do painel %q", address)
	}
	return host, port, nil
}

func listensLocalOnly(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var virtualPrefixes = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "tailscale", "wg"}

func isAnnounceableName(name string) bool {
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	return true
}

func announceableInterfaces(forced string) ([]net.Interface, []string, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, nil, err
	}
	var ifaces []net.Interface
	var ips []string
	for _, iface := range all {
		if !isAnnounceableInterface(iface, forced) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		found := false
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			ips = append(ips, v4.String())
			found = true
		}
		if found {
			ifaces = append(ifaces, iface)
		}
	}
	if len(ips) == 0 {
		if forced != "" {
			return nil, nil, fmt.Errorf("interface %q não encontrada, inativa, sem multicast ou sem IPv4", forced)
		}
		return nil, nil, errors.New("nenhuma interface IPv4 ativa para anunciar")
	}
	return ifaces, ips, nil
}

func isAnnounceableInterface(i net.Interface, forced string) bool {
	if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || i.Flags&net.FlagMulticast == 0 {
		return false
	}
	if forced != "" {
		return i.Name == forced
	}
	return isAnnounceableName(i.Name)
}
