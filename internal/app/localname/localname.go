// Package localname gives the server a name in the home network, such as
// goflix.local. Routers rarely have names of their own to give, but phones and
// computers also ask the network itself (mDNS), and Avahi answers them.
package localname

import (
	"context"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	checkEvery = 15 * time.Second // a cable or another network changes the address
	retryAfter = time.Minute
)

// Announce keeps name.local pointing to this computer until ctx ends.
func Announce(ctx context.Context, name string) {
	publisher, err := exec.LookPath("avahi-publish")
	if err != nil {
		log.Printf("[name] %s.local will not work: avahi-publish is not installed", name)
		return
	}
	for ctx.Err() == nil {
		if address := homeAddress(); address != "" {
			log.Printf("[name] http://%s.local is %s", name, address)
			if err := publish(ctx, publisher, name, address); err != nil {
				log.Printf("[name] %s.local: %v", name, err)
				sleep(ctx, retryAfter)
			}
			continue
		}
		sleep(ctx, checkEvery)
	}
}

// publish returns nil when the address has changed or ctx has ended.
func publish(ctx context.Context, publisher, name, address string) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// The address already belongs to the name of the computer, so no reverse record.
	cmd := exec.CommandContext(ctx, publisher, "-a", "-R", name+".local", address)
	var output strings.Builder
	cmd.Stdout, cmd.Stderr = &output, &output
	done := make(chan error, 1)
	go func() { done <- cmd.Run() }()

	check := time.NewTicker(checkEvery)
	defer check.Stop()
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				return nil
			}
			log.Printf("[name] avahi-publish: %s", strings.TrimSpace(output.String()))
			return err
		case <-check.C:
			if homeAddress() != address {
				stop()
				<-done
				return nil
			}
		}
	}
}

// homeAddress is the address of a real network card: a VPN or Docker address
// is of no use to others at home.
func homeAddress() string {
	cards, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, card := range cards {
		if card.Flags&net.FlagRunning == 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join("/sys/class/net", card.Name, "device")); err != nil {
			continue
		}
		addresses, err := card.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if ip, _, err := net.ParseCIDR(address.String()); err == nil && ip.To4() != nil && ip.IsGlobalUnicast() {
				return ip.String()
			}
		}
	}
	return ""
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
