package cli

import (
	"net"
	"net/url"
	"runtime"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

func openBrowser(link string) error {
	exe, args := browserCommand(runtime.GOOS, link)
	_, err := proc.SpawnDetached(exe, args, nil)
	return err
}

func browserCommand(goos, link string) (exe string, args []string) {
	switch goos {
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", link}
	case "darwin":
		return "open", []string{link}
	default:
		return "xdg-open", []string{link}
	}
}

func onInstance(link, address string) bool {
	to, err := url.Parse(link)
	if err != nil || to.Opaque != "" || to.User != nil {
		return false
	}
	at, err := url.Parse(address)
	if err != nil || (at.Scheme != "http" && at.Scheme != "https") {
		return false
	}
	if to.Scheme != at.Scheme || portOf(to) != portOf(at) {
		return false
	}
	return strings.EqualFold(to.Hostname(), at.Hostname()) || loopback(to.Hostname()) && loopback(at.Hostname())
}

func portOf(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}
