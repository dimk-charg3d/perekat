package doctor

import (
	"context"
	"strings"

	"github.com/charg3d/perekat/internal/protocol"
)

// daemonRunning reports whether something answers on the daemon socket.
func daemonRunning(ctx context.Context, env *Env) bool {
	conn, err := env.dial(ctx, "unix", env.SocketPath())
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// checkNetwork verifies that this device has a local address and that the
// discovery port is either free or held by the daemon.
func checkNetwork(ctx context.Context, env *Env) result {
	res := newResult("network")
	ips := env.localIPs()
	addrs := make([]string, 0, len(ips))
	for _, ip := range ips {
		addrs = append(addrs, ip.String())
	}
	res.detail("addresses", addrs)
	if len(ips) == 0 {
		return res.finish(StatusFail, "no private IPv4 address: devices cannot find each other").
			withFix("connect to Wi-Fi or Ethernet, then retry")
	}
	if err := env.checkUDPPort(protocol.DefaultPort); err == nil {
		return res.finish(StatusOK, "%s; discovery port %d is free", strings.Join(addrs, " "), protocol.DefaultPort)
	} else if daemonRunning(ctx, env) {
		return res.finish(StatusOK, "%s; discovery port %d is held by the daemon", strings.Join(addrs, " "), protocol.DefaultPort)
	} else {
		res.detail("port", protocol.DefaultPort)
		return res.finish(StatusWarn, "%s; discovery port %d is busy with something else", strings.Join(addrs, " "), protocol.DefaultPort).
			withFix("ss -lunp 'sport = :1716'  # stop the other KDE Connect/Perekat instance")
	}
}

// checkFirewall reads the firewall state and reports whether discovery is
// allowed. Opening a port is a system change, so it is only suggested.
func checkFirewall(ctx context.Context, env *Env) result {
	res := newResult("firewall")
	if path, err := env.lookPath("ufw"); err == nil {
		out, err := env.run(ctx, path, "status")
		if err != nil {
			res.detail("error", strings.TrimSpace(string(out)))
			return res.finish(StatusWarn, "cannot read the ufw status").
				withFix("sudo ufw status")
		}
		text := string(out)
		res.detail("ufw", strings.TrimSpace(text))
		if strings.Contains(text, "Status: inactive") {
			return res.finish(StatusOK, "ufw is inactive")
		}
		if strings.Contains(text, "1716") || strings.Contains(text, "kdeconnect") {
			return res.finish(StatusOK, "ufw allows Perekat discovery")
		}
		return res.finish(StatusWarn, "ufw is active and does not allow the discovery port").
			withFix("sudo ufw allow 1716/udp")
	}
	if path, err := env.lookPath("firewall-cmd"); err == nil {
		out, err := env.run(ctx, path, "--state")
		if err != nil || !strings.Contains(string(out), "running") {
			return res.finish(StatusOK, "firewalld is not running")
		}
		ports, _ := env.run(ctx, path, "--list-ports")
		services, _ := env.run(ctx, path, "--list-services")
		res.detail("ports", strings.TrimSpace(string(ports)))
		if strings.Contains(string(ports), "1716/udp") || strings.Contains(string(services), "kdeconnect") {
			return res.finish(StatusOK, "firewalld allows Perekat discovery")
		}
		return res.finish(StatusWarn, "firewalld is running and does not allow the discovery port").
			withFix("sudo firewall-cmd --add-port=1716/udp")
	}
	return res.finish(StatusSkipped, "no ufw or firewalld found")
}

// checkMDNS reports the state of avahi, which Perekat only needs to speak to
// KDE Connect devices; its own discovery is UDP broadcast.
func checkMDNS(ctx context.Context, env *Env) result {
	res := newResult("mdns")
	if _, err := env.lookPath("avahi-daemon"); err != nil {
		return res.finish(StatusSkipped, "avahi is not installed; Perekat discovers devices over UDP broadcast, mDNS is only for KDE Connect")
	}
	systemctl, err := env.lookPath("systemctl")
	if err != nil {
		return res.finish(StatusSkipped, "avahi is installed but systemctl is not available")
	}
	out, err := env.run(ctx, systemctl, "is-active", "avahi-daemon")
	state := strings.TrimSpace(string(out))
	res.detail("avahi", state)
	if err == nil && state == "active" {
		return res.finish(StatusOK, "avahi is running")
	}
	return res.finish(StatusWarn, "avahi is installed but not running").
		withFix("sudo systemctl enable --now avahi-daemon")
}
